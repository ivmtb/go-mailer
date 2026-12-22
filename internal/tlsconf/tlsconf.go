// Package tlsconf provides the TLS certificate for the SMTP listeners:
//
//   - traefik:     reuse the Let's Encrypt certificate Traefik already obtained for
//     MAIL_HOSTNAME (Dokploy / Coolify), read from its acme.json
//   - file:        a mounted PEM certificate + key
//   - self-signed: generated fallback
//
// Certificates are re-read when the source file changes, so renewals by
// Traefik or certbot are picked up without a restart.
package tlsconf

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"go-mailer/internal/config"
)

type Provider struct {
	Mode   string
	config *tls.Config
}

func New(cfg *config.Config) (*Provider, error) {
	p := &Provider{}
	switch {
	case cfg.TLSCertFile != "":
		src := &reloader{path: cfg.TLSCertFile, load: func() (*tls.Certificate, error) {
			c, err := tls.LoadX509KeyPair(cfg.TLSCertFile, cfg.TLSKeyFile)
			return &c, err
		}}
		if _, err := src.get(nil); err != nil {
			return nil, fmt.Errorf("load TLS certificate: %w", err)
		}
		p.Mode = "file"
		p.config = &tls.Config{GetCertificate: src.get}
	case cfg.TraefikACMEFile != "":
		host := cfg.MailHostname
		src := &reloader{path: cfg.TraefikACMEFile, load: func() (*tls.Certificate, error) {
			return loadFromTraefik(cfg.TraefikACMEFile, host)
		}}
		if _, err := src.get(nil); err != nil {
			// Traefik may not have issued the certificate yet (first deploy).
			slog.Warn("no certificate for "+host+" in Traefik acme.json yet; serving self-signed until it appears", "err", err)
		}
		fallback, err := selfSigned(cfg.DataDir, host)
		if err != nil {
			return nil, err
		}
		p.Mode = "traefik"
		p.config = &tls.Config{GetCertificate: func(h *tls.ClientHelloInfo) (*tls.Certificate, error) {
			if c, err := src.get(h); err == nil {
				return c, nil
			}
			return &fallback, nil
		}}
	default:
		cert, err := selfSigned(cfg.DataDir, cfg.MailHostname)
		if err != nil {
			return nil, err
		}
		p.Mode = "self-signed"
		p.config = &tls.Config{Certificates: []tls.Certificate{cert}}
		slog.Warn("using a self-signed certificate for SMTP; set TRAEFIK_ACME_FILE or TLS_CERT_FILE/TLS_KEY_FILE for production")
	}
	p.config.MinVersion = tls.VersionTLS12
	return p, nil
}

func (p *Provider) TLSConfig() *tls.Config { return p.config }

// ---------------------------------------------------------------- reloading source

type reloader struct {
	path    string
	load    func() (*tls.Certificate, error)
	mu      sync.Mutex
	cert    *tls.Certificate
	modTime time.Time
	checked time.Time
}

func (r *reloader) get(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cert != nil && time.Since(r.checked) < time.Minute {
		return r.cert, nil
	}
	r.checked = time.Now()
	st, err := os.Stat(r.path)
	if err != nil {
		if r.cert != nil {
			return r.cert, nil
		}
		return nil, err
	}
	if r.cert != nil && st.ModTime().Equal(r.modTime) {
		return r.cert, nil
	}
	c, err := r.load()
	if err != nil {
		if r.cert != nil {
			return r.cert, nil
		}
		return nil, err
	}
	if r.cert != nil {
		slog.Info("TLS certificate reloaded", "source", r.path)
	}
	r.cert, r.modTime = c, st.ModTime()
	return r.cert, nil
}

// ---------------------------------------------------------------- Traefik acme.json

type traefikCert struct {
	Domain struct {
		Main string   `json:"main"`
		SANs []string `json:"sans"`
	} `json:"domain"`
	Certificate string `json:"certificate"`
	Key         string `json:"key"`
}

type traefikResolver struct {
	Certificates []traefikCert `json:"Certificates"`
}

func hostMatches(pattern, host string) bool {
	pattern = strings.ToLower(pattern)
	if pattern == host {
		return true
	}
	if strings.HasPrefix(pattern, "*.") {
		i := strings.IndexByte(host, '.')
		return i > 0 && host[i:] == pattern[1:]
	}
	return false
}

// loadFromTraefik finds the newest valid certificate covering host in any
// resolver of a Traefik acme.json file.
func loadFromTraefik(path, host string) (*tls.Certificate, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var resolvers map[string]*traefikResolver
	if err := json.Unmarshal(data, &resolvers); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	var best *tls.Certificate
	var bestExpiry time.Time
	for _, res := range resolvers {
		if res == nil {
			continue
		}
		for _, tc := range res.Certificates {
			names := append([]string{tc.Domain.Main}, tc.Domain.SANs...)
			match := false
			for _, n := range names {
				if hostMatches(n, host) {
					match = true
				}
			}
			if !match {
				continue
			}
			certPEM, err1 := base64.StdEncoding.DecodeString(tc.Certificate)
			keyPEM, err2 := base64.StdEncoding.DecodeString(tc.Key)
			if err1 != nil || err2 != nil {
				continue
			}
			c, err := tls.X509KeyPair(certPEM, keyPEM)
			if err != nil {
				continue
			}
			leaf, err := x509.ParseCertificate(c.Certificate[0])
			if err != nil || time.Now().After(leaf.NotAfter) {
				continue
			}
			if best == nil || leaf.NotAfter.After(bestExpiry) {
				best, bestExpiry = &c, leaf.NotAfter
			}
		}
	}
	if best == nil {
		return nil, errors.New("no valid certificate for " + host + " in " + path)
	}
	return best, nil
}

// ---------------------------------------------------------------- self-signed

func selfSigned(dataDir, host string) (tls.Certificate, error) {
	certPath := filepath.Join(dataDir, "selfsigned.crt")
	keyPath := filepath.Join(dataDir, "selfsigned.key")
	if c, err := tls.LoadX509KeyPair(certPath, keyPath); err == nil {
		if leaf, err := x509.ParseCertificate(c.Certificate[0]); err == nil && time.Now().Before(leaf.NotAfter.Add(-30*24*time.Hour)) && leaf.Subject.CommonName == host {
			return c, nil
		}
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	serial, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: host},
		DNSNames:     []string{host},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().AddDate(2, 0, 0),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, err
	}
	kder, _ := x509.MarshalECPrivateKey(key)
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kder})
	_ = os.WriteFile(certPath, certPEM, 0o644)
	_ = os.WriteFile(keyPath, keyPEM, 0o600)
	return tls.X509KeyPair(certPEM, keyPEM)
}
