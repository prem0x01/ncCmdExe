package scanner

import (
	"net"
	"testing"
	"time"
)

func TestIsPortOpenDetectsOpenPort(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			conn.Close()
		}
	}()

	s := New(ScannerConfig{Timeout: 500 * time.Millisecond})
	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port := mustAtoi(t, portStr)

	if !s.isPortOpen(host, port) {
		t.Errorf("isPortOpen(%s, %d) = false, want true for a listening port", host, port)
	}
}

func TestIsPortOpenDetectsClosedPort(t *testing.T) {
	// Grab a free port, then close it immediately so nothing is listening.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port := mustAtoi(t, portStr)
	ln.Close()

	s := New(ScannerConfig{Timeout: 500 * time.Millisecond})
	if s.isPortOpen(host, port) {
		t.Errorf("isPortOpen(%s, %d) = true, want false for a closed port", host, port)
	}
}

func mustAtoi(t *testing.T, s string) int {
	t.Helper()
	n := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			t.Fatalf("not a number: %q", s)
		}
		n = n*10 + int(c-'0')
	}
	return n
}
