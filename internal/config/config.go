// Package config loads all runtime configuration from environment variables.
package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

type DeliveryMode string

const (
	DeliveryDirect        DeliveryMode = "direct"
	DeliveryRelay         DeliveryMode = "relay"
	DeliveryDirectOrRelay DeliveryMode = "direct_fallback_relay"
)

type Config struct {
	AdminUsername string
	AdminPassword string

	// MailHostname is the public FQDN of this server. It is used for the
	// SMTP banner, EHLO when delivering, Message-ID and the TLS certificate.
	MailHostname string
	BaseURL      *url.URL

	HTTPAddr   string
	SMTPAddr   string // submission with STARTTLS, usually :587
	SMTPSAddr  string // implicit TLS, usually :465 (empty disables)
	DataDir    string
	TrustProxy bool
	// RealIPHeader optionally names a header (e.g. CF-Connecting-IP) holding
	// the client IP when another proxy (Cloudflare) sits in front of Traefik.
	RealIPHeader string

	SMTPUsername          string
	SMTPAllowInsecureAuth bool

	TLSCertFile     string
	TLSKeyFile      string
	TraefikACMEFile string

	DeliveryMode  DeliveryMode
	RelayHost     string
	RelayPort     int
	RelayUsername string
	RelayPassword string
	RelayTLS      string // starttls | tls | none

	RateKeyPerMinute  int
	RateKeyPerHour    int
	RateIPPerMinute   int
	RateRcptPerHour   int
	AuthFailBanCount  int
	AuthFailBanPeriod time.Duration

	MaxMessageBytes int64
	MaxRecipients   int
	MaxAttempts     int
	Workers         int
	RetentionDays   int
	KeepBodies      bool
}

func Load() (*Config, error) {
	c := &Config{
		AdminUsername: env("ADMIN_USERNAME", "admin"),
		AdminPassword: os.Getenv("ADMIN_PASSWORD"),
		MailHostname:  strings.ToLower(strings.TrimSpace(os.Getenv("MAIL_HOSTNAME"))),

		HTTPAddr:   env("HTTP_ADDR", ":8080"),
		SMTPAddr:   env("SMTP_ADDR", ":587"),
		SMTPSAddr:  env("SMTPS_ADDR", ":465"),
		DataDir:    env("DATA_DIR", "/data"),
		TrustProxy: envBool("TRUST_PROXY", true),

		RealIPHeader:          os.Getenv("REAL_IP_HEADER"),
		SMTPUsername:          env("SMTP_USERNAME", "gomail"),
		SMTPAllowInsecureAuth: envBool("SMTP_ALLOW_INSECURE_AUTH", false),

		TLSCertFile:     os.Getenv("TLS_CERT_FILE"),
		TLSKeyFile:      os.Getenv("TLS_KEY_FILE"),
		TraefikACMEFile: os.Getenv("TRAEFIK_ACME_FILE"),

		DeliveryMode:  DeliveryMode(env("DELIVERY_MODE", string(DeliveryDirect))),
		RelayHost:     os.Getenv("RELAY_HOST"),
		RelayPort:     envInt("RELAY_PORT", 587),
		RelayUsername: os.Getenv("RELAY_USERNAME"),
		RelayPassword: os.Getenv("RELAY_PASSWORD"),
		RelayTLS:      strings.ToLower(env("RELAY_TLS", "starttls")),

		RateKeyPerMinute:  envInt("RATE_LIMIT_KEY_PER_MINUTE", 30),
		RateKeyPerHour:    envInt("RATE_LIMIT_KEY_PER_HOUR", 500),
		RateIPPerMinute:   envInt("RATE_LIMIT_IP_PER_MINUTE", 30),
		RateRcptPerHour:   envInt("RATE_LIMIT_RECIPIENT_PER_HOUR", 20),
		AuthFailBanCount:  envInt("AUTH_FAIL_BAN_COUNT", 10),
		AuthFailBanPeriod: time.Duration(envInt("AUTH_FAIL_BAN_MINUTES", 60)) * time.Minute,

		MaxMessageBytes: int64(envInt("MAX_MESSAGE_MB", 10)) * 1024 * 1024,
		MaxRecipients:   envInt("MAX_RECIPIENTS", 50),
		MaxAttempts:     envInt("MAX_ATTEMPTS", 8),
		Workers:         envInt("WORKERS", 4),
		RetentionDays:   envInt("RETENTION_DAYS", 30),
		KeepBodies:      envBool("KEEP_BODIES", false),
	}

	var errs []string
	if len(c.AdminPassword) < 12 {
		errs = append(errs, "ADMIN_PASSWORD must be set and at least 12 characters long")
	}
	if c.MailHostname == "" || !strings.Contains(c.MailHostname, ".") {
		errs = append(errs, "MAIL_HOSTNAME must be set to a fully qualified domain name (e.g. mail.example.com)")
	}
	base := env("BASE_URL", "https://"+c.MailHostname)
	u, err := url.Parse(strings.TrimRight(base, "/"))
	if err != nil || u.Host == "" {
		errs = append(errs, "BASE_URL must be an absolute URL such as https://mail.example.com")
	}
	c.BaseURL = u

	switch c.DeliveryMode {
	case DeliveryDirect:
	case DeliveryRelay, DeliveryDirectOrRelay:
		if c.RelayHost == "" {
			errs = append(errs, fmt.Sprintf("RELAY_HOST is required when DELIVERY_MODE=%s", c.DeliveryMode))
		}
	default:
		errs = append(errs, "DELIVERY_MODE must be one of: direct, relay, direct_fallback_relay")
	}
	switch c.RelayTLS {
	case "starttls", "tls", "none":
	default:
		errs = append(errs, "RELAY_TLS must be one of: starttls, tls, none")
	}
	if (c.TLSCertFile == "") != (c.TLSKeyFile == "") {
		errs = append(errs, "TLS_CERT_FILE and TLS_KEY_FILE must be set together")
	}
	if c.Workers < 1 {
		c.Workers = 1
	}
	if c.MaxAttempts < 1 {
		c.MaxAttempts = 1
	}
	if len(errs) > 0 {
		return nil, errors.New("invalid configuration:\n  - " + strings.Join(errs, "\n  - "))
	}
	return c, nil
}

// SecureCookies reports whether the admin UI is served over HTTPS.
func (c *Config) SecureCookies() bool { return c.BaseURL.Scheme == "https" }

func env(key, def string) string {
	if v, ok := os.LookupEnv(key); ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return def
}

func envInt(key string, def int) int {
	v := env(key, "")
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	return n
}

func envBool(key string, def bool) bool {
	v := strings.ToLower(env(key, ""))
	switch v {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	}
	return def
}
