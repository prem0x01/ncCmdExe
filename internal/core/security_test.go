package core

import (
	"context"
	"net"
	"testing"
	"time"
)

// handshake runs server and client handshakes over an in-memory pipe and
// returns both errors plus a round-trip check when both succeed.
func handshake(t *testing.T, srv, cli Security) (srvErr, cliErr error) {
	t.Helper()
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()

	tcfg, _, err := srv.serverTLSConfig()
	if err != nil {
		t.Fatal(err)
	}
	if !srv.TLS {
		tcfg = nil
	}

	done := make(chan error, 1)
	go func() {
		c, err := srv.serverHandshake(a, tcfg)
		if err == nil {
			buf := make([]byte, 4)
			if _, err = c.Read(buf); err == nil && string(buf) != "ping" {
				t.Errorf("got %q", buf)
			}
		}
		done <- err
	}()
	c, cliErr := cli.clientHandshake(b, nil)
	if cliErr == nil {
		c.Write([]byte("ping")) //nolint:errcheck
	} else {
		b.Close()
	}
	return <-done, cliErr
}

func TestHandshakeMatrix(t *testing.T) {
	_, fp, err := Security{TLS: true}.serverTLSConfig()
	if err != nil || fp == "" {
		t.Fatal(err)
	}
	cases := []struct {
		name     string
		srv, cli Security
		wantOK   bool
	}{
		{"plain", Security{}, Security{}, true},
		{"psk ok", Security{PSK: "s3cret"}, Security{PSK: "s3cret"}, true},
		{"psk wrong", Security{PSK: "s3cret"}, Security{PSK: "nope"}, false},
		{"tls unpinned", Security{TLS: true}, Security{TLS: true}, true},
		{"tls + psk", Security{TLS: true, PSK: "k"}, Security{TLS: true, PSK: "k"}, true},
		{"tls wrong pin", Security{TLS: true}, Security{TLS: true, Pin: "00ff"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			se, ce := handshake(t, tc.srv, tc.cli)
			if ok := se == nil && ce == nil; ok != tc.wantOK {
				t.Fatalf("server err=%v client err=%v, wantOK=%v", se, ce, tc.wantOK)
			}
		})
	}
}

func TestPinnedFingerprintAccepted(t *testing.T) {
	cfg, fp, err := Security{TLS: true}.serverTLSConfig()
	if err != nil {
		t.Fatal(err)
	}
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	srv := Security{TLS: true}
	go srv.serverHandshake(a, cfg) //nolint:errcheck
	if _, err := (Security{TLS: true, Pin: fp}).clientHandshake(b, nil); err != nil {
		t.Fatalf("pinned handshake failed: %v", err)
	}
}

func TestBindHostDefaults(t *testing.T) {
	cases := []struct {
		name      string
		cfg       ServerConfig
		want      string
		defaulted bool
	}{
		{"relay all interfaces", ServerConfig{Mode: ModeRelay}, "", false},
		{"stream all interfaces", ServerConfig{Mode: ModeStream}, "", false},
		{"shell loopback", ServerConfig{Mode: ModeShell}, "127.0.0.1", true},
		{"exec-mode loopback", ServerConfig{Mode: ModeExecREPL}, "127.0.0.1", true},
		{"tty loopback", ServerConfig{Mode: ModeTTY}, "127.0.0.1", true},
		{"execute loopback", ServerConfig{Mode: ModeExecute, Command: "id"}, "127.0.0.1", true},
		{"explicit bind wins", ServerConfig{Mode: ModeShell, Security: Security{Bind: "0.0.0.0"}}, "0.0.0.0", false},
		{"BindAll opt-out", ServerConfig{Mode: ModeShell, Security: Security{BindAll: true}}, "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, defaulted := NewServer(tc.cfg).bindHost()
			if got != tc.want || defaulted != tc.defaulted {
				t.Fatalf("bindHost() = (%q, %v), want (%q, %v)", got, defaulted, tc.want, tc.defaulted)
			}
		})
	}
}

// A rejected handshake must not count as the connection --once waits for.
func TestHandleConnectionReportsHandshakeResult(t *testing.T) {
	srv := NewServer(ServerConfig{Mode: ModeExecute, Command: "echo hi", Security: Security{PSK: "right"}})

	run := func(psk string) bool {
		a, b := net.Pipe()
		defer b.Close()
		res := make(chan bool, 1)
		go func() { res <- srv.handleConnection(context.Background(), a) }()
		cl := Security{PSK: psk}
		if _, err := cl.clientHandshake(b, nil); err != nil && psk == "right" {
			t.Errorf("client handshake: %v", err)
		}
		if psk == "right" {
			// Read the command output, then hang up so the session ends.
			buf := make([]byte, 16)
			b.SetReadDeadline(time.Now().Add(5 * time.Second)) //nolint:errcheck
			b.Read(buf)                                        //nolint:errcheck
			b.Close()
		}
		select {
		case ok := <-res:
			return ok
		case <-time.After(10 * time.Second):
			t.Fatal("handleConnection did not return")
			return false
		}
	}
	if run("wrong") {
		t.Error("wrong PSK reported as a served connection")
	}
	if !run("right") {
		t.Error("correct PSK not reported as a served connection")
	}
}
