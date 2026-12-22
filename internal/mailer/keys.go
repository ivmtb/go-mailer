package mailer

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/emersion/go-msgauth/dkim"
)

// ---------------------------------------------------------------- API keys

const keyAlphabet = "abcdefghijkmnopqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"

// GenerateAPIKey returns a new random key ("gm_" + 40 chars, ~234 bits) and
// its display prefix.
func GenerateAPIKey() (key, prefix string, err error) {
	// Rejection sampling keeps the distribution uniform.
	limit := byte(256 - 256%len(keyAlphabet))
	out := make([]byte, 0, 40)
	buf := make([]byte, 64)
	for len(out) < 40 {
		if _, err := rand.Read(buf); err != nil {
			return "", "", err
		}
		for _, c := range buf {
			if c < limit && len(out) < 40 {
				out = append(out, keyAlphabet[int(c)%len(keyAlphabet)])
			}
		}
	}
	key = "gm_" + string(out)
	return key, key[:10], nil
}

// HashAPIKey hashes a key for storage. Keys are long random strings, so a
// fast hash is appropriate (no brute-force risk as with passwords).
func HashAPIKey(key string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(key)))
	return hex.EncodeToString(sum[:])
}

// ---------------------------------------------------------------- DKIM

// GenerateDKIMKey creates a 2048-bit RSA key and returns it PEM encoded.
func GenerateDKIMKey() (string, error) {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return "", err
	}
	der, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		return "", err
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})), nil
}

// NewDKIMSelector returns a dated selector such as "gm202612".
func NewDKIMSelector() string { return "gm" + time.Now().UTC().Format("200601") }

func parseDKIMKey(pemStr string) (crypto.Signer, error) {
	blk, _ := pem.Decode([]byte(pemStr))
	if blk == nil {
		return nil, errors.New("invalid DKIM key PEM")
	}
	if k, err := x509.ParsePKCS8PrivateKey(blk.Bytes); err == nil {
		if s, ok := k.(crypto.Signer); ok {
			return s, nil
		}
	}
	if k, err := x509.ParsePKCS1PrivateKey(blk.Bytes); err == nil {
		return k, nil
	}
	return nil, errors.New("unsupported DKIM key type")
}

// DKIMPublicValue returns the "p=" value of the DNS record.
func DKIMPublicValue(pemStr string) (string, error) {
	s, err := parseDKIMKey(pemStr)
	if err != nil {
		return "", err
	}
	der, err := x509.MarshalPKIXPublicKey(s.Public())
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(der), nil
}

// DKIMRecord returns the full TXT record value for the selector.
func DKIMRecord(pemStr string) (string, error) {
	p, err := DKIMPublicValue(pemStr)
	if err != nil {
		return "", err
	}
	return "v=DKIM1; k=rsa; p=" + p, nil
}

var dkimHeaders = []string{
	"From", "Reply-To", "Subject", "Date", "Message-ID", "To", "Cc",
	"MIME-Version", "Content-Type", "Content-Transfer-Encoding",
	"In-Reply-To", "References", "List-Unsubscribe", "List-Unsubscribe-Post",
}

// SignDKIM signs raw (CRLF line endings) and returns the message with a
// DKIM-Signature header prepended.
func SignDKIM(raw []byte, domain, selector, pemStr string) ([]byte, error) {
	signer, err := parseDKIMKey(pemStr)
	if err != nil {
		return nil, err
	}
	present := headerNames(raw)
	var keys []string
	for _, h := range dkimHeaders {
		if present[strings.ToLower(h)] {
			keys = append(keys, h)
		}
	}
	var out bytes.Buffer
	err = dkim.Sign(&out, bytes.NewReader(raw), &dkim.SignOptions{
		Domain:                 domain,
		Selector:               selector,
		Signer:                 signer,
		Hash:                   crypto.SHA256,
		HeaderCanonicalization: dkim.CanonicalizationRelaxed,
		BodyCanonicalization:   dkim.CanonicalizationRelaxed,
		HeaderKeys:             keys,
	})
	if err != nil {
		return nil, fmt.Errorf("dkim sign: %w", err)
	}
	return out.Bytes(), nil
}
