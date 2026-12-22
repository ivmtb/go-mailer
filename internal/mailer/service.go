// Package mailer holds the core logic: authentication, sending policy,
// DKIM signing, queueing and delivery.
package mailer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/mail"
	"slices"
	"strings"
	"time"

	"go-mailer/internal/config"
	"go-mailer/internal/security"
	"go-mailer/internal/store"
)

var jsonUnmarshal = json.Unmarshal

var (
	ErrUnauthorized = errors.New("invalid or inactive API key")
	ErrRateLimited  = errors.New("rate limit exceeded")
)

// PolicyError is returned when a message violates sending policy.
type PolicyError struct{ Msg string }

func (e *PolicyError) Error() string { return e.Msg }

func policy(format string, a ...any) error { return &PolicyError{Msg: fmt.Sprintf(format, a...)} }

type Service struct {
	cfg  *config.Config
	st   *store.Store
	lim  *security.Limiter
	wake chan struct{}
}

func New(cfg *config.Config, st *store.Store, lim *security.Limiter) *Service {
	return &Service{cfg: cfg, st: st, lim: lim, wake: make(chan struct{}, 1)}
}

// Authenticate resolves an API key.
func (s *Service) Authenticate(ctx context.Context, key string) (*store.APIKey, error) {
	key = strings.TrimSpace(key)
	if !strings.HasPrefix(key, "gm_") {
		return nil, ErrUnauthorized
	}
	k, err := s.st.GetAPIKeyByHash(ctx, HashAPIKey(key))
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrUnauthorized
	}
	if err != nil {
		return nil, err
	}
	if !k.Active {
		return nil, ErrUnauthorized
	}
	return k, nil
}

type Submission struct {
	Key          *store.APIKey
	Source       string // "api", "smtp" or "admin"
	ClientIP     string
	EnvelopeFrom string
	Rcpts        []string
	Raw          []byte
}

type Result struct {
	ID         int64    `json:"id"`
	MessageID  string   `json:"message_id"`
	Queued     []string `json:"queued"`
	Suppressed []string `json:"suppressed,omitempty"`
}

// CheckSender validates that the key may send from the given address.
func (s *Service) CheckSender(ctx context.Context, key *store.APIKey, addr string) (*store.Domain, error) {
	dom := DomainOf(addr)
	if dom == "" {
		return nil, policy("invalid sender address %q", addr)
	}
	d, err := s.st.GetDomainByName(ctx, dom)
	if errors.Is(err, store.ErrNotFound) || (err == nil && !d.Active) {
		return nil, policy("sending from domain %q is not allowed", dom)
	}
	if err != nil {
		return nil, err
	}
	if key != nil && len(key.Domains) > 0 && !slices.Contains(key.Domains, dom) {
		return nil, policy("this API key may not send from domain %q", dom)
	}
	return d, nil
}

// CheckRecipient validates a single recipient against the key's restrictions.
func (s *Service) CheckRecipient(key *store.APIKey, rcpt string) error {
	a, err := mail.ParseAddress(rcpt)
	if err != nil || DomainOf(a.Address) == "" {
		return policy("invalid recipient address %q", rcpt)
	}
	if key == nil || len(key.Recipients) == 0 {
		return nil
	}
	addr := strings.ToLower(a.Address)
	dom := "@" + DomainOf(addr)
	for _, allowed := range key.Recipients {
		if allowed == addr || allowed == dom || "@"+allowed == dom {
			return nil
		}
	}
	return policy("this API key may not send to %q", rcpt)
}

// CheckRate applies the per-IP and per-key limits for one message.
func (s *Service) CheckRate(key *store.APIKey, ip string) error {
	if ip != "" && !s.lim.Allow("ip:"+ip, s.cfg.RateIPPerMinute, time.Minute) {
		return ErrRateLimited
	}
	if key == nil {
		return nil
	}
	perMin, perHour := s.cfg.RateKeyPerMinute, s.cfg.RateKeyPerHour
	if key.RatePerMinute > 0 {
		perMin = key.RatePerMinute
	}
	if key.RatePerHour > 0 {
		perHour = key.RatePerHour
	}
	id := fmt.Sprint(key.ID)
	if !s.lim.Allow("key-m:"+id, perMin, time.Minute) || !s.lim.Allow("key-h:"+id, perHour, time.Hour) {
		return ErrRateLimited
	}
	return nil
}

// Submit validates, signs and queues a message.
func (s *Service) Submit(ctx context.Context, sub Submission) (*Result, error) {
	if sub.Key != nil && !sub.Key.Active {
		return nil, ErrUnauthorized
	}
	if len(sub.Rcpts) == 0 {
		return nil, policy("no recipients")
	}
	if len(sub.Rcpts) > s.cfg.MaxRecipients {
		return nil, policy("too many recipients (max %d)", s.cfg.MaxRecipients)
	}
	if int64(len(sub.Raw)) > s.cfg.MaxMessageBytes {
		return nil, policy("message too large (max %d MB)", s.cfg.MaxMessageBytes/1024/1024)
	}
	if _, err := s.CheckSender(ctx, sub.Key, sub.EnvelopeFrom); err != nil {
		return nil, err
	}
	raw, messageID := prepareMessage(sub.Raw, s.cfg.MailHostname)
	hdrFrom, subject, err := headerFromAndSubject(raw)
	if err != nil {
		return nil, policy("%s", err.Error())
	}
	// DKIM must be signed with the domain of the visible From header for
	// DMARC alignment, so that domain must be allowed too.
	dom, err := s.CheckSender(ctx, sub.Key, hdrFrom)
	if err != nil {
		return nil, err
	}

	seen := map[string]bool{}
	var rcpts []string
	for _, r := range sub.Rcpts {
		if err := s.CheckRecipient(sub.Key, r); err != nil {
			return nil, err
		}
		a, _ := mail.ParseAddress(r)
		l := strings.ToLower(a.Address)
		if !seen[l] {
			seen[l] = true
			rcpts = append(rcpts, a.Address)
		}
	}

	if err := s.CheckRate(sub.Key, sub.ClientIP); err != nil {
		return nil, err
	}
	// Per-recipient limit protects third-party inboxes (e.g. password-reset
	// flooding). Keys locked to fixed recipients only mail their owner.
	if sub.Key != nil && len(sub.Key.Recipients) == 0 {
		for _, r := range rcpts {
			if !s.lim.Allow("rcpt:"+strings.ToLower(r), s.cfg.RateRcptPerHour, time.Hour) {
				return nil, ErrRateLimited
			}
		}
	}

	suppressed := map[string]bool{}
	res := &Result{MessageID: messageID}
	for _, r := range rcpts {
		ok, err := s.st.IsSuppressed(ctx, r)
		if err != nil {
			return nil, err
		}
		if ok {
			suppressed[strings.ToLower(r)] = true
			res.Suppressed = append(res.Suppressed, r)
		} else {
			res.Queued = append(res.Queued, r)
		}
	}

	signed, err := SignDKIM(raw, dom.Name, dom.DKIMSelector, dom.DKIMPrivateKey)
	if err != nil {
		return nil, err
	}

	m := &store.Message{
		MessageID: messageID, Source: sub.Source, ClientIP: sub.ClientIP,
		MailFrom: sub.EnvelopeFrom, Subject: truncate(subject, 300), Raw: signed,
	}
	if sub.Key != nil {
		m.APIKeyID, m.APIKeyName = sub.Key.ID, sub.Key.Name
		s.st.TouchAPIKey(ctx, sub.Key.ID)
	}
	id, err := s.st.CreateMessage(ctx, m, rcpts, suppressed)
	if err != nil {
		return nil, err
	}
	res.ID = id
	text := fmt.Sprintf("accepted via %s from %s for %s", sub.Source, sub.EnvelopeFrom, strings.Join(rcpts, ", "))
	if m.APIKeyName != "" {
		text += " (key: " + m.APIKeyName + ")"
	}
	s.st.AddEvent(ctx, store.Event{Kind: "accepted", MessageID: id, IP: sub.ClientIP, Text: text})
	if len(res.Suppressed) > 0 {
		s.st.AddEvent(ctx, store.Event{Level: "warn", Kind: "suppressed", MessageID: id,
			Text: "not sent to suppressed recipients: " + strings.Join(res.Suppressed, ", ")})
	}
	slog.Info("message accepted", "id", id, "source", sub.Source, "from", sub.EnvelopeFrom, "rcpts", len(rcpts), "ip", sub.ClientIP)
	s.Wake()
	return res, nil
}

// Wake nudges an idle worker.
func (s *Service) Wake() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// RejectLog records a refused submission in the event log.
func (s *Service) RejectLog(ctx context.Context, source, ip, keyName string, err error) {
	text := fmt.Sprintf("rejected %s submission: %v", source, err)
	if keyName != "" {
		text += " (key: " + keyName + ")"
	}
	s.st.AddEvent(ctx, store.Event{Level: "warn", Kind: "rejected", IP: ip, Text: text})
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
