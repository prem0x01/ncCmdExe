package core

import (
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
)

func TestExplainConnect(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	_, refused := net.Dial("tcp", addr)

	for want, err := range map[string]error{
		"password was not accepted": errAuthFailed,
		"Ask for a new code":        errors.New("tls: server certificate fingerprint ab does not match pin"),
		"same encryption setting":   errors.New("tls: first record does not look like a TLS handshake"),
		"hung up":                   errors.New("auth: EOF"),
		"blocks you for 5 minutes":  fmt.Errorf("tls: %w", io.EOF),
		"wrong passwords":           errors.New("tls: read tcp 10.0.0.1:1->10.0.0.2:2: read: connection reset by peer"),
		"No answer":                 errors.New("dial tcp 10.0.0.9:4444: connect: no route to host"),
		"No computer was found":     fmt.Errorf("dial: %w", &net.DNSError{Err: "no such host"}),
		"nothing is being shared":   refused,
		"something odd":             errors.New("something odd"),
	} {
		if got := ExplainConnect(err); !strings.Contains(got, want) {
			t.Errorf("ExplainConnect(%v) = %q, want it to mention %q", err, got, want)
		}
	}
}
