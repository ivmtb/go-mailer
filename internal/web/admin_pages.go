package web

import (
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"go-mailer/internal/mailer"
	"go-mailer/internal/security"
	"go-mailer/internal/store"
)

// ---------------------------------------------------------------- domains

var domainRe = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)

func (s *Server) domainsPage(w http.ResponseWriter, r *http.Request) {
	domains, err := s.st.ListDomains(r.Context())
	if err != nil {
		s.serverError(w, err)
		return
	}
	s.render(w, r, "domains", map[string]any{"Domains": domains})
}

func (s *Server) domainCreate(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(r.PostFormValue("name"))), ".")
	name = strings.TrimPrefix(strings.TrimPrefix(name, "https://"), "http://")
	if !domainRe.MatchString(name) {
		s.redirect(w, r, "/admin/domains", "err", "That doesn't look like a domain name. Use something like example.com.")
		return
	}
	pemKey, err := mailer.GenerateDKIMKey()
	if err != nil {
		s.serverError(w, err)
		return
	}
	d, err := s.st.CreateDomain(r.Context(), name, mailer.NewDKIMSelector(), pemKey)
	if err != nil {
		s.redirect(w, r, "/admin/domains", "err", name+" is already added.")
		return
	}
	s.st.AddEvent(r.Context(), store.Event{Kind: "admin", IP: s.clientIP(r), Text: "domain added: " + name})
	s.redirect(w, r, fmt.Sprintf("/admin/domains/%d", d.ID), "ok", name+" added. Publish the three DNS records below.")
}

type dnsStep struct {
	DNSRecord
	Check DNSCheck
}

func (s *Server) domainPage(w http.ResponseWriter, r *http.Request) {
	d, err := s.st.GetDomain(r.Context(), pathID(r))
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	} else if err != nil {
		s.serverError(w, err)
		return
	}
	recs, err := s.domainRecords(d)
	if err != nil {
		s.serverError(w, err)
		return
	}
	checks := checkDomain(r.Context(), d, recs, s.cfg)
	steps := make([]dnsStep, len(recs))
	ok := 0
	for i := range recs {
		steps[i] = dnsStep{DNSRecord: recs[i], Check: checks[i]}
		if checks[i].Status == "ok" {
			ok++
		}
	}
	s.render(w, r, "domain", map[string]any{"Domain": d, "Steps": steps, "OKCount": ok})
}

func (s *Server) domainToggle(w http.ResponseWriter, r *http.Request) {
	d, err := s.st.GetDomain(r.Context(), pathID(r))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	_ = s.st.SetDomainActive(r.Context(), d.ID, !d.Active)
	state := map[bool]string{true: "enabled", false: "paused"}[!d.Active]
	s.st.AddEvent(r.Context(), store.Event{Kind: "admin", IP: s.clientIP(r), Text: "domain " + d.Name + " " + state})
	s.redirect(w, r, fmt.Sprintf("/admin/domains/%d", d.ID), "ok", "Sending from "+d.Name+" "+state+".")
}

func (s *Server) domainRotate(w http.ResponseWriter, r *http.Request) {
	d, err := s.st.GetDomain(r.Context(), pathID(r))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	pemKey, err := mailer.GenerateDKIMKey()
	if err != nil {
		s.serverError(w, err)
		return
	}
	sel := mailer.NewDKIMSelector()
	if sel == d.DKIMSelector {
		sel += "b"
	}
	_ = s.st.UpdateDomainDKIM(r.Context(), d.ID, sel, pemKey)
	s.st.AddEvent(r.Context(), store.Event{Kind: "admin", IP: s.clientIP(r), Text: "DKIM key rotated for " + d.Name + " (selector " + sel + ")"})
	s.redirect(w, r, fmt.Sprintf("/admin/domains/%d", d.ID), "ok", "New DKIM key generated. Publish the new DKIM record now; you can remove the old one in a few days.")
}

func (s *Server) domainDelete(w http.ResponseWriter, r *http.Request) {
	d, err := s.st.GetDomain(r.Context(), pathID(r))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	_ = s.st.DeleteDomain(r.Context(), d.ID)
	s.st.AddEvent(r.Context(), store.Event{Kind: "admin", IP: s.clientIP(r), Text: "domain deleted: " + d.Name})
	s.redirect(w, r, "/admin/domains", "ok", d.Name+" deleted.")
}

// ---------------------------------------------------------------- security

func (s *Server) securityPage(w http.ResponseWriter, r *http.Request) {
	blocks, err := s.st.ListIPBlocks(r.Context())
	if err != nil {
		s.serverError(w, err)
		return
	}
	sup, _ := s.st.ListSuppressions(r.Context())
	s.render(w, r, "security", map[string]any{"Blocks": blocks, "Suppressions": sup, "Cfg": s.cfg, "MyIP": s.clientIP(r)})
}

func (s *Server) blockCreate(w http.ResponseWriter, r *http.Request) {
	p, err := security.ParsePrefix(r.PostFormValue("cidr"))
	if err != nil {
		s.redirect(w, r, "/admin/security", "err", "Enter an IP address (203.0.113.7) or range (203.0.113.0/24).")
		return
	}
	if p.Contains(mustAddr(s.clientIP(r))) {
		s.redirect(w, r, "/admin/security", "err", "That would block your own IP address, so it wasn't added.")
		return
	}
	var exp time.Time
	if h, _ := strconv.Atoi(r.PostFormValue("hours")); h > 0 {
		exp = time.Now().Add(time.Duration(h) * time.Hour)
	}
	if err := s.st.AddIPBlock(r.Context(), p.String(), strings.TrimSpace(r.PostFormValue("note")), exp); err != nil {
		s.serverError(w, err)
		return
	}
	s.guard.Reload(r.Context())
	s.st.AddEvent(r.Context(), store.Event{Kind: "admin", IP: s.clientIP(r), Text: "IP blocked: " + p.String()})
	s.redirect(w, r, "/admin/security", "ok", p.String()+" blocked.")
}

func (s *Server) blockDelete(w http.ResponseWriter, r *http.Request) {
	_ = s.st.DeleteIPBlock(r.Context(), pathID(r))
	s.guard.Reload(r.Context())
	s.redirect(w, r, "/admin/security", "ok", "Unblocked.")
}

func (s *Server) suppressionCreate(w http.ResponseWriter, r *http.Request) {
	email := strings.TrimSpace(r.PostFormValue("email"))
	if !strings.Contains(email, "@") {
		s.redirect(w, r, "/admin/security", "err", "Enter a valid email address.")
		return
	}
	_ = s.st.AddSuppression(r.Context(), email, "added manually")
	s.redirect(w, r, "/admin/security", "ok", email+" will no longer receive mail.")
}

func (s *Server) suppressionDelete(w http.ResponseWriter, r *http.Request) {
	email := r.PostFormValue("email")
	_ = s.st.DeleteSuppression(r.Context(), email)
	s.redirect(w, r, "/admin/security", "ok", email+" can receive mail again.")
}

// ---------------------------------------------------------------- logs

const pageSize = 50

type statusTab struct {
	Value, Label string
}

func (s *Server) logsPage(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page, _ := strconv.Atoi(q.Get("page"))
	if page < 1 {
		page = 1
	}
	f := store.DeliveryFilter{Status: q.Get("status"), Query: q.Get("q"), Limit: pageSize, Offset: (page - 1) * pageSize}
	f.KeyID, _ = strconv.ParseInt(q.Get("key"), 10, 64)
	list, total, err := s.st.ListDeliveries(r.Context(), f)
	if err != nil {
		s.serverError(w, err)
		return
	}
	s.render(w, r, "logs", map[string]any{
		"Deliveries": list, "Total": total, "Filter": f, "PageNum": page, "HasNext": page*pageSize < total,
		"Tabs": []statusTab{{"", "All"}, {store.StatusSent, "Delivered"}, {store.StatusDeferred, "Retrying"},
			{store.StatusFailed, "Failed"}, {store.StatusQueued, "Queued"}, {store.StatusSuppressed, "Suppressed"}},
	})
}

func (s *Server) messagePage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	m, err := s.st.GetMessage(ctx, pathID(r))
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	} else if err != nil {
		s.serverError(w, err)
		return
	}
	deliveries, _ := s.st.DeliveriesForMessage(ctx, m.ID)
	events, _ := s.st.ListEvents(ctx, store.EventFilter{MessageID: m.ID, Limit: 500})
	var headers, source string
	if len(m.Raw) > 0 {
		source = string(m.Raw)
		if i := strings.Index(source, "\r\n\r\n"); i >= 0 {
			headers = source[:i]
		}
	}
	s.render(w, r, "message", map[string]any{"Msg": m, "Deliveries": deliveries, "Events": events, "Headers": headers, "Source": source})
}

func (s *Server) deliveryRetry(w http.ResponseWriter, r *http.Request) {
	d, err := s.st.GetDelivery(r.Context(), pathID(r))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	back := fmt.Sprintf("/admin/messages/%d", d.MessageID)
	if err := s.st.RetryDelivery(r.Context(), d.ID); err != nil {
		s.redirect(w, r, back, "err", err.Error())
		return
	}
	s.st.AddEvent(r.Context(), store.Event{Kind: "admin", MessageID: d.MessageID, DeliveryID: d.ID, IP: s.clientIP(r), Text: "manual retry requested for " + d.Rcpt})
	s.svc.Wake()
	s.redirect(w, r, back, "ok", "Queued for another attempt.")
}

func (s *Server) eventsPage(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page, _ := strconv.Atoi(q.Get("page"))
	if page < 1 {
		page = 1
	}
	f := store.EventFilter{Level: q.Get("level"), Query: q.Get("q"), Limit: 100, Offset: (page - 1) * 100}
	events, err := s.st.ListEvents(r.Context(), f)
	if err != nil {
		s.serverError(w, err)
		return
	}
	s.render(w, r, "events", map[string]any{"Events": events, "Filter": f, "PageNum": page, "HasNext": len(events) == 100,
		"Tabs": []statusTab{{"", "All"}, {"info", "Info"}, {"warn", "Warnings"}, {"error", "Errors"}}})
}
