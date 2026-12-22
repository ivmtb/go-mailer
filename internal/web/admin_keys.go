package web

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"go-mailer/internal/mailer"
	"go-mailer/internal/security"
	"go-mailer/internal/store"
)

// API keys come in two kinds, each with its own simple form:
//
//   - server:  used from a backend or over SMTP (password resets, login links).
//   - browser: called from a website's frontend (contact forms). Must be
//     locked to its websites and to fixed recipients, because it is public.

const (
	kindServer  = "server"
	kindBrowser = "browser"
)

func (s *Server) keysPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	keys, err := s.st.ListAPIKeys(ctx)
	if err != nil {
		s.serverError(w, err)
		return
	}
	usage, _ := s.st.KeyUsage(ctx, time.Now().AddDate(0, 0, -7))
	s.render(w, r, "keys", map[string]any{"Keys": keys, "Usage": usage})
}

func (s *Server) keyNewPage(w http.ResponseWriter, r *http.Request) {
	kind := r.URL.Query().Get("type")
	if kind != kindServer && kind != kindBrowser {
		s.render(w, r, "key_new", map[string]any{"Choose": true})
		return
	}
	domains, _ := s.st.ListDomains(r.Context())
	k := &store.APIKey{Kind: kind, AllowAPI: true, AllowSMTP: kind == kindServer, Active: true}
	s.render(w, r, "key_new", map[string]any{"Key": k, "Domains": domains, "Cfg": s.cfg})
}

// keyFromForm fills a key from the submitted form and validates it.
func keyFromForm(r *http.Request, k *store.APIKey) error {
	_ = r.ParseForm()
	if v := r.PostFormValue("kind"); v == kindServer || v == kindBrowser {
		k.Kind = v
	}
	k.Name = strings.TrimSpace(r.PostFormValue("name"))
	k.Domains = store.SplitList(strings.Join(r.PostForm["domains"], "\n"))
	k.Recipients = store.SplitList(r.PostFormValue("recipients"))
	k.Origins = store.SplitList(r.PostFormValue("origins"))
	k.IPs = store.SplitList(r.PostFormValue("ips"))
	k.RatePerMinute, _ = strconv.Atoi(r.PostFormValue("rate_per_minute"))
	k.RatePerHour, _ = strconv.Atoi(r.PostFormValue("rate_per_hour"))
	if k.Kind == "" { // plain form post without a type: infer it
		k.Kind = kindServer
		if len(k.Origins) > 0 {
			k.Kind = kindBrowser
		}
	}

	if k.Name == "" {
		return errors.New("give the key a name, e.g. \"acme.com contact form\"")
	}
	if k.RatePerMinute < 0 || k.RatePerHour < 0 {
		return errors.New("rate limits cannot be negative")
	}
	for _, ip := range k.IPs {
		if _, err := security.ParsePrefix(ip); err != nil {
			return fmt.Errorf("%q is not a valid IP address or CIDR range", ip)
		}
	}
	for _, rc := range k.Recipients {
		if !strings.Contains(rc, "@") && !strings.Contains(rc, ".") {
			return fmt.Errorf("recipient %q should look like user@example.com or @example.com", rc)
		}
	}
	for i, o := range k.Origins {
		o = strings.TrimRight(o, "/")
		if strings.Contains(o, "://") {
			if u, err := url.Parse(o); err != nil || u.Host == "" || (u.Path != "" && u.Path != "/") {
				return fmt.Errorf("website %q should look like https://example.com, example.com or *.example.com", o)
			}
		}
		k.Origins[i] = o
	}

	switch k.Kind {
	case kindBrowser:
		if len(k.Origins) == 0 {
			return errors.New("add at least one website this form runs on")
		}
		if len(k.Recipients) == 0 {
			return errors.New("add the address(es) form submissions go to. Browser keys are public, so they must have fixed recipients")
		}
		k.AllowAPI, k.AllowSMTP = true, false
	default:
		k.Origins = nil
		k.AllowAPI = r.PostFormValue("allow_api") == "on"
		k.AllowSMTP = r.PostFormValue("allow_smtp") == "on"
		if !k.AllowAPI && !k.AllowSMTP {
			return errors.New("enable at least one of HTTP API or SMTP")
		}
	}
	return nil
}

func (s *Server) keyCreate(w http.ResponseWriter, r *http.Request) {
	k := &store.APIKey{}
	if err := keyFromForm(r, k); err != nil {
		back := "/admin/keys/new"
		if k.Kind != "" {
			back += "?type=" + k.Kind
		}
		s.redirect(w, r, back, "err", err.Error())
		return
	}
	secret, prefix, err := mailer.GenerateAPIKey()
	if err != nil {
		s.serverError(w, err)
		return
	}
	k.Prefix = prefix
	id, err := s.st.CreateAPIKey(r.Context(), k, mailer.HashAPIKey(secret))
	if err != nil {
		s.serverError(w, err)
		return
	}
	k.ID = id
	s.st.AddEvent(r.Context(), store.Event{Kind: "admin", IP: s.clientIP(r), Text: "API key created: " + k.Name})
	domains, _ := s.st.ListDomains(r.Context())
	s.render(w, r, "key_created", map[string]any{"Key": k, "Secret": secret, "Cfg": s.cfg,
		"BaseURL": s.cfg.BaseURL.String(), "Example": s.example(k, domains)})
}

// keyRule is one plain-language line of a key's permissions.
type keyRule struct {
	Icon, Label, Value string
	Open               bool // permissive (highlighted as "anyone / any")
}

func (s *Server) keyRules(k *store.APIKey) []keyRule {
	list := func(l []string, empty string) (string, bool) {
		if len(l) == 0 {
			return empty, true
		}
		return strings.Join(l, ", "), false
	}
	var rules []keyRule
	v, open := list(k.Domains, "Any of your domains")
	rules = append(rules, keyRule{"globe", "Sends from", v, open})
	v, open = list(k.Recipients, "Anyone")
	rules = append(rules, keyRule{"mail", "Sends to", v, open})
	if k.Kind == kindBrowser {
		v, _ = list(k.Origins, "")
		rules = append(rules, keyRule{"browser", "Works on", v, false})
	} else {
		access := []string{}
		if k.AllowAPI {
			access = append(access, "HTTP API")
		}
		if k.AllowSMTP {
			access = append(access, "SMTP")
		}
		rules = append(rules, keyRule{"server", "Used via", strings.Join(access, " + ") + " (browser requests refused)", false})
	}
	v, open = list(k.IPs, "Any IP address")
	rules = append(rules, keyRule{"shield", "Allowed from", v, open})
	pm, ph := k.RatePerMinute, k.RatePerHour
	suffix := ""
	if pm == 0 {
		pm = s.cfg.RateKeyPerMinute
	}
	if ph == 0 {
		ph = s.cfg.RateKeyPerHour
	}
	if k.RatePerMinute == 0 && k.RatePerHour == 0 {
		suffix = " (default)"
	}
	rules = append(rules, keyRule{"clock", "Rate limit", fmt.Sprintf("%d / minute · %d / hour%s", pm, ph, suffix), false})
	return rules
}

// example picks realistic addresses for the usage snippets.
func (s *Server) example(k *store.APIKey, domains []*store.Domain) map[string]string {
	dom := "example.com"
	if len(k.Domains) > 0 {
		dom = k.Domains[0]
	} else if len(domains) > 0 {
		dom = domains[0].Name
	}
	to := "user@example.org"
	if len(k.Recipients) > 0 {
		to = k.Recipients[0]
		if strings.HasPrefix(to, "@") {
			to = "info" + to
		}
	}
	origin := "https://" + dom
	if len(k.Origins) > 0 && strings.Contains(k.Origins[0], "://") {
		origin = k.Origins[0]
	}
	return map[string]string{"Domain": dom, "To": to, "Origin": origin}
}

func (s *Server) loadKey(w http.ResponseWriter, r *http.Request) *store.APIKey {
	k, err := s.st.GetAPIKey(r.Context(), pathID(r))
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return nil
	} else if err != nil {
		s.serverError(w, err)
		return nil
	}
	return k
}

func (s *Server) keyPage(w http.ResponseWriter, r *http.Request) {
	k := s.loadKey(w, r)
	if k == nil {
		return
	}
	ctx := r.Context()
	domains, _ := s.st.ListDomains(ctx)
	recent, total, _ := s.st.ListDeliveries(ctx, store.DeliveryFilter{KeyID: k.ID, Limit: 8})
	usage, _ := s.st.KeyUsage(ctx, time.Now().AddDate(0, 0, -7))
	s.render(w, r, "key", map[string]any{
		"Key": k, "Rules": s.keyRules(k), "Recent": recent, "TotalDeliveries": total, "Week": usage[k.ID],
		"Cfg": s.cfg, "BaseURL": s.cfg.BaseURL.String(), "Example": s.example(k, domains),
	})
}

func (s *Server) keyEditPage(w http.ResponseWriter, r *http.Request) {
	k := s.loadKey(w, r)
	if k == nil {
		return
	}
	domains, _ := s.st.ListDomains(r.Context())
	s.render(w, r, "key_edit", map[string]any{"Key": k, "Domains": domains, "Cfg": s.cfg})
}

func (s *Server) keyUpdate(w http.ResponseWriter, r *http.Request) {
	k := s.loadKey(w, r)
	if k == nil {
		return
	}
	if err := keyFromForm(r, k); err != nil {
		s.redirect(w, r, fmt.Sprintf("/admin/keys/%d/edit", k.ID), "err", err.Error())
		return
	}
	if err := s.st.UpdateAPIKey(r.Context(), k); err != nil {
		s.serverError(w, err)
		return
	}
	s.st.AddEvent(r.Context(), store.Event{Kind: "admin", IP: s.clientIP(r), Text: "API key updated: " + k.Name})
	s.redirect(w, r, fmt.Sprintf("/admin/keys/%d", k.ID), "ok", "Changes saved.")
}

func (s *Server) keyToggle(w http.ResponseWriter, r *http.Request) {
	k := s.loadKey(w, r)
	if k == nil {
		return
	}
	k.Active = !k.Active
	if err := s.st.UpdateAPIKey(r.Context(), k); err != nil {
		s.serverError(w, err)
		return
	}
	verb := map[bool]string{true: "reactivated", false: "paused"}[k.Active]
	s.st.AddEvent(r.Context(), store.Event{Kind: "admin", IP: s.clientIP(r), Text: "API key " + verb + ": " + k.Name})
	s.redirect(w, r, fmt.Sprintf("/admin/keys/%d", k.ID), "ok", "Key "+verb+".")
}

func (s *Server) keyDelete(w http.ResponseWriter, r *http.Request) {
	k := s.loadKey(w, r)
	if k == nil {
		return
	}
	_ = s.st.DeleteAPIKey(r.Context(), k.ID)
	s.st.AddEvent(r.Context(), store.Event{Kind: "admin", IP: s.clientIP(r), Text: "API key deleted: " + k.Name})
	s.redirect(w, r, "/admin/keys", "ok", "Key \""+k.Name+"\" deleted.")
}
