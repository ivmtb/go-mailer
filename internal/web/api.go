package web

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"

	"go-mailer/internal/mailer"
	"go-mailer/internal/security"
)

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func apiError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func bearer(r *http.Request) string {
	if k := r.Header.Get("X-API-Key"); k != "" {
		return k
	}
	h := r.Header.Get("Authorization")
	if len(h) > 7 && strings.EqualFold(h[:7], "bearer ") {
		return strings.TrimSpace(h[7:])
	}
	return ""
}

// requestOrigin returns the browser origin of a request ("" for
// server-to-server calls, which send neither Origin nor Referer).
func requestOrigin(r *http.Request) string {
	if o := r.Header.Get("Origin"); o != "" && o != "null" {
		return o
	}
	if ref := r.Header.Get("Referer"); ref != "" {
		if u, err := url.Parse(ref); err == nil && u.Host != "" {
			return u.Scheme + "://" + u.Host
		}
	}
	return ""
}

// originAllowed matches an origin against entries like
// "https://example.com", "example.com" (any scheme) or "*.example.com".
func originAllowed(origin string, list []string) bool {
	u, err := url.Parse(strings.ToLower(origin))
	if err != nil || u.Host == "" {
		return false
	}
	for _, e := range list {
		scheme, host := "", e
		if i := strings.Index(e, "://"); i >= 0 {
			scheme, host = e[:i], e[i+3:]
		}
		host = strings.TrimRight(host, "/")
		if scheme != "" && scheme != u.Scheme {
			continue
		}
		if host == u.Host {
			return true
		}
		if strings.HasPrefix(host, "*.") && strings.HasSuffix(u.Host, host[1:]) {
			return true
		}
	}
	return false
}

func setCORS(w http.ResponseWriter, origin string) {
	h := w.Header()
	h.Set("Access-Control-Allow-Origin", origin)
	h.Add("Vary", "Origin")
	h.Set("Access-Control-Allow-Methods", "POST, OPTIONS")
	h.Set("Access-Control-Allow-Headers", "Authorization, Content-Type, X-API-Key")
	h.Set("Access-Control-Max-Age", "600")
}

// apiPreflight answers CORS preflights. Preflights carry no credentials, so
// an origin is accepted if any active key allows it; the real request is
// then checked against its own key.
func (s *Server) apiPreflight(w http.ResponseWriter, r *http.Request) {
	origin := r.Header.Get("Origin")
	if origin == "" || s.guard.IsBlocked(s.clientIP(r)) {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	keys, err := s.st.ListAPIKeys(r.Context())
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	for _, k := range keys {
		if k.Active && k.AllowAPI && originAllowed(origin, k.Origins) {
			setCORS(w, origin)
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
	w.WriteHeader(http.StatusForbidden)
}

// apiSend handles POST /api/v1/send.
func (s *Server) apiSend(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ip := s.clientIP(r)
	if s.guard.IsBlocked(ip) {
		apiError(w, http.StatusForbidden, "access denied")
		return
	}
	key, err := s.svc.Authenticate(ctx, bearer(r))
	if err != nil {
		if errors.Is(err, mailer.ErrUnauthorized) {
			s.guard.AuthFailed(ctx, ip, "API")
			apiError(w, http.StatusUnauthorized, "invalid or missing API key")
			return
		}
		slog.Error("api auth", "err", err)
		apiError(w, http.StatusInternalServerError, "internal error")
		return
	}

	reject := func(code int, msg string) {
		s.svc.RejectLog(ctx, "api", ip, key.Name, errors.New(msg))
		apiError(w, code, msg)
	}

	if !key.AllowAPI {
		reject(http.StatusForbidden, "this API key is not enabled for the HTTP API")
		return
	}
	if !security.IPAllowed(ip, key.IPs) {
		reject(http.StatusForbidden, "this API key is not allowed from your IP address")
		return
	}
	if origin := requestOrigin(r); origin != "" || len(key.Origins) > 0 {
		if origin == "" {
			reject(http.StatusForbidden, "this API key may only be used from its allowed websites (missing Origin header)")
			return
		}
		if !originAllowed(origin, key.Origins) {
			reject(http.StatusForbidden, "requests from origin "+origin+" are not allowed for this API key")
			return
		}
		if r.Header.Get("Origin") != "" {
			setCORS(w, r.Header.Get("Origin"))
		}
	}

	// Allow for base64 overhead of attachments.
	r.Body = http.MaxBytesReader(w, r.Body, s.cfg.MaxMessageBytes*4/3+64*1024)
	var req mailer.SendRequest
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			reject(http.StatusRequestEntityTooLarge, "request body too large")
			return
		}
		reject(http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	raw, from, rcpts, err := req.Build(s.cfg.MailHostname)
	if err != nil {
		reject(http.StatusUnprocessableEntity, err.Error())
		return
	}
	res, err := s.svc.Submit(ctx, mailer.Submission{
		Key: key, Source: "api", ClientIP: ip, EnvelopeFrom: from, Rcpts: rcpts, Raw: raw,
	})
	if err != nil {
		s.svc.RejectLog(ctx, "api", ip, key.Name, err)
		var pe *mailer.PolicyError
		switch {
		case errors.As(err, &pe):
			apiError(w, http.StatusForbidden, pe.Msg)
		case errors.Is(err, mailer.ErrRateLimited):
			w.Header().Set("Retry-After", "60")
			apiError(w, http.StatusTooManyRequests, "rate limit exceeded")
		default:
			slog.Error("api submit", "err", err)
			apiError(w, http.StatusInternalServerError, "internal error")
		}
		return
	}
	writeJSON(w, http.StatusAccepted, struct {
		Status string `json:"status"`
		*mailer.Result
	}{"queued", res})
}
