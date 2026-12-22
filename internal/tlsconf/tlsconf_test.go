package tlsconf

import (
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestLoadFromTraefik(t *testing.T) {
	dir := t.TempDir()
	if _, err := selfSigned(dir, "mail.example.com"); err != nil {
		t.Fatal(err)
	}
	certPEM, _ := os.ReadFile(filepath.Join(dir, "selfsigned.crt"))
	keyPEM, _ := os.ReadFile(filepath.Join(dir, "selfsigned.key"))
	acme := map[string]any{
		"letsencrypt": map[string]any{
			"Account": map[string]any{"Email": "x"},
			"Certificates": []map[string]any{
				{"domain": map[string]any{"main": "other.example.com"}, "certificate": "bad", "key": "bad"},
				{"domain": map[string]any{"main": "mail.example.com"},
					"certificate": base64.StdEncoding.EncodeToString(certPEM),
					"key":         base64.StdEncoding.EncodeToString(keyPEM)},
			},
		},
	}
	b, _ := json.Marshal(acme)
	path := filepath.Join(dir, "acme.json")
	_ = os.WriteFile(path, b, 0o600)

	c, err := loadFromTraefik(path, "mail.example.com")
	if err != nil {
		t.Fatal(err)
	}
	leaf, _ := x509.ParseCertificate(c.Certificate[0])
	if leaf.Subject.CommonName != "mail.example.com" {
		t.Fatalf("wrong cert %s", leaf.Subject.CommonName)
	}
	if _, err := loadFromTraefik(path, "nope.example.com"); err == nil {
		t.Fatal("expected error for unknown host")
	}
	if !hostMatches("*.example.com", "mail.example.com") || hostMatches("*.example.com", "a.b.example.com") {
		t.Fatal("wildcard matching")
	}
}
