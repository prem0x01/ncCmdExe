package core

import (
	"context"
	"net"
	"testing"
	"time"
)

func TestAuthGuardLocksAfterRepeatedFailures(t *testing.T) {
	g := newAuthGuard(3, time.Minute, 5*time.Minute)
	now := time.Now()
	g.now = func() time.Time { return now }

	if g.blocked("1.2.3.4") {
		t.Fatal("fresh host must not be blocked")
	}
	g.fail("1.2.3.4")
	g.fail("1.2.3.4")
	if g.blocked("1.2.3.4") {
		t.Fatal("blocked before reaching the limit")
	}
	if !g.fail("1.2.3.4") {
		t.Fatal("third failure should lock")
	}
	if !g.blocked("1.2.3.4") {
		t.Fatal("expected lockout")
	}
	if g.blocked("5.6.7.8") {
		t.Fatal("lockout leaked to another host")
	}

	now = now.Add(6 * time.Minute)
	if g.blocked("1.2.3.4") {
		t.Fatal("lockout should expire")
	}
}

func TestAuthGuardWindowAndSuccess(t *testing.T) {
	g := newAuthGuard(3, time.Minute, time.Hour)
	now := time.Now()
	g.now = func() time.Time { return now }

	g.fail("h")
	g.fail("h")
	now = now.Add(2 * time.Minute) // old failures age out
	if g.fail("h") {
		t.Fatal("stale failures must not count")
	}
	g.succeed("h")
	g.fail("h")
	if g.fail("h") {
		t.Fatal("success should reset the count")
	}
}

func TestHandleConnectionLockout(t *testing.T) {
	s := NewServer(ServerConfig{Mode: ModeRelay, Security: Security{PSK: "s3cret"}})
	s.guard = newAuthGuard(1, time.Minute, time.Minute) // first failure locks

	// Wrong password: rejected, and the address is now locked out.
	a, b := net.Pipe()
	go func() {
		clientAuth(b, "wrong") //nolint:errcheck
		b.Close()
	}()
	if s.handleConnection(context.Background(), a) {
		t.Fatal("wrong PSK must be rejected")
	}
	host := hostOf(a.RemoteAddr())
	if !s.guard.blocked(host) {
		t.Fatal("failed PSK should lock the address out")
	}

	// Even the right password is now refused before any handshake.
	a2, b2 := net.Pipe()
	defer b2.Close()
	if s.handleConnection(context.Background(), a2) {
		t.Fatal("locked-out address must be refused")
	}
}
