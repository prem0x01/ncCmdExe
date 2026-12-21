package core

import (
	"context"
	"io"
	"net"
	"strings"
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

// TestAuthRejectsShortMAC verifies that clientAuth returns an error when the
// server sends a rejection byte (0x00) rather than accepting (0x01).
// This covers the error return path of clientAuth that is not hit by the
// happy-path matrix test.
func TestAuthRejectsShortMAC(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()

	// Minimal server: send nonce, read MAC, always reject.
	go func() {
		nonce := make([]byte, authNonceLen)
		a.Write(nonce)                   //nolint:errcheck
		io.ReadFull(a, make([]byte, 32)) //nolint:errcheck
		a.Write([]byte{0})               // reject byte
		a.Close()
	}()

	if err := clientAuth(b, "anykey"); err == nil {
		t.Error("clientAuth: expected error on rejection, got nil")
	}
}

// TestSelfSignedCertRoundTrip checks that selfSignedCert produces a usable
// TLS certificate (covers the ECDSA key gen + cert creation branches).
func TestSelfSignedCertRoundTrip(t *testing.T) {
	cert, err := selfSignedCert()
	if err != nil {
		t.Fatalf("selfSignedCert: %v", err)
	}
	if len(cert.Certificate) == 0 {
		t.Fatal("empty certificate chain")
	}
	fp := Fingerprint(cert.Certificate[0])
	if len(fp) != 64 {
		t.Errorf("fingerprint length = %d, want 64 hex chars", len(fp))
	}
}

// TestClientTLSConfigWarnOnUnpinned verifies the onUnpinned callback fires
// when no pin is set.
func TestClientTLSConfigWarnOnUnpinned(t *testing.T) {
	cfg, fp, err := Security{TLS: true}.serverTLSConfig()
	if err != nil {
		t.Fatal(err)
	}

	warned := false
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()

	srv := Security{TLS: true}
	go srv.serverHandshake(a, cfg) //nolint:errcheck

	cli := Security{TLS: true} // no pin
	_, err = cli.clientHandshake(b, func(got string) {
		warned = true
		if got != fp {
			t.Errorf("callback fingerprint = %q, want %q", got, fp)
		}
	})
	if err != nil {
		t.Fatalf("handshake: %v", err)
	}
	if !warned {
		t.Error("onUnpinned callback was not called")
	}
}

// ── runCommand ────────────────────────────────────────────────────────────────

func TestRunCommandSuccess(t *testing.T) {
	out := runCommand("echo hello-world")
	if !strings.Contains(string(out), "hello-world") {
		t.Errorf("runCommand echo: got %q", out)
	}
}

func TestRunCommandBadArgs(t *testing.T) {
	// Unclosed quote is a parse error from splitArgs.
	out := runCommand(`echo "unclosed`)
	if !strings.Contains(string(out), "[error]") {
		t.Errorf("runCommand bad args: got %q", out)
	}
}

func TestRunCommandExitError(t *testing.T) {
	// A command that exits non-zero; CombinedOutput appends the error.
	out := runCommand("false")
	if !strings.Contains(string(out), "[error]") {
		t.Errorf("runCommand false: expected error annotation, got %q", out)
	}
}

// ── activeMode ────────────────────────────────────────────────────────────────

func TestActiveModeLabels(t *testing.T) {
	cases := []struct {
		cfg  ServerConfig
		want string
	}{
		{ServerConfig{Mode: ModeRelay}, "relay"},
		{ServerConfig{Mode: ModeExecute, Command: "id"}, "exec: id"},
		{ServerConfig{Mode: ModeExecREPL}, "exec-repl"},
		{ServerConfig{Mode: ModeTTY}, "remote-shell (PTY)"},
		{ServerConfig{Mode: ModeShell}, "bind-shell (PTY)"},
		{ServerConfig{Mode: ModeStream}, "screen-stream"},
	}
	for _, tc := range cases {
		srv := NewServer(tc.cfg)
		got := srv.activeMode()
		if got != tc.want {
			t.Errorf("activeMode(%v) = %q, want %q", tc.cfg.Mode, got, tc.want)
		}
	}
}
