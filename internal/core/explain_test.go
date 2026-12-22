package core

import (
	"errors"
	"fmt"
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
		"locked you out":            errors.New("auth: EOF"),
		"No computer was found":     fmt.Errorf("dial: %w", &net.DNSError{Err: "no such host"}),
		"nothing is being shared":   refused,
		"something odd":             errors.New("something odd"),
	} {
		if got := ExplainConnect(err); !strings.Contains(got, want) {
			t.Errorf("ExplainConnect(%v) = %q, want it to mention %q", err, got, want)
		}
	}
}
