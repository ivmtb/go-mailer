package mailer

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/emersion/go-msgauth/dkim"

	"go-mailer/internal/config"
	"go-mailer/internal/security"
	"go-mailer/internal/store"
)

func TestBuildSignVerify(t *testing.T) {
	req := &SendRequest{
		From:        "Acme Šop <no-reply@example.com>",
		To:          AddressList{"user@example.org"},
		Bcc:         AddressList{"hidden@example.net"},
		ReplyTo:     AddressList{"visitor@example.net"},
		Subject:     "Reset your password – čšž",
		Text:        "Hello\nline 2",
		HTML:        "<p>Hello</p>",
		Headers:     map[string]string{"X-Tag": "reset"},
		Attachments: []Attachment{{Filename: "a.txt", Content: "aGVsbG8="}},
	}
	raw, from, rcpts, err := req.Build("mail.example.com")
	if err != nil {
		t.Fatal(err)
	}
	if from != "no-reply@example.com" {
		t.Fatalf("from = %q", from)
	}
	if len(rcpts) != 2 {
		t.Fatalf("rcpts = %v", rcpts)
	}
	if bytes.Contains(raw, []byte("hidden@example.net")) {
		t.Fatal("bcc leaked into headers")
	}
	prepared, msgID := prepareMessage(raw, "mail.example.com")
	if msgID == "" {
		t.Fatal("no message id")
	}

	key, err := GenerateDKIMKey()
	if err != nil {
		t.Fatal(err)
	}
	signed, err := SignDKIM(prepared, "example.com", "gm1", key)
	if err != nil {
		t.Fatal(err)
	}
	rec, _ := DKIMRecord(key)
	verifs, err := dkim.VerifyWithOptions(bytes.NewReader(signed), &dkim.VerifyOptions{
		LookupTXT: func(domain string) ([]string, error) {
			if domain != "gm1._domainkey.example.com" {
				return nil, errors.New("unexpected lookup " + domain)
			}
			return []string{rec}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(verifs) != 1 || verifs[0].Err != nil {
		t.Fatalf("dkim verification failed: %+v", verifs)
	}
}

func TestPrepareMessageStripsBcc(t *testing.T) {
	in := "From: a@example.com\nTo: b@example.org\nBcc: secret@example.net,\n  other@example.net\nSubject: hi\n\nbody\n"
	out, id := prepareMessage([]byte(in), "mail.example.com")
	s := string(out)
	if strings.Contains(s, "secret@") || strings.Contains(s, "other@") {
		t.Fatalf("bcc not stripped:\n%s", s)
	}
	if !strings.Contains(s, "Message-ID: <"+id+">\r\n") || !strings.Contains(s, "\r\nDate: ") && !strings.HasPrefix(s, "Date: ") {
		t.Fatalf("missing generated headers:\n%s", s)
	}
	if !strings.HasSuffix(s, "\r\n\r\nbody\r\n") {
		t.Fatalf("body/CRLF wrong: %q", s)
	}
}

func TestAPIKeyFormat(t *testing.T) {
	k, p, err := GenerateAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(k, "gm_") || len(k) != 43 || !strings.HasPrefix(k, p) {
		t.Fatalf("bad key %q / %q", k, p)
	}
}

func TestSubmitPolicy(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	pemKey, _ := GenerateDKIMKey()
	if _, err := st.CreateDomain(ctx, "example.com", "gm1", pemKey); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateDomain(ctx, "other.com", "gm1", pemKey); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{MailHostname: "mail.example.com", MaxRecipients: 10, MaxMessageBytes: 1 << 20,
		RateKeyPerMinute: 2, RateKeyPerHour: 100}
	svc := New(cfg, st, security.NewLimiter())

	key := &store.APIKey{Name: "contact", Domains: []string{"example.com"}, Recipients: []string{"info@example.com"}, AllowAPI: true, Active: true}
	key.ID, _ = st.CreateAPIKey(ctx, key, "h1")

	send := func(from, to string) error {
		req := &SendRequest{From: from, To: AddressList{to}, Subject: "s", Text: "t"}
		raw, f, r, err := req.Build(cfg.MailHostname)
		if err != nil {
			return err
		}
		_, err = svc.Submit(ctx, Submission{Key: key, Source: "api", EnvelopeFrom: f, Rcpts: r, Raw: raw})
		return err
	}
	var pe *PolicyError
	if err := send("x@unknown.com", "info@example.com"); !errors.As(err, &pe) {
		t.Fatalf("unknown domain: %v", err)
	}
	if err := send("x@other.com", "info@example.com"); !errors.As(err, &pe) {
		t.Fatalf("domain not allowed for key: %v", err)
	}
	if err := send("x@example.com", "attacker@evil.com"); !errors.As(err, &pe) {
		t.Fatalf("recipient restriction: %v", err)
	}
	if err := send("x@example.com", "info@example.com"); err != nil {
		t.Fatalf("allowed send: %v", err)
	}
	if err := send("x@example.com", "info@example.com"); err != nil {
		t.Fatalf("second send: %v", err)
	}
	if err := send("x@example.com", "info@example.com"); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("rate limit: %v", err)
	}
	list, total, _ := st.ListDeliveries(ctx, store.DeliveryFilter{})
	if total != 2 || list[0].Status != store.StatusQueued {
		t.Fatalf("deliveries: %d", total)
	}
	d, _ := st.ClaimDue(ctx)
	if d == nil {
		t.Fatal("nothing claimed")
	}
}
