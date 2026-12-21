package core

import (
	"net"
	"sync"
	"time"
)

// authGuard locks out a peer address after repeated failed PSK attempts. The
// per-attempt delay in serverAuth only slows a single connection; parallel
// connections need this to make guessing impractical.
type authGuard struct {
	mu       sync.Mutex
	max      int
	window   time.Duration
	lockFor  time.Duration
	now      func() time.Time
	failures map[string][]time.Time
	locked   map[string]time.Time
}

func newAuthGuard(max int, window, lockFor time.Duration) *authGuard {
	return &authGuard{
		max: max, window: window, lockFor: lockFor,
		now:      time.Now,
		failures: map[string][]time.Time{},
		locked:   map[string]time.Time{},
	}
}

// hostOf strips the port so every connection from one address counts together.
func hostOf(addr net.Addr) string {
	h, _, err := net.SplitHostPort(addr.String())
	if err != nil {
		return addr.String()
	}
	return h
}

// blocked reports whether host is currently locked out.
func (g *authGuard) blocked(host string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	until, ok := g.locked[host]
	if !ok {
		return false
	}
	if g.now().After(until) {
		delete(g.locked, host)
		return false
	}
	return true
}

// fail records a failed attempt and reports whether it triggered a lockout.
func (g *authGuard) fail(host string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	recent := g.failures[host][:0]
	for _, t := range g.failures[host] {
		if now.Sub(t) < g.window {
			recent = append(recent, t)
		}
	}
	recent = append(recent, now)
	if len(recent) >= g.max {
		g.locked[host] = now.Add(g.lockFor)
		delete(g.failures, host)
		return true
	}
	g.failures[host] = recent
	return false
}

// succeed clears the failure history for host.
func (g *authGuard) succeed(host string) {
	g.mu.Lock()
	delete(g.failures, host)
	g.mu.Unlock()
}
