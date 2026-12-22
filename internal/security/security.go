// Package security implements rate limiting, IP block lists and automatic
// banning of clients that repeatedly fail authentication.
package security

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"

	"go-mailer/internal/store"
)

// ---------------------------------------------------------------- limiter

// Limiter is an in-memory fixed-window counter.
type Limiter struct {
	mu      sync.Mutex
	windows map[string]*window
}

type window struct {
	start time.Time
	dur   time.Duration
	count int
}

func NewLimiter() *Limiter {
	l := &Limiter{windows: map[string]*window{}}
	go l.gc()
	return l
}

// Allow increments the counter for key and reports whether it is still
// within limit for the window. A limit <= 0 means unlimited.
func (l *Limiter) Allow(key string, limit int, dur time.Duration) bool {
	return l.AllowN(key, 1, limit, dur)
}

func (l *Limiter) AllowN(key string, n, limit int, dur time.Duration) bool {
	if limit <= 0 {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	t := time.Now()
	w, ok := l.windows[key]
	if !ok || t.Sub(w.start) >= w.dur {
		w = &window{start: t, dur: dur}
		l.windows[key] = w
	}
	if w.count+n > limit {
		return false
	}
	w.count += n
	return true
}

func (l *Limiter) gc() {
	for range time.Tick(5 * time.Minute) {
		l.mu.Lock()
		t := time.Now()
		for k, w := range l.windows {
			if t.Sub(w.start) >= w.dur {
				delete(l.windows, k)
			}
		}
		l.mu.Unlock()
	}
}

// ---------------------------------------------------------------- IP guard

type Guard struct {
	st        *store.Store
	limiter   *Limiter
	banCount  int
	banPeriod time.Duration

	mu       sync.RWMutex
	prefixes []netip.Prefix
}

func NewGuard(st *store.Store, limiter *Limiter, banCount int, banPeriod time.Duration) *Guard {
	g := &Guard{st: st, limiter: limiter, banCount: banCount, banPeriod: banPeriod}
	g.Reload(context.Background())
	go func() {
		for range time.Tick(30 * time.Second) {
			g.Reload(context.Background())
		}
	}()
	return g
}

// Reload refreshes the cached block list from the database.
func (g *Guard) Reload(ctx context.Context) {
	blocks, err := g.st.ListIPBlocks(ctx)
	if err != nil {
		slog.Error("reload ip blocks", "err", err)
		return
	}
	var p []netip.Prefix
	for _, b := range blocks {
		if pf, err := ParsePrefix(b.CIDR); err == nil {
			p = append(p, pf)
		}
	}
	g.mu.Lock()
	g.prefixes = p
	g.mu.Unlock()
}

func (g *Guard) IsBlocked(ip string) bool {
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	g.mu.RLock()
	defer g.mu.RUnlock()
	for _, p := range g.prefixes {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// AuthFailed records a failed authentication attempt and bans the IP once the
// threshold is reached.
func (g *Guard) AuthFailed(ctx context.Context, ip, where string) {
	if g.banCount <= 0 || ip == "" {
		return
	}
	if g.limiter.Allow("authfail:"+ip, g.banCount, 10*time.Minute) {
		return
	}
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return
	}
	cidr := netip.PrefixFrom(addr.Unmap(), addr.Unmap().BitLen()).String()
	note := fmt.Sprintf("auto-ban: %d failed %s logins in 10 minutes", g.banCount, where)
	if err := g.st.AddIPBlock(ctx, cidr, note, time.Now().Add(g.banPeriod)); err != nil {
		slog.Error("auto-ban", "err", err)
		return
	}
	g.st.AddEvent(ctx, store.Event{Level: "warn", Kind: "security", IP: ip, Text: note})
	g.Reload(ctx)
}

// ---------------------------------------------------------------- helpers

// ParsePrefix accepts "1.2.3.4", "1.2.3.0/24", "2001:db8::/32".
func ParsePrefix(s string) (netip.Prefix, error) {
	s = strings.TrimSpace(s)
	if strings.Contains(s, "/") {
		p, err := netip.ParsePrefix(s)
		if err != nil {
			return p, err
		}
		return p.Masked(), nil
	}
	a, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Prefix{}, err
	}
	a = a.Unmap()
	return netip.PrefixFrom(a, a.BitLen()), nil
}

// IPAllowed reports whether ip matches any entry in list. An empty list allows everything.
func IPAllowed(ip string, list []string) bool {
	if len(list) == 0 {
		return true
	}
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	for _, e := range list {
		if p, err := ParsePrefix(e); err == nil && p.Contains(addr) {
			return true
		}
	}
	return false
}

// HostIP strips the port from a net.Addr / "host:port" string.
func HostIP(addr string) string {
	if h, _, err := net.SplitHostPort(addr); err == nil {
		return h
	}
	return addr
}
