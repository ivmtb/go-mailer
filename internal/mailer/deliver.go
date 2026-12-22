package mailer

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"sort"
	"strings"
	"time"

	"net/smtp"
	"net/textproto"

	"go-mailer/internal/config"
	"go-mailer/internal/store"
)

// Retry schedule after the Nth failed attempt.
var backoff = []time.Duration{
	1 * time.Minute, 5 * time.Minute, 15 * time.Minute, 1 * time.Hour,
	4 * time.Hour, 8 * time.Hour, 12 * time.Hour, 24 * time.Hour,
}

type outcome struct {
	code      int
	msg       string
	permanent bool
	noConnect bool // could not reach any server (e.g. port 25 blocked)
	via       string
}

func (o *outcome) Error() string { return o.msg }

// RunWorkers processes the queue until ctx is cancelled.
func (s *Service) RunWorkers(ctx context.Context) {
	if err := s.st.ResetInFlight(ctx); err != nil {
		slog.Error("reset in-flight deliveries", "err", err)
	}
	for i := 0; i < s.cfg.Workers; i++ {
		go s.worker(ctx)
	}
	go s.housekeeping(ctx)
}

func (s *Service) worker(ctx context.Context) {
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		d, err := s.st.ClaimDue(ctx)
		if err != nil {
			slog.Error("claim delivery", "err", err)
		}
		if d != nil {
			s.process(ctx, d)
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		case <-tick.C:
		}
	}
}

func (s *Service) housekeeping(ctx context.Context) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		if n, err := s.st.Purge(ctx, s.cfg.RetentionDays); err != nil {
			slog.Error("purge", "err", err)
		} else if n > 0 {
			slog.Info("purged old messages", "count", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (s *Service) process(ctx context.Context, d *store.Delivery) {
	m, err := s.st.GetMessage(ctx, d.MessageID)
	attempts := d.Attempts + 1
	if err != nil || len(m.Raw) == 0 {
		_ = s.st.FinishDelivery(ctx, d.ID, store.StatusFailed, attempts, time.Now(), 0, "message body no longer available", "")
		return
	}

	o := s.deliver(ctx, m.MailFrom, d.Rcpt, m.Raw)
	ev := store.Event{MessageID: m.ID, DeliveryID: d.ID, Kind: "delivery"}

	switch {
	case o == nil:
		// unreachable: deliver always returns an outcome
	case o.code >= 200 && o.code < 300:
		_ = s.st.FinishDelivery(ctx, d.ID, store.StatusSent, attempts, time.Now(), o.code, o.msg, o.via)
		ev.Text = fmt.Sprintf("delivered to %s via %s (attempt %d): %d %s", d.Rcpt, o.via, attempts, o.code, o.msg)
		slog.Info("delivered", "id", m.ID, "rcpt", d.Rcpt, "via", o.via)
	case o.permanent:
		_ = s.st.FinishDelivery(ctx, d.ID, store.StatusFailed, attempts, time.Now(), o.code, o.msg, o.via)
		ev.Level = "error"
		ev.Text = fmt.Sprintf("permanent failure for %s via %s: %d %s", d.Rcpt, o.via, o.code, o.msg)
		if isMailboxError(o) {
			_ = s.st.AddSuppression(ctx, d.Rcpt, fmt.Sprintf("%d %s", o.code, truncate(o.msg, 200)))
			ev.Text += " (recipient added to suppression list)"
		}
		slog.Warn("delivery failed", "id", m.ID, "rcpt", d.Rcpt, "code", o.code, "err", o.msg)
	case attempts >= s.cfg.MaxAttempts:
		_ = s.st.FinishDelivery(ctx, d.ID, store.StatusFailed, attempts, time.Now(), o.code, o.msg, o.via)
		ev.Level = "error"
		ev.Text = fmt.Sprintf("giving up on %s after %d attempts: %s", d.Rcpt, attempts, o.msg)
		slog.Warn("delivery failed, max attempts", "id", m.ID, "rcpt", d.Rcpt, "err", o.msg)
	default:
		wait := backoff[min(attempts-1, len(backoff)-1)]
		next := time.Now().Add(wait)
		_ = s.st.FinishDelivery(ctx, d.ID, store.StatusDeferred, attempts, next, o.code, o.msg, o.via)
		ev.Level = "warn"
		ev.Text = fmt.Sprintf("temporary failure for %s (attempt %d), retry in %s: %s", d.Rcpt, attempts, wait, o.msg)
		slog.Warn("delivery deferred", "id", m.ID, "rcpt", d.Rcpt, "retry_in", wait, "err", o.msg)
	}
	s.st.AddEvent(ctx, ev)
	if !s.cfg.KeepBodies {
		_ = s.st.DropBodyIfDone(ctx, m.ID)
	}
}

// isMailboxError reports whether a 5xx means the address itself is bad
// (enhanced status 5.1.x), which warrants suppressing future sends.
func isMailboxError(o *outcome) bool {
	if o.code < 500 {
		return false
	}
	m := strings.ToLower(o.msg)
	return strings.HasPrefix(m, "5.1.") || strings.Contains(m, " 5.1.") ||
		strings.Contains(m, "user unknown") || strings.Contains(m, "does not exist") || strings.Contains(m, "no such user")
}

// deliver performs one attempt according to the configured mode.
func (s *Service) deliver(ctx context.Context, from, rcpt string, raw []byte) *outcome {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	switch s.cfg.DeliveryMode {
	case config.DeliveryRelay:
		return s.sendRelay(ctx, from, rcpt, raw)
	case config.DeliveryDirectOrRelay:
		o := s.sendDirect(ctx, from, rcpt, raw)
		if o.noConnect {
			r := s.sendRelay(ctx, from, rcpt, raw)
			r.msg += " (direct delivery unreachable: " + o.msg + ")"
			return r
		}
		return o
	default:
		return s.sendDirect(ctx, from, rcpt, raw)
	}
}

// ---------------------------------------------------------------- direct

func (s *Service) sendDirect(ctx context.Context, from, rcpt string, raw []byte) *outcome {
	domain := DomainOf(rcpt)
	hosts, perm, err := lookupMX(ctx, domain)
	if err != nil {
		return &outcome{msg: err.Error(), permanent: perm, via: "mx:" + domain}
	}
	var errs []string
	connected := false
	for _, host := range hosts {
		o := s.trySMTP(ctx, host, 25, from, rcpt, raw)
		if !o.noConnect {
			connected = true
		}
		// Success or a definitive answer from a server: stop. On connection
		// problems or 4xx try the next MX.
		if o.code >= 200 && o.code < 300 || o.permanent {
			return o
		}
		errs = append(errs, host+": "+o.msg)
	}
	return &outcome{msg: strings.Join(errs, "; "), noConnect: !connected, via: "mx:" + domain}
}

func lookupMX(ctx context.Context, domain string) (hosts []string, permanent bool, err error) {
	mxs, err := net.DefaultResolver.LookupMX(ctx, domain)
	if err != nil {
		var dnsErr *net.DNSError
		if errors.As(err, &dnsErr) && dnsErr.IsNotFound {
			// No MX: fall back to the implicit MX (the domain itself) if it resolves.
			if _, aerr := net.DefaultResolver.LookupHost(ctx, domain); aerr == nil {
				return []string{domain}, false, nil
			}
			return nil, true, fmt.Errorf("domain %s does not exist or has no mail server", domain)
		}
		return nil, false, fmt.Errorf("MX lookup for %s failed: %v", domain, err)
	}
	sort.SliceStable(mxs, func(i, j int) bool { return mxs[i].Pref < mxs[j].Pref })
	for _, mx := range mxs {
		h := strings.TrimSuffix(mx.Host, ".")
		if h == "" { // RFC 7505 null MX
			return nil, true, fmt.Errorf("domain %s does not accept mail (null MX)", domain)
		}
		hosts = append(hosts, h)
	}
	if len(hosts) == 0 {
		return []string{domain}, false, nil
	}
	return hosts, false, nil
}

// trySMTP delivers to one MX host using opportunistic STARTTLS.
func (s *Service) trySMTP(ctx context.Context, host string, port int, from, rcpt string, raw []byte) *outcome {
	via := fmt.Sprintf("%s:%d", host, port)
	o := s.smtpSession(ctx, via, host, from, rcpt, raw, false)
	if o.tlsFailed {
		// Like Postfix "may" security level: retry with unverified TLS
		// rather than failing on self-signed / mismatched MX certificates.
		o = s.smtpSession(ctx, via, host, from, rcpt, raw, true)
	}
	return &o.outcome
}

type sessionOutcome struct {
	outcome
	tlsFailed bool
}

func (s *Service) smtpSession(ctx context.Context, addr, host, from, rcpt string, raw []byte, insecureTLS bool) sessionOutcome {
	dialer := &net.Dialer{Timeout: 30 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return sessionOutcome{outcome: outcome{msg: "connect: " + err.Error(), noConnect: true, via: addr}}
	}
	_ = conn.SetDeadline(time.Now().Add(5 * time.Minute))
	c, err := smtp.NewClient(conn, host)
	if err != nil {
		conn.Close()
		return sessionOutcome{outcome: smtpOutcome(err, addr)}
	}
	defer c.Close()
	if err := c.Hello(s.cfg.MailHostname); err != nil {
		return sessionOutcome{outcome: smtpOutcome(err, addr)}
	}
	if ok, _ := c.Extension("STARTTLS"); ok {
		tc := &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12, InsecureSkipVerify: insecureTLS} //nolint:gosec // opportunistic TLS fallback
		if err := c.StartTLS(tc); err != nil {
			var te *textproto.Error
			if errors.As(err, &te) {
				return sessionOutcome{outcome: smtpOutcome(err, addr)}
			}
			return sessionOutcome{outcome: outcome{msg: "starttls: " + err.Error(), via: addr}, tlsFailed: !insecureTLS}
		}
	}
	return sessionOutcome{outcome: transact(c, from, rcpt, raw, addr)}
}

func transact(c *smtp.Client, from, rcpt string, raw []byte, via string) outcome {
	if err := c.Mail(from); err != nil {
		return smtpOutcome(err, via)
	}
	if err := c.Rcpt(rcpt); err != nil {
		return smtpOutcome(err, via)
	}
	w, err := c.Data()
	if err != nil {
		return smtpOutcome(err, via)
	}
	if _, err := w.Write(raw); err != nil {
		return smtpOutcome(err, via)
	}
	if err := w.Close(); err != nil {
		return smtpOutcome(err, via)
	}
	_ = c.Quit()
	return outcome{code: 250, msg: "OK queued by remote server", via: via}
}

func smtpOutcome(err error, via string) outcome {
	var te *textproto.Error
	if errors.As(err, &te) {
		return outcome{code: te.Code, msg: strings.TrimSpace(te.Msg), permanent: te.Code >= 500, via: via}
	}
	return outcome{msg: err.Error(), via: via}
}

// ---------------------------------------------------------------- relay

func (s *Service) sendRelay(ctx context.Context, from, rcpt string, raw []byte) *outcome {
	addr := net.JoinHostPort(s.cfg.RelayHost, fmt.Sprint(s.cfg.RelayPort))
	via := "relay:" + addr
	dialer := &net.Dialer{Timeout: 30 * time.Second}
	tc := &tls.Config{ServerName: s.cfg.RelayHost, MinVersion: tls.VersionTLS12}

	var conn net.Conn
	var err error
	if s.cfg.RelayTLS == "tls" {
		conn, err = (&tls.Dialer{NetDialer: dialer, Config: tc}).DialContext(ctx, "tcp", addr)
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return &outcome{msg: "connect: " + err.Error(), noConnect: true, via: via}
	}
	_ = conn.SetDeadline(time.Now().Add(5 * time.Minute))
	c, err := smtp.NewClient(conn, s.cfg.RelayHost)
	if err != nil {
		conn.Close()
		o := smtpOutcome(err, via)
		return &o
	}
	defer c.Close()
	if err := c.Hello(s.cfg.MailHostname); err != nil {
		o := smtpOutcome(err, via)
		return &o
	}
	if s.cfg.RelayTLS == "starttls" {
		if err := c.StartTLS(tc); err != nil {
			o := smtpOutcome(err, via)
			o.msg = "starttls: " + o.msg
			return &o
		}
	}
	if s.cfg.RelayUsername != "" {
		if err := c.Auth(plainAuth{s.cfg.RelayUsername, s.cfg.RelayPassword}); err != nil {
			o := smtpOutcome(err, via)
			o.msg = "relay authentication failed: " + o.msg
			o.permanent = false // a credentials problem should not drop mail; retry after fixing config
			return &o
		}
	}
	o := transact(c, from, rcpt, raw, via)
	return &o
}

// plainAuth is AUTH PLAIN without net/smtp's localhost/TLS restriction (the
// operator explicitly chose RELAY_TLS).
type plainAuth struct{ user, pass string }

func (a plainAuth) Start(*smtp.ServerInfo) (string, []byte, error) {
	return "PLAIN", []byte("\x00" + a.user + "\x00" + a.pass), nil
}

func (a plainAuth) Next(_ []byte, more bool) ([]byte, error) {
	if more {
		return nil, errors.New("unexpected server challenge")
	}
	return nil, nil
}

// ProbePort25 checks whether outbound port 25 is open (used by the dashboard).
func (s *Service) ProbePort25(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	hosts, _, err := lookupMX(ctx, "gmail.com")
	if err != nil {
		return err
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(hosts[0], "25"))
	if err != nil {
		return err
	}
	buf := make([]byte, 3)
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, rerr := conn.Read(buf)
	conn.Close()
	if rerr != nil {
		return fmt.Errorf("connected but no greeting: %w", rerr)
	}
	if !bytes.Equal(buf, []byte("220")) {
		return fmt.Errorf("unexpected greeting %q", buf)
	}
	return nil
}
