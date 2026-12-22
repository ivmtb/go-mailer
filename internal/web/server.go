// Package web serves the HTTP API and the admin interface.
package web

import (
	"embed"
	"html/template"
	"io/fs"
	"net"
	"net/http"
	"strings"

	"go-mailer/internal/config"
	"go-mailer/internal/mailer"
	"go-mailer/internal/security"
	"go-mailer/internal/store"
)

//go:embed templates/*.html static/*
var assets embed.FS

type Server struct {
	cfg      *config.Config
	st       *store.Store
	svc      *mailer.Service
	guard    *security.Guard
	lim      *security.Limiter
	sessions *sessionStore
	tmpl     map[string]*template.Template
	tlsMode  string
}

func New(cfg *config.Config, st *store.Store, svc *mailer.Service, guard *security.Guard, lim *security.Limiter, tlsMode string) (*Server, error) {
	s := &Server{cfg: cfg, st: st, svc: svc, guard: guard, lim: lim, sessions: newSessionStore(), tlsMode: tlsMode}
	if err := s.loadTemplates(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("ok")) })
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/admin", http.StatusFound) })

	// API
	mux.HandleFunc("POST /api/v1/send", s.apiSend)
	mux.HandleFunc("OPTIONS /api/v1/send", s.apiPreflight)

	// Admin
	static, _ := fs.Sub(assets, "static")
	mux.Handle("GET /admin/static/", http.StripPrefix("/admin/static/", http.FileServerFS(static)))
	mux.HandleFunc("GET /admin/login", s.loginPage)
	mux.HandleFunc("POST /admin/login", s.loginSubmit)
	mux.HandleFunc("POST /admin/logout", s.auth(s.logout))

	mux.HandleFunc("GET /admin", s.auth(s.dashboard))
	mux.HandleFunc("POST /admin/test-send", s.auth(s.testSend))
	mux.HandleFunc("POST /admin/probe-port25", s.auth(s.probePort25))

	mux.HandleFunc("GET /admin/guide", s.auth(s.guidePage))
	mux.HandleFunc("GET /admin/domains", s.auth(s.domainsPage))
	mux.HandleFunc("POST /admin/domains", s.auth(s.domainCreate))
	mux.HandleFunc("GET /admin/domains/{id}", s.auth(s.domainPage))
	mux.HandleFunc("POST /admin/domains/{id}/toggle", s.auth(s.domainToggle))
	mux.HandleFunc("POST /admin/domains/{id}/rotate", s.auth(s.domainRotate))
	mux.HandleFunc("POST /admin/domains/{id}/delete", s.auth(s.domainDelete))

	mux.HandleFunc("GET /admin/keys", s.auth(s.keysPage))
	mux.HandleFunc("POST /admin/keys", s.auth(s.keyCreate))
	mux.HandleFunc("GET /admin/keys/new", s.auth(s.keyNewPage))
	mux.HandleFunc("GET /admin/keys/{id}", s.auth(s.keyPage))
	mux.HandleFunc("GET /admin/keys/{id}/edit", s.auth(s.keyEditPage))
	mux.HandleFunc("POST /admin/keys/{id}/edit", s.auth(s.keyUpdate))
	mux.HandleFunc("POST /admin/keys/{id}/toggle", s.auth(s.keyToggle))
	mux.HandleFunc("POST /admin/keys/{id}/delete", s.auth(s.keyDelete))

	mux.HandleFunc("GET /admin/security", s.auth(s.securityPage))
	mux.HandleFunc("POST /admin/security/blocks", s.auth(s.blockCreate))
	mux.HandleFunc("POST /admin/security/blocks/{id}/delete", s.auth(s.blockDelete))
	mux.HandleFunc("POST /admin/security/suppressions", s.auth(s.suppressionCreate))
	mux.HandleFunc("POST /admin/security/suppressions/delete", s.auth(s.suppressionDelete))

	mux.HandleFunc("GET /admin/logs", s.auth(s.logsPage))
	mux.HandleFunc("GET /admin/messages/{id}", s.auth(s.messagePage))
	mux.HandleFunc("POST /admin/deliveries/{id}/retry", s.auth(s.deliveryRetry))
	mux.HandleFunc("GET /admin/events", s.auth(s.eventsPage))

	return securityHeaders(mux)
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		if strings.HasPrefix(r.URL.Path, "/admin") {
			h.Set("X-Frame-Options", "DENY")
			h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self'; script-src 'self'; frame-ancestors 'none'; form-action 'self'")
			h.Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}

// clientIP returns the real client address, honouring the reverse proxy
// (Traefik) when TRUST_PROXY is enabled.
func (s *Server) clientIP(r *http.Request) string {
	direct := security.HostIP(r.RemoteAddr)
	if !s.cfg.TrustProxy {
		return direct
	}
	if s.cfg.RealIPHeader != "" {
		if v := strings.TrimSpace(r.Header.Get(s.cfg.RealIPHeader)); net.ParseIP(v) != nil {
			return v
		}
	}
	// The right-most X-Forwarded-For entry is the one added by our proxy and
	// cannot be spoofed by the client.
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		parts := strings.Split(xff, ",")
		if v := strings.TrimSpace(parts[len(parts)-1]); net.ParseIP(v) != nil {
			return v
		}
	}
	return direct
}
