package mailer

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"net/textproto"
	"regexp"
	"strings"
	"time"
)

// ---------------------------------------------------------------- raw header helpers

// normalizeCRLF converts any line ending style to CRLF.
func normalizeCRLF(b []byte) []byte {
	b = bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n"))
	b = bytes.ReplaceAll(b, []byte("\r"), []byte("\n"))
	return bytes.ReplaceAll(b, []byte("\n"), []byte("\r\n"))
}

// splitMessage returns the header block (without the blank line) and body.
func splitMessage(raw []byte) (header, body []byte) {
	if i := bytes.Index(raw, []byte("\r\n\r\n")); i >= 0 {
		return raw[:i+2], raw[i+4:]
	}
	return raw, nil
}

// headerFields splits a header block into unfolded fields, keeping the raw
// text (including folding) of each.
func headerFields(header []byte) []string {
	var fields []string
	for _, line := range strings.SplitAfter(string(header), "\r\n") {
		if line == "" {
			continue
		}
		if (line[0] == ' ' || line[0] == '\t') && len(fields) > 0 {
			fields[len(fields)-1] += line
			continue
		}
		fields = append(fields, line)
	}
	return fields
}

func fieldName(f string) string {
	if i := strings.IndexByte(f, ':'); i > 0 {
		return strings.ToLower(strings.TrimSpace(f[:i]))
	}
	return ""
}

func headerNames(raw []byte) map[string]bool {
	h, _ := splitMessage(raw)
	m := map[string]bool{}
	for _, f := range headerFields(h) {
		m[fieldName(f)] = true
	}
	return m
}

// prepareMessage normalises line endings, removes Bcc and any existing
// DKIM-Signature headers, and adds Message-ID / Date when missing.
func prepareMessage(raw []byte, hostname string) (out []byte, messageID string) {
	raw = normalizeCRLF(raw)
	header, body := splitMessage(raw)
	var kept []string
	for _, f := range headerFields(header) {
		switch fieldName(f) {
		case "bcc", "dkim-signature", "return-path":
			continue
		case "message-id":
			messageID = strings.TrimSpace(f[strings.IndexByte(f, ':')+1:])
		}
		kept = append(kept, f)
	}
	var b bytes.Buffer
	if messageID == "" {
		messageID = NewMessageID(hostname)
		b.WriteString("Message-ID: " + messageID + "\r\n")
	}
	h := map[string]bool{}
	for _, f := range kept {
		h[fieldName(f)] = true
	}
	if !h["date"] {
		b.WriteString("Date: " + time.Now().Format(time.RFC1123Z) + "\r\n")
	}
	for _, f := range kept {
		b.WriteString(f)
	}
	b.WriteString("\r\n")
	b.Write(body)
	return b.Bytes(), strings.Trim(messageID, "<> ")
}

func NewMessageID(hostname string) string {
	r := make([]byte, 12)
	_, _ = rand.Read(r)
	return fmt.Sprintf("<%d.%s@%s>", time.Now().UnixNano(), hex.EncodeToString(r), hostname)
}

// ---------------------------------------------------------------- API message builder

type Attachment struct {
	Filename    string `json:"filename"`
	Content     string `json:"content"` // base64
	ContentType string `json:"content_type"`
}

// AddressList accepts either a JSON string or an array of strings.
type AddressList []string

func (a *AddressList) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) > 0 && b[0] == '"' {
		var s string
		if err := jsonUnmarshal(b, &s); err != nil {
			return err
		}
		if s != "" {
			*a = AddressList{s}
		}
		return nil
	}
	var l []string
	if err := jsonUnmarshal(b, &l); err != nil {
		return err
	}
	*a = l
	return nil
}

type SendRequest struct {
	From        string            `json:"from"`
	To          AddressList       `json:"to"`
	Cc          AddressList       `json:"cc"`
	Bcc         AddressList       `json:"bcc"`
	ReplyTo     AddressList       `json:"reply_to"`
	Subject     string            `json:"subject"`
	Text        string            `json:"text"`
	HTML        string            `json:"html"`
	Headers     map[string]string `json:"headers"`
	Attachments []Attachment      `json:"attachments"`
}

var allowedCustomHeader = regexp.MustCompile(`(?i)^(x-[a-z0-9-]+|in-reply-to|references|list-unsubscribe|list-unsubscribe-post|list-id|auto-submitted|precedence)$`)

func parseAddrs(field string, l []string) ([]*mail.Address, error) {
	var out []*mail.Address
	for _, s := range l {
		if strings.TrimSpace(s) == "" {
			continue
		}
		parsed, err := mail.ParseAddressList(s)
		if err != nil {
			return nil, fmt.Errorf("invalid %s address %q", field, s)
		}
		out = append(out, parsed...)
	}
	return out, nil
}

func joinAddrs(l []*mail.Address) string {
	s := make([]string, len(l))
	for i, a := range l {
		s[i] = a.String()
	}
	return strings.Join(s, ", ")
}

func noCRLF(s string) bool { return !strings.ContainsAny(s, "\r\n") }

// Build turns an API request into a raw RFC 5322 message. It returns the
// envelope sender and the list of all envelope recipients.
func (r *SendRequest) Build(hostname string) (raw []byte, from string, rcpts []string, err error) {
	if strings.TrimSpace(r.From) == "" {
		return nil, "", nil, errors.New("from is required")
	}
	fromAddr, err := mail.ParseAddress(r.From)
	if err != nil {
		return nil, "", nil, fmt.Errorf("invalid from address %q", r.From)
	}
	to, err := parseAddrs("to", r.To)
	if err != nil {
		return nil, "", nil, err
	}
	cc, err := parseAddrs("cc", r.Cc)
	if err != nil {
		return nil, "", nil, err
	}
	bcc, err := parseAddrs("bcc", r.Bcc)
	if err != nil {
		return nil, "", nil, err
	}
	replyTo, err := parseAddrs("reply_to", r.ReplyTo)
	if err != nil {
		return nil, "", nil, err
	}
	if len(to)+len(cc)+len(bcc) == 0 {
		return nil, "", nil, errors.New("at least one recipient (to, cc or bcc) is required")
	}
	if strings.TrimSpace(r.Subject) == "" {
		return nil, "", nil, errors.New("subject is required")
	}
	if !noCRLF(r.Subject) {
		return nil, "", nil, errors.New("subject must not contain line breaks")
	}
	if r.Text == "" && r.HTML == "" {
		return nil, "", nil, errors.New("text or html body is required")
	}

	var h bytes.Buffer
	hdr := func(k, v string) { h.WriteString(k + ": " + v + "\r\n") }
	hdr("From", fromAddr.String())
	if len(to) > 0 {
		hdr("To", joinAddrs(to))
	} else {
		hdr("To", "undisclosed-recipients:;")
	}
	if len(cc) > 0 {
		hdr("Cc", joinAddrs(cc))
	}
	if len(replyTo) > 0 {
		hdr("Reply-To", joinAddrs(replyTo))
	}
	hdr("Subject", mime.QEncoding.Encode("utf-8", r.Subject))
	hdr("Date", time.Now().Format(time.RFC1123Z))
	hdr("Message-ID", NewMessageID(hostname))
	hdr("MIME-Version", "1.0")
	for k, v := range r.Headers {
		if !allowedCustomHeader.MatchString(k) {
			return nil, "", nil, fmt.Errorf("header %q is not allowed (use X-* or threading/list headers)", k)
		}
		if !noCRLF(v) {
			return nil, "", nil, fmt.Errorf("header %q must not contain line breaks", k)
		}
		hdr(textproto.CanonicalMIMEHeaderKey(k), mime.QEncoding.Encode("utf-8", v))
	}

	var body bytes.Buffer
	ctype, err := writeBody(&body, r)
	if err != nil {
		return nil, "", nil, err
	}
	hdr("Content-Type", ctype)
	if !strings.HasPrefix(ctype, "multipart/") {
		hdr("Content-Transfer-Encoding", "quoted-printable")
	}
	h.WriteString("\r\n")
	h.Write(body.Bytes())

	for _, l := range [][]*mail.Address{to, cc, bcc} {
		for _, a := range l {
			rcpts = append(rcpts, a.Address)
		}
	}
	return h.Bytes(), fromAddr.Address, rcpts, nil
}

func qp(s string) []byte {
	var b bytes.Buffer
	w := quotedprintable.NewWriter(&b)
	_, _ = w.Write(normalizeCRLF([]byte(s)))
	_ = w.Close()
	return b.Bytes()
}

// writeBody writes the MIME body and returns the top-level Content-Type.
func writeBody(w *bytes.Buffer, r *SendRequest) (string, error) {
	single := func(text, html string) (ctype string, content []byte) {
		if html != "" {
			return `text/html; charset="utf-8"`, qp(html)
		}
		return `text/plain; charset="utf-8"`, qp(text)
	}
	writeAlt := func(dst *bytes.Buffer) (string, error) {
		mw := multipart.NewWriter(dst)
		for _, p := range []struct{ ct, s string }{{`text/plain; charset="utf-8"`, r.Text}, {`text/html; charset="utf-8"`, r.HTML}} {
			pw, err := mw.CreatePart(textproto.MIMEHeader{"Content-Type": {p.ct}, "Content-Transfer-Encoding": {"quoted-printable"}})
			if err != nil {
				return "", err
			}
			_, _ = pw.Write(qp(p.s))
		}
		return "multipart/alternative; boundary=" + mw.Boundary(), mw.Close()
	}

	if len(r.Attachments) == 0 {
		if r.Text != "" && r.HTML != "" {
			return writeAlt(w)
		}
		ct, c := single(r.Text, r.HTML)
		w.Write(c)
		return ct, nil
	}

	mw := multipart.NewWriter(w)
	if r.Text != "" && r.HTML != "" {
		var alt bytes.Buffer
		ct, err := writeAlt(&alt)
		if err != nil {
			return "", err
		}
		pw, _ := mw.CreatePart(textproto.MIMEHeader{"Content-Type": {ct}})
		_, _ = pw.Write(alt.Bytes())
	} else {
		ct, c := single(r.Text, r.HTML)
		pw, _ := mw.CreatePart(textproto.MIMEHeader{"Content-Type": {ct}, "Content-Transfer-Encoding": {"quoted-printable"}})
		_, _ = pw.Write(c)
	}
	for _, a := range r.Attachments {
		if a.Filename == "" || !noCRLF(a.Filename) {
			return "", errors.New("attachment filename is required and must not contain line breaks")
		}
		data, err := base64.StdEncoding.DecodeString(a.Content)
		if err != nil {
			return "", fmt.Errorf("attachment %q: content must be base64", a.Filename)
		}
		ct := a.ContentType
		if ct == "" {
			ct = mime.TypeByExtension(fileExt(a.Filename))
		}
		if ct == "" || !noCRLF(ct) {
			ct = "application/octet-stream"
		}
		pw, err := mw.CreatePart(textproto.MIMEHeader{
			"Content-Type":              {mime.FormatMediaType(ct, map[string]string{"name": a.Filename})},
			"Content-Disposition":       {mime.FormatMediaType("attachment", map[string]string{"filename": a.Filename})},
			"Content-Transfer-Encoding": {"base64"},
		})
		if err != nil {
			return "", err
		}
		enc := base64.StdEncoding.EncodeToString(data)
		for len(enc) > 76 {
			_, _ = pw.Write([]byte(enc[:76] + "\r\n"))
			enc = enc[76:]
		}
		_, _ = pw.Write([]byte(enc + "\r\n"))
	}
	return "multipart/mixed; boundary=" + mw.Boundary(), mw.Close()
}

func fileExt(name string) string {
	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		return name[i:]
	}
	return ""
}

// ---------------------------------------------------------------- parsing helpers

// DomainOf returns the lower-cased domain part of an email address.
func DomainOf(addr string) string {
	addr = strings.Trim(strings.TrimSpace(addr), "<>")
	if i := strings.LastIndexByte(addr, '@'); i >= 0 {
		return strings.ToLower(addr[i+1:])
	}
	return ""
}

// headerFromAndSubject parses the From address and decoded Subject.
func headerFromAndSubject(raw []byte) (from string, subject string, err error) {
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return "", "", fmt.Errorf("message headers could not be parsed: %w", err)
	}
	fl, err := msg.Header.AddressList("From")
	if err != nil || len(fl) != 1 {
		return "", "", errors.New("message must have exactly one valid From address")
	}
	dec := mime.WordDecoder{}
	subject, derr := dec.DecodeHeader(msg.Header.Get("Subject"))
	if derr != nil {
		subject = msg.Header.Get("Subject")
	}
	return fl[0].Address, subject, nil
}
