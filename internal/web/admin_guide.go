package web

import (
	"net/http"

	"go-mailer/internal/config"
	"go-mailer/internal/store"
)

// guideDomain is one sending domain with the DNS records it needs.
type guideDomain struct {
	Domain  *store.Domain
	Records []DNSRecord
}

// guidePage is a single "how do I use this" page: DNS, HTTP API, SMTP and
// website forms, filled in with this server's real hostname and domains.
func (s *Server) guidePage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	domains, err := s.st.ListDomains(ctx)
	if err != nil {
		s.serverError(w, err)
		return
	}
	var gds []guideDomain
	for _, d := range domains {
		recs, err := s.domainRecords(d)
		if err != nil {
			s.serverError(w, err)
			return
		}
		gds = append(gds, guideDomain{Domain: d, Records: recs})
	}
	ex := "example.com"
	if len(domains) > 0 {
		ex = domains[0].Name
	}
	s.render(w, r, "guide", map[string]any{
		"Domains":    gds,
		"Example":    ex,
		"Cfg":        s.cfg,
		"BaseURL":    s.cfg.BaseURL.String(),
		"Host":       checkHost(ctx, s.cfg.MailHostname),
		"Direct":     s.cfg.DeliveryMode != config.DeliveryRelay,
		"SelfSigned": s.tlsMode == "self-signed",
	})
}
