// Package smtpd implements the SMTP submission server (ports 587 / 465).
// Clients authenticate with username "gomail" (configurable) and an API key
// as the password.
package smtpd

import (
	"bytes"
	"context"
	"crypto/subtle"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"time"

	"github.com/emersion/go-sasl"
	"github.com/emersion/go-smtp"

	"go-mailer/internal/config"
	"go-mailer/internal/mailer"
	"go-mailer/internal/security"
	"go-mailer/internal/store"
)

type backend struct {
	cfg   *config.Config
	svc   *mailer.Service
	guard *security.Guard
}

// Servers returns the submission server (STARTTLS) and, when SMTPS_ADDR is
// set, the implicit-TLS server. Neither is listening yet.
func Servers(cfg *config.Config, svc *mailer.Service, guard *security.Guard, tc *tls.Config) (submission, smtps *smtp.Server) {
	be := &backend{cfg: cfg, svc: svc, guard: guard}
	mk := func(addr string) *smtp.Server {
		s := smtp.NewServer(be)
		s.Addr = addr
		s.Domain = cfg.MailHostname
		s.ReadTimeout = 2 * time.Minute
		s.WriteTimeout = 2 * time.Minute
		s.MaxMessageBytes = cfg.MaxMessageBytes
		s.MaxRecipients = cfg.MaxRecipients
		s.MaxLineLength = 4000
		s.AllowInsecureAuth = cfg.SMTPAllowInsecureAuth
		s.TLSConfig = tc
		s.ErrorLog = slogAdapter{}
		return s
	}
	submission = mk(cfg.SMTPAddr)
	if cfg.SMTPSAddr != "" {
		smtps = mk(cfg.SMTPSAddr)
	}
	return submission, smtps
}

type slogAdapter struct{}

func (slogAdapter) Printf(format string, v ...any) { slog.Debug("smtp: " + fmt.Sprintf(format, v...)) }
func (slogAdapter) Println(v ...any)               { slog.Debug("smtp", "msg", v) }

func (b *backend) NewSession(c *smtp.Conn) (smtp.Session, error) {
	ip := security.HostIP(c.Conn().RemoteAddr().String())
	if b.guard.IsBlocked(ip) {
		return nil, &smtp.SMTPError{Code: 554, EnhancedCode: smtp.EnhancedCode{5, 7, 1}, Message: "Access denied"}
	}
	return &session{b: b, ip: ip}, nil
}

type session struct {
	b     *backend
	ip    string
	key   *store.APIKey
	from  string
	rcpts []string
}

func (s *session) AuthMechanisms() []string { return []string{sasl.Plain, sasl.Login} }

func (s *session) Auth(mech string) (sasl.Server, error) {
	check := func(username, password string) error { return s.login(username, password) }
	switch mech {
	case sasl.Plain:
		return sasl.NewPlainServer(func(identity, username, password string) error {
			if identity != "" && identity != username {
				return errors.New("identity not supported")
			}
			return check(username, password)
		}), nil
	case sasl.Login:
		return &loginServer{check: check}, nil
	}
	return nil, smtp.ErrAuthUnknownMechanism
}

var errAuthFailed = &smtp.SMTPError{Code: 535, EnhancedCode: smtp.EnhancedCode{5, 7, 8}, Message: "Authentication credentials invalid"}

func (s *session) login(username, password string) error {
	ctx := context.Background()
	if subtle.ConstantTimeCompare([]byte(username), []byte(s.b.cfg.SMTPUsername)) != 1 {
		s.b.guard.AuthFailed(ctx, s.ip, "SMTP")
		return errAuthFailed
	}
	k, err := s.b.svc.Authenticate(ctx, password)
	if err != nil {
		s.b.guard.AuthFailed(ctx, s.ip, "SMTP")
		return errAuthFailed
	}
	if !k.AllowSMTP {
		return &smtp.SMTPError{Code: 535, EnhancedCode: smtp.EnhancedCode{5, 7, 8}, Message: "This API key is not enabled for SMTP"}
	}
	if !security.IPAllowed(s.ip, k.IPs) {
		return &smtp.SMTPError{Code: 535, EnhancedCode: smtp.EnhancedCode{5, 7, 1}, Message: "This API key is not allowed from your IP address"}
	}
	s.key = k
	return nil
}

func (s *session) Mail(from string, _ *smtp.MailOptions) error {
	if s.key == nil {
		return smtp.ErrAuthRequired
	}
	if _, err := s.b.svc.CheckSender(context.Background(), s.key, from); err != nil {
		return mapErr(err)
	}
	s.from = from
	s.rcpts = nil
	return nil
}

func (s *session) Rcpt(to string, _ *smtp.RcptOptions) error {
	if s.key == nil {
		return smtp.ErrAuthRequired
	}
	if err := s.b.svc.CheckRecipient(s.key, to); err != nil {
		return mapErr(err)
	}
	s.rcpts = append(s.rcpts, to)
	return nil
}

func (s *session) Data(r io.Reader) error {
	if s.key == nil {
		return smtp.ErrAuthRequired
	}
	var buf bytes.Buffer
	if _, err := io.Copy(&buf, r); err != nil {
		return err
	}
	_, err := s.b.svc.Submit(context.Background(), mailer.Submission{
		Key: s.key, Source: "smtp", ClientIP: s.ip, EnvelopeFrom: s.from, Rcpts: s.rcpts, Raw: buf.Bytes(),
	})
	if err != nil {
		s.b.svc.RejectLog(context.Background(), "smtp", s.ip, s.key.Name, err)
		return mapErr(err)
	}
	return nil
}

func (s *session) Reset() {
	s.from = ""
	s.rcpts = nil
}

func (s *session) Logout() error { return nil }

func mapErr(err error) error {
	var pe *mailer.PolicyError
	switch {
	case errors.As(err, &pe):
		return &smtp.SMTPError{Code: 550, EnhancedCode: smtp.EnhancedCode{5, 7, 1}, Message: pe.Msg}
	case errors.Is(err, mailer.ErrRateLimited):
		return &smtp.SMTPError{Code: 451, EnhancedCode: smtp.EnhancedCode{4, 7, 1}, Message: "Rate limit exceeded, try again later"}
	case errors.Is(err, mailer.ErrUnauthorized):
		return errAuthFailed
	}
	slog.Error("smtp submission", "err", err)
	return &smtp.SMTPError{Code: 451, EnhancedCode: smtp.EnhancedCode{4, 3, 0}, Message: "Temporary server error"}
}

// loginServer implements the (non-standard but widely used) AUTH LOGIN.
type loginServer struct {
	check    func(username, password string) error
	step     int
	username string
}

func (l *loginServer) Next(response []byte) (challenge []byte, done bool, err error) {
	switch l.step {
	case 0:
		l.step++
		if len(response) > 0 { // initial response carries the username
			l.username = string(response)
			l.step++
			return []byte("Password:"), false, nil
		}
		return []byte("Username:"), false, nil
	case 1:
		l.username = string(response)
		l.step++
		return []byte("Password:"), false, nil
	case 2:
		l.step++
		return nil, true, l.check(l.username, string(response))
	}
	return nil, true, errors.New("unexpected client response")
}
