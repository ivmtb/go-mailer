package web

import (
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"

	"go-mailer/internal/mailer"
	"go-mailer/internal/store"
)

func formatNum(n int) string {
	s := strconv.Itoa(n)
	if n < 10000 && n > -10000 {
		return s
	}
	var b strings.Builder
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	return b.String()
}

// ---------------------------------------------------------------- volume chart

// Chart geometry is computed here so the template only places SVG elements
// (the CSP forbids inline styles, and SVG attributes are fine).
type chartBar struct {
	X, W          float64 // bar
	SlotX, SlotW  float64 // hover target (full slot)
	DeliveredPath string
	FailedPath    string
	Label         string // x-axis label ("" when skipped)
	LabelX        float64
	Title         string // tooltip
}

type chartTick struct {
	Y     float64
	Label string
}

type volumeChart struct {
	Width, Height       float64
	PlotLeft, PlotRight float64
	Baseline            float64
	Bars                []chartBar
	Ticks               []chartTick
	Days                []store.DayVolume
	Empty               bool
	TotalDelivered      int
	TotalFailed         int
}

func niceCeil(v int) int {
	if v <= 4 {
		return 4
	}
	exp := math.Pow(10, math.Floor(math.Log10(float64(v))))
	for _, m := range []float64{1, 2, 2.5, 5, 10} {
		if float64(v) <= m*exp {
			return int(m * exp)
		}
	}
	return int(10 * exp)
}

// roundedTop returns a path for a rect whose top corners are rounded (the
// data end) and bottom corners square (anchored to the baseline).
func roundedTop(x, y, w, h, r float64) string {
	if h <= 0 {
		return ""
	}
	r = math.Min(r, math.Min(w/2, h))
	return fmt.Sprintf("M%.1f %.1fV%.1fQ%.1f %.1f %.1f %.1fH%.1fQ%.1f %.1f %.1f %.1fV%.1fZ",
		x, y+h, y+r, x, y, x+r, y, x+w-r, x+w, y, x+w, y+r, y+h)
}

func squareRect(x, y, w, h float64) string {
	if h <= 0 {
		return ""
	}
	return fmt.Sprintf("M%.1f %.1fH%.1fV%.1fH%.1fZ", x, y, x+w, y+h, x)
}

func buildChart(days []store.DayVolume) volumeChart {
	c := volumeChart{Width: 720, Height: 220, PlotLeft: 40, PlotRight: 712, Days: days}
	top, bottom := 14.0, 190.0
	c.Baseline = bottom
	maxV := 0
	for _, d := range days {
		c.TotalDelivered += d.Delivered
		c.TotalFailed += d.Failed
		if t := d.Delivered + d.Failed; t > maxV {
			maxV = t
		}
	}
	c.Empty = maxV == 0
	yMax := niceCeil(maxV)
	scale := (bottom - top) / float64(yMax)
	for _, v := range []int{0, yMax / 2, yMax} {
		c.Ticks = append(c.Ticks, chartTick{Y: bottom - float64(v)*scale, Label: formatNum(v)})
	}
	slot := (c.PlotRight - c.PlotLeft) / float64(len(days))
	w := math.Min(24, slot*0.62)
	const gap = 2.0
	for i, d := range days {
		sx := c.PlotLeft + float64(i)*slot
		x := sx + (slot-w)/2
		b := chartBar{X: x, W: w, SlotX: sx, SlotW: slot, LabelX: sx + slot/2}
		dh := float64(d.Delivered) * scale
		fh := float64(d.Failed) * scale
		if d.Failed > 0 && d.Delivered > 0 {
			b.DeliveredPath = squareRect(x, bottom-dh, w, dh)
			b.FailedPath = roundedTop(x, bottom-dh-fh, w, math.Max(fh-gap, 1), 4)
		} else if d.Delivered > 0 {
			b.DeliveredPath = roundedTop(x, bottom-dh, w, dh, 4)
		} else if d.Failed > 0 {
			b.FailedPath = roundedTop(x, bottom-fh, w, fh, 4)
		}
		if i%2 == (len(days)-1)%2 { // always label the most recent day
			b.Label = d.Day.Format("Jan 2")
		}
		b.Title = fmt.Sprintf("%s — %d delivered, %d failed", d.Day.Format("Mon Jan 2"), d.Delivered, d.Failed)
		if d.Pending > 0 {
			b.Title += fmt.Sprintf(", %d pending", d.Pending)
		}
		c.Bars = append(c.Bars, b)
	}
	return c
}

// ---------------------------------------------------------------- dashboard

type healthItem struct {
	OK     bool
	Warn   bool
	Title  string
	Detail string
	Link   string
}

func (s *Server) dashboard(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	stats, err := s.st.Stats(ctx)
	if err != nil {
		s.serverError(w, err)
		return
	}
	days, err := s.st.DailyVolume(ctx, 14)
	if err != nil {
		s.serverError(w, err)
		return
	}
	chart := buildChart(days)
	domains, _ := s.st.ListDomains(ctx)
	keys, _ := s.st.ListAPIKeys(ctx)
	recent, _, _ := s.st.ListDeliveries(ctx, store.DeliveryFilter{Limit: 6})
	host := checkHost(ctx, s.cfg.MailHostname)

	rate := ""
	if t := chart.TotalDelivered + chart.TotalFailed; t > 0 {
		p := float64(chart.TotalDelivered) / float64(t) * 100
		rate = strconv.FormatFloat(math.Floor(p*10)/10, 'f', -1, 64) + "%"
	}

	health := []healthItem{
		{OK: len(domains) > 0, Title: "Sending domain", Link: "/admin/domains",
			Detail: map[bool]string{true: fmt.Sprintf("%d configured", len(domains)), false: "Add the domain you send from"}[len(domains) > 0]},
		{OK: len(keys) > 0, Title: "API key", Link: "/admin/keys",
			Detail: map[bool]string{true: fmt.Sprintf("%d created", len(keys)), false: "Create a key for your app or website"}[len(keys) > 0]},
		{OK: s.tlsMode != "self-signed", Warn: s.tlsMode == "self-signed", Title: "SMTP certificate",
			Detail: map[bool]string{true: "Trusted certificate (" + s.tlsMode + ")", false: "Self-signed: set TRAEFIK_ACME_FILE or TLS_CERT_FILE"}[s.tlsMode != "self-signed"]},
	}
	if s.cfg.DeliveryMode != "relay" {
		d := "Reverse DNS points to " + s.cfg.MailHostname
		if !host.PTROK {
			d = "Ask your host to set the IP's PTR record to " + s.cfg.MailHostname
		}
		health = append(health, healthItem{OK: host.PTROK, Warn: !host.PTROK, Title: "Reverse DNS", Detail: d})
	}

	todo := 0
	for _, h := range health {
		if !h.OK {
			todo++
		}
	}
	s.render(w, r, "dashboard", map[string]any{
		"Todo":  todo,
		"Stats": stats, "Chart": chart, "Rate": rate, "Domains": domains, "Recent": recent,
		"Health": health, "Host": host, "Cfg": s.cfg, "TLSMode": s.tlsMode,
	})
}

func (s *Server) probePort25(w http.ResponseWriter, r *http.Request) {
	if err := s.svc.ProbePort25(r.Context()); err != nil {
		s.redirect(w, r, "/admin", "err", "Outbound port 25 looks blocked ("+err.Error()+"). Ask your provider to open it, or use DELIVERY_MODE=relay / direct_fallback_relay.")
		return
	}
	s.redirect(w, r, "/admin", "ok", "Outbound port 25 is open, so direct delivery is possible.")
}

func (s *Server) testSend(w http.ResponseWriter, r *http.Request) {
	req := &mailer.SendRequest{
		From:    r.PostFormValue("from"),
		To:      mailer.AddressList{r.PostFormValue("to")},
		Subject: r.PostFormValue("subject"),
		Text:    r.PostFormValue("body"),
	}
	raw, from, rcpts, err := req.Build(s.cfg.MailHostname)
	if err == nil {
		_, err = s.svc.Submit(r.Context(), mailer.Submission{Source: "admin", ClientIP: s.clientIP(r), EnvelopeFrom: from, Rcpts: rcpts, Raw: raw})
	}
	if err != nil {
		s.redirect(w, r, "/admin", "err", "Test email not queued: "+err.Error())
		return
	}
	s.redirect(w, r, "/admin/logs", "ok", "Test email queued. Watch it below.")
}
