package web

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"go-mailer/internal/store"
)

// ---------------------------------------------------------------- sessions

const sessionCookie = "gm_admin"
const sessionTTL = 12 * time.Hour

type adminSession struct {
	csrf    string
	expires time.Time
	flash   *flash
}

type flash struct {
	Kind string // ok | err
	Text string
}

type sessionStore struct {
	mu sync.Mutex
	m  map[string]*adminSession
}

func newSessionStore() *sessionStore {
	ss := &sessionStore{m: map[string]*adminSession{}}
	go func() {
		for range time.Tick(10 * time.Minute) {
			ss.mu.Lock()
			for k, v := range ss.m {
				if time.Now().After(v.expires) {
					delete(ss.m, k)
				}
			}
			ss.mu.Unlock()
		}
	}()
	return ss
}

func randToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (ss *sessionStore) create() (string, *adminSession) {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	id := randToken()
	s := &adminSession{csrf: randToken(), expires: time.Now().Add(sessionTTL)}
	ss.m[id] = s
	return id, s
}

func (ss *sessionStore) get(id string) *adminSession {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	s, ok := ss.m[id]
	if !ok || time.Now().After(s.expires) {
		delete(ss.m, id)
		return nil
	}
	s.expires = time.Now().Add(sessionTTL)
	return s
}

func (ss *sessionStore) delete(id string) {
	ss.mu.Lock()
	delete(ss.m, id)
	ss.mu.Unlock()
}

func (ss *sessionStore) setFlash(s *adminSession, kind, text string) {
	ss.mu.Lock()
	s.flash = &flash{Kind: kind, Text: text}
	ss.mu.Unlock()
}

func (ss *sessionStore) popFlash(s *adminSession) *flash {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	f := s.flash
	s.flash = nil
	return f
}

type ctxKey struct{}

func sessionFrom(r *http.Request) *adminSession {
	s, _ := r.Context().Value(ctxKey{}).(*adminSession)
	return s
}

// auth protects admin handlers and verifies the CSRF token on POST.
func (s *Server) auth(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.guard.IsBlocked(s.clientIP(r)) {
			http.Error(w, "access denied", http.StatusForbidden)
			return
		}
		c, err := r.Cookie(sessionCookie)
		var sess *adminSession
		if err == nil {
			sess = s.sessions.get(c.Value)
		}
		if sess == nil {
			if r.Method == http.MethodGet {
				http.Redirect(w, r, "/admin/login", http.StatusFound)
			} else {
				http.Error(w, "session expired, please log in again", http.StatusUnauthorized)
			}
			return
		}
		if r.Method == http.MethodPost {
			if subtle.ConstantTimeCompare([]byte(r.PostFormValue("csrf")), []byte(sess.csrf)) != 1 {
				http.Error(w, "invalid CSRF token, reload the page and try again", http.StatusForbidden)
				return
			}
		}
		h(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, sess)))
	}
}

func (s *Server) redirect(w http.ResponseWriter, r *http.Request, to, kind, text string) {
	if sess := sessionFrom(r); sess != nil && text != "" {
		s.sessions.setFlash(sess, kind, text)
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

// ---------------------------------------------------------------- templates

var pages = []string{"login", "guide", "dashboard", "domains", "domain", "keys", "key_new", "key", "key_edit", "key_created", "security", "logs", "message", "events"}

func (s *Server) loadTemplates() error {
	funcs := template.FuncMap{
		"fmtTime": func(t time.Time) string {
			if t.IsZero() {
				return "—"
			}
			return t.Format("2006-01-02 15:04:05")
		},
		"ago": func(t time.Time) string {
			if t.IsZero() {
				return "never"
			}
			d := time.Since(t)
			switch {
			case d < 0:
				return "in " + (-d).Round(time.Second).String()
			case d < time.Minute:
				return "just now"
			case d < time.Hour:
				return fmt.Sprintf("%dm ago", int(d.Minutes()))
			case d < 48*time.Hour:
				return fmt.Sprintf("%dh ago", int(d.Hours()))
			}
			return fmt.Sprintf("%dd ago", int(d.Hours()/24))
		},
		"join":     strings.Join,
		"contains": slices.Contains[[]string, string],
		"add":      func(a, b int) int { return a + b },
		"sub":      func(a, b int) int { return a - b },
		"lines":    func(l []string) string { return strings.Join(l, "\n") },
		"list":     func(v ...string) []string { return v },
		"num":      formatNum,
		"add0":     func(a, b float64) float64 { return a + b },
		"sub0":     func(a, b float64) float64 { return a - b },
		"initial": func(s string) string {
			for _, r := range s {
				return strings.ToUpper(string(r))
			}
			return "?"
		},
		"dict": func(kv ...any) map[string]any {
			m := map[string]any{}
			for i := 0; i+1 < len(kv); i += 2 {
				m[kv[i].(string)] = kv[i+1]
			}
			return m
		},
	}
	s.tmpl = map[string]*template.Template{}
	for _, p := range pages {
		t, err := template.New("layout.html").Funcs(funcs).ParseFS(assets, "templates/layout.html", "templates/partials.html", "templates/"+p+".html")
		if err != nil {
			return fmt.Errorf("template %s: %w", p, err)
		}
		s.tmpl[p] = t
	}
	return nil
}

func (s *Server) render(w http.ResponseWriter, r *http.Request, page string, data map[string]any) {
	if data == nil {
		data = map[string]any{}
	}
	data["Page"] = page
	data["Hostname"] = s.cfg.MailHostname
	if sess := sessionFrom(r); sess != nil {
		data["CSRF"] = sess.csrf
		data["Flash"] = s.sessions.popFlash(sess)
		data["LoggedIn"] = true
	}
	var buf bytes.Buffer
	if err := s.tmpl[page].ExecuteTemplate(&buf, "layout", data); err != nil {
		s.serverError(w, fmt.Errorf("render %s: %w", page, err))
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = buf.WriteTo(w)
}

func (s *Server) serverError(w http.ResponseWriter, err error) {
	slog.Error("admin", "err", err)
	http.Error(w, "internal error: "+err.Error(), http.StatusInternalServerError)
}

func pathID(r *http.Request) int64 {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return id
}

// ---------------------------------------------------------------- login

func (s *Server) loginPage(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil && s.sessions.get(c.Value) != nil {
		http.Redirect(w, r, "/admin", http.StatusFound)
		return
	}
	s.render(w, r, "login", nil)
}

func (s *Server) loginSubmit(w http.ResponseWriter, r *http.Request) {
	ip := s.clientIP(r)
	if s.guard.IsBlocked(ip) {
		http.Error(w, "access denied", http.StatusForbidden)
		return
	}
	if !s.lim.Allow("login:"+ip, 10, 15*time.Minute) {
		s.render(w, r, "login", map[string]any{"Error": "Too many login attempts. Try again in 15 minutes."})
		return
	}
	user := r.PostFormValue("username")
	pass := r.PostFormValue("password")
	okUser := subtle.ConstantTimeCompare([]byte(user), []byte(s.cfg.AdminUsername)) == 1
	okPass := subtle.ConstantTimeCompare([]byte(pass), []byte(s.cfg.AdminPassword)) == 1
	if !okUser || !okPass {
		s.guard.AuthFailed(r.Context(), ip, "admin")
		s.st.AddEvent(r.Context(), store.Event{Level: "warn", Kind: "admin", IP: ip, Text: "failed admin login for user " + strconv.Quote(user)})
		time.Sleep(500 * time.Millisecond)
		s.render(w, r, "login", map[string]any{"Error": "Invalid username or password."})
		return
	}
	id, _ := s.sessions.create()
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: id, Path: "/admin", HttpOnly: true,
		Secure: s.cfg.SecureCookies(), SameSite: http.SameSiteLaxMode, MaxAge: int(sessionTTL.Seconds()),
	})
	s.st.AddEvent(r.Context(), store.Event{Kind: "admin", IP: ip, Text: "admin logged in"})
	http.Redirect(w, r, "/admin", http.StatusSeeOther)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		s.sessions.delete(c.Value)
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/admin", MaxAge: -1, HttpOnly: true, Secure: s.cfg.SecureCookies()})
	http.Redirect(w, r, "/admin/login", http.StatusSeeOther)
}
