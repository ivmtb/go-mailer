package web

import (
	"context"
	"net"
	"net/netip"
	"strings"
	"time"

	"go-mailer/internal/config"
	"go-mailer/internal/mailer"
	"go-mailer/internal/store"
)

type DNSRecord struct {
	Purpose string
	Type    string
	Name    string
	Value   string
	Note    string
}

type DNSCheck struct {
	Name   string
	Status string // ok | warn | fail
	Detail string
}

type HostCheck struct {
	IPs   []string
	PTRs  []string
	PTROK bool
	Err   string
}

func mustAddr(s string) netip.Addr {
	a, _ := netip.ParseAddr(s)
	return a.Unmap()
}

func (s *Server) domainRecords(d *store.Domain) ([]DNSRecord, error) {
	dkim, err := mailer.DKIMRecord(d.DKIMPrivateKey)
	if err != nil {
		return nil, err
	}
	host := s.cfg.MailHostname
	var spf, spfNote string
	switch s.cfg.DeliveryMode {
	case config.DeliveryRelay:
		spf = "v=spf1 include:<your-relay-provider> ~all"
		spfNote = "Replace <your-relay-provider> with the SPF include of " + s.cfg.RelayHost + " (see your provider's docs). If an SPF record already exists, merge into it: only one SPF record is allowed."
	case config.DeliveryDirectOrRelay:
		spf = "v=spf1 a:" + host + " include:<your-relay-provider> ~all"
		spfNote = "Authorises this server and your relay (" + s.cfg.RelayHost + "). Merge into an existing SPF record if there is one."
	default:
		spf = "v=spf1 a:" + host + " ~all"
		spfNote = "Authorises this server's IP. If an SPF record already exists (e.g. for Google Workspace / Microsoft 365), add a:" + host + " to it instead of creating a second one."
	}
	return []DNSRecord{
		{Purpose: "DKIM", Type: "TXT", Name: d.DKIMSelector + "._domainkey." + d.Name, Value: dkim,
			Note: "Most DNS providers split long TXT values automatically. Paste the value as-is."},
		{Purpose: "SPF", Type: "TXT", Name: d.Name, Value: spf, Note: spfNote},
		{Purpose: "DMARC", Type: "TXT", Name: "_dmarc." + d.Name, Value: "v=DMARC1; p=quarantine; adkim=r; aspf=r",
			Note: "Skip if you already have a DMARC record. Add rua=mailto:you@" + d.Name + " to receive reports."},
	}, nil
}

func lookupTXT(ctx context.Context, name string) []string {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	txt, _ := net.DefaultResolver.LookupTXT(ctx, name)
	return txt
}

func checkDomain(ctx context.Context, d *store.Domain, recs []DNSRecord, cfg *config.Config) []DNSCheck {
	var out []DNSCheck

	// DKIM
	pub, _ := mailer.DKIMPublicValue(d.DKIMPrivateKey)
	dk := DNSCheck{Name: "DKIM", Status: "fail", Detail: "No DKIM record found at " + recs[0].Name}
	for _, t := range lookupTXT(ctx, recs[0].Name) {
		norm := strings.ReplaceAll(strings.ReplaceAll(t, " ", ""), "\"", "")
		if strings.Contains(norm, "p="+pub) {
			dk = DNSCheck{Name: "DKIM", Status: "ok", Detail: "Published and matches the signing key."}
			break
		}
		if strings.Contains(norm, "p=") {
			dk = DNSCheck{Name: "DKIM", Status: "fail", Detail: "A DKIM record exists but its public key does not match. Update it."}
		}
	}
	out = append(out, dk)

	// SPF
	var spfs []string
	for _, t := range lookupTXT(ctx, d.Name) {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(t)), "v=spf1") {
			spfs = append(spfs, t)
		}
	}
	switch {
	case len(spfs) == 0:
		out = append(out, DNSCheck{Name: "SPF", Status: "fail", Detail: "No SPF record found."})
	case len(spfs) > 1:
		out = append(out, DNSCheck{Name: "SPF", Status: "fail", Detail: "Multiple SPF records found; merge them into one."})
	default:
		spf := strings.ToLower(spfs[0])
		st := DNSCheck{Name: "SPF", Status: "ok", Detail: spfs[0]}
		if cfg.DeliveryMode != config.DeliveryRelay && !spfMentionsHost(ctx, spf, cfg.MailHostname) {
			st.Status = "warn"
			st.Detail = "SPF exists but does not appear to include this server (a:" + cfg.MailHostname + " or its IP): " + spfs[0]
		}
		out = append(out, st)
	}

	// DMARC
	dm := DNSCheck{Name: "DMARC", Status: "warn", Detail: "No DMARC record. Gmail and Yahoo require DMARC for bulk senders, and it improves trust."}
	for _, t := range lookupTXT(ctx, "_dmarc."+d.Name) {
		if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(t)), "V=DMARC1") {
			dm = DNSCheck{Name: "DMARC", Status: "ok", Detail: t}
		}
	}
	out = append(out, dm)
	return out
}

func spfMentionsHost(ctx context.Context, spf, host string) bool {
	if strings.Contains(spf, "a:"+host) || strings.Contains(spf, "include:"+host) {
		return true
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ips, _ := net.DefaultResolver.LookupHost(ctx, host)
	for _, ip := range ips {
		if strings.Contains(spf, "ip4:"+ip) || strings.Contains(spf, "ip6:"+strings.ToLower(ip)) {
			return true
		}
	}
	return false
}

// checkHost resolves the mail hostname and verifies reverse DNS.
func checkHost(ctx context.Context, host string) HostCheck {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	var hc HostCheck
	ips, err := net.DefaultResolver.LookupHost(ctx, host)
	if err != nil {
		hc.Err = "could not resolve " + host + ": " + err.Error()
		return hc
	}
	hc.IPs = ips
	hc.PTROK = true
	checked := 0
	for _, ip := range ips {
		if strings.Contains(ip, ":") {
			continue // IPv6 PTR is checked only if there is no IPv4
		}
		checked++
		names, _ := net.DefaultResolver.LookupAddr(ctx, ip)
		match := false
		for _, n := range names {
			n = strings.TrimSuffix(strings.ToLower(n), ".")
			hc.PTRs = append(hc.PTRs, ip+" → "+n)
			if n == host {
				match = true
			}
		}
		if len(names) == 0 {
			hc.PTRs = append(hc.PTRs, ip+" → (none)")
		}
		if !match {
			hc.PTROK = false
		}
	}
	if checked == 0 {
		hc.PTROK = false
	}
	return hc
}
