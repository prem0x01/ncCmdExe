package core

import (
	"context"
	"io"
	"net"
	"testing"
	"time"
)

func TestParseForward(t *testing.T) {
	ok := map[string][2]string{
		"8080:example.com:80":         {"127.0.0.1:8080", "example.com:80"},
		"0.0.0.0:8080:10.0.0.5:22":    {"0.0.0.0:8080", "10.0.0.5:22"},
		"9000:[::1]:22":               {"127.0.0.1:9000", "[::1]:22"},
		"[::1]:9000:db.internal:5432": {"[::1]:9000", "db.internal:5432"},
	}
	for spec, want := range ok {
		got, err := ParseForward(spec, "")
		if err != nil {
			t.Errorf("%q: %v", spec, err)
			continue
		}
		if got.Listen != want[0] || got.Target != want[1] {
			t.Errorf("%q = %s -> %s, want %s -> %s", spec, got.Listen, got.Target, want[0], want[1])
		}
	}
	if g, _ := ParseForward("80:h:81", "0.0.0.0"); g.Listen != "0.0.0.0:80" {
		t.Errorf("default bind override = %s", g.Listen)
	}
	for _, bad := range []string{"", "80", "80:host", "x:host:80", "80:host:0", "80:host:70000", "80::80", "[::1:80:h:1"} {
		if _, err := ParseForward(bad, ""); err == nil {
			t.Errorf("%q should be rejected", bad)
		}
	}
}

func TestForwarderRelays(t *testing.T) {
	echo, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echo.Close()
	go func() {
		for {
			c, err := echo.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); io.Copy(c, c) }() //nolint:errcheck
		}
	}()

	f, err := NewForwarder(ForwardConfig{Listen: "127.0.0.1:0", Target: echo.Addr().String(), MaxConns: 1})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- f.Serve(ctx) }()

	c, err := net.Dial("tcp", f.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4)
	if _, err := io.ReadFull(c, buf); err != nil || string(buf) != "ping" {
		t.Fatalf("echo = %q, %v", buf, err)
	}

	// Second client exceeds --max-conns and is dropped.
	c2, err := net.Dial("tcp", f.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	c2.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := c2.Read(buf); err == nil {
		t.Error("second connection should have been closed")
	}
	c2.Close()
	c.Close()

	cancel()
	select {
	case err := <-served:
		if err != nil {
			t.Errorf("Serve: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not stop after cancel")
	}
}

func TestForwarderDeadTarget(t *testing.T) {
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	dead := l.Addr().String()
	l.Close()
	f, err := NewForwarder(ForwardConfig{Listen: "127.0.0.1:0", Target: dead, DialTimeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go f.Serve(ctx) //nolint:errcheck
	c, err := net.Dial("tcp", f.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.Read(make([]byte, 1)); err == nil {
		t.Error("connection to a dead target should be closed")
	}
}
