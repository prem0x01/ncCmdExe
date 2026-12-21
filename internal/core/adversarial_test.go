//go:build !windows
// +build !windows

// Package core adversarial tests simulate malicious peers, protocol abuse,
// and timing-attack vectors from a red-team perspective.
package core

import (
	"bytes"
	"context"
	"crypto/hmac"
	"encoding/binary"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/prem0x01/ncCmdExe/internal/protocol"
)

// ── PSK timing ───────────────────────────────────────────────────────────────

// TestPSKRejectionEnforcesDelay verifies that a wrong PSK causes the server to
// delay at least 900 ms before returning, preventing rapid brute-force guessing.
// The delay in serverAuth is time.Sleep(time.Second).
func TestPSKRejectionEnforcesDelay(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()

	done := make(chan time.Duration, 1)
	go func() {
		start := time.Now()
		serverAuth(a, "correct") //nolint:errcheck
		done <- time.Since(start)
	}()

	// client sends wrong MAC
	nonce := make([]byte, authNonceLen)
	io.ReadFull(b, nonce)                   //nolint:errcheck
	b.Write(bytes.Repeat([]byte{0xAA}, 32)) //nolint:errcheck
	io.ReadFull(b, make([]byte, 1))         //nolint:errcheck

	elapsed := <-done
	if elapsed < 900*time.Millisecond {
		t.Errorf("PSK rejection returned in %v — want ≥ 900 ms (brute-force delay absent)", elapsed)
	}
}

// TestPSKReplayAttackFails verifies the replay-resistance property of the
// HMAC-nonce scheme: a MAC computed for one nonce must not validate against a
// different nonce.
func TestPSKReplayAttackFails(t *testing.T) {
	nonce1 := make([]byte, authNonceLen)
	nonce2 := make([]byte, authNonceLen)
	for i := range nonce1 {
		nonce1[i] = byte(i)
	}
	for i := range nonce2 {
		nonce2[i] = byte(i + 1) // different from nonce1
	}

	psk := "replay-test-psk"
	mac1 := authMAC(psk, nonce1)

	// MAC bound to nonce1 must NOT equal authMAC(psk, nonce2).
	if hmac.Equal(mac1, authMAC(psk, nonce2)) {
		t.Error("replay attack would succeed — MAC for nonce1 also validates for nonce2")
	}
}

// ── Protocol abuse ────────────────────────────────────────────────────────────

// TestTruncatedBodyRejected verifies that a peer whose body is shorter than
// the declared length causes ReadPacket to return ErrUnexpectedEOF rather than
// blocking forever or returning garbage.
func TestTruncatedBodyRejected(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()

	go func() {
		// Declare 64-byte body, send only 4 bytes, then close.
		typ := []byte{byte(protocol.MsgFileHeader)}
		lenBuf := make([]byte, 4)
		binary.BigEndian.PutUint32(lenBuf, 64)
		a.Write(append(typ, lenBuf...))         //nolint:errcheck
		a.Write([]byte{0x00, 0x00, 0x00, 0x04}) // 4 bytes < 64 declared
		a.Close()
	}()

	_, _, err := protocol.ReadPacket(b)
	if err == nil {
		t.Error("truncated body: expected error, got nil")
	}
}

// TestOversizedPayloadRejected verifies that ReadPacket rejects a packet whose
// declared length exceeds the per-type cap (the reader must not allocate or
// read a 10 MiB buffer for a data frame).
func TestOversizedPayloadRejected(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()

	go func() {
		// Claim a 10 MiB body for a file-data frame (capped at 32 KiB by protocol).
		typ := []byte{byte(protocol.MsgFileData)}
		lenBuf := make([]byte, 4)
		binary.BigEndian.PutUint32(lenBuf, 10<<20) // 10 MiB
		a.Write(append(typ, lenBuf...))            //nolint:errcheck
		a.Close()
	}()

	_, _, err := protocol.ReadPacket(b)
	if err == nil {
		t.Error("oversized payload: expected error, got nil")
	}
}

// TestUnknownMessageTypeDropped verifies that an unknown message type does not
// panic the exec handler; the connection closes cleanly.
func TestUnknownMessageTypeDropped(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()

	srv := NewServer(ServerConfig{
		Mode:    ModeExecute,
		Command: "echo ok",
	})
	res := make(chan bool, 1)
	go func() { res <- srv.handleConnection(context.Background(), a) }()

	// Send a frame with unknown type 0xFF then close.
	typ := []byte{0xFF}
	lenBuf := make([]byte, 4)
	binary.BigEndian.PutUint32(lenBuf, 2)
	b.Write(append(typ, lenBuf...)) //nolint:errcheck
	b.Write([]byte{0x01, 0x02})     //nolint:errcheck
	b.Close()

	select {
	case <-res:
	case <-time.After(5 * time.Second):
		t.Fatal("server hung after unknown message type")
	}
}

// TestFileTransferDirTraversalVariants checks that multiple traversal patterns
// are all reduced to their base name.
func TestFileTransferDirTraversalVariants(t *testing.T) {
	cases := []struct {
		input string
		want  string
	}{
		{"../../etc/passwd", "passwd"},
		{"../evil", "evil"},
		{"/absolute/path/secret.key", "secret.key"},
		{"normal.txt", "normal.txt"},
		{"sub/dir/file.bin", "file.bin"},
		{"....//....//etc/shadow", "shadow"},
	}
	for _, tc := range cases {
		t.Run(tc.input, func(t *testing.T) {
			got, err := safeDestPath("/safe/dir", tc.input)
			if err != nil {
				if !strings.Contains(err.Error(), "empty") {
					t.Fatalf("safeDestPath(%q): unexpected error: %v", tc.input, err)
				}
				return
			}
			base := got[strings.LastIndex(got, "/")+1:]
			if base != tc.want {
				t.Errorf("safeDestPath(%q) base = %q, want %q", tc.input, base, tc.want)
			}
		})
	}
}

// TestMaxConnsSlotLogic verifies the connection-slot accounting directly:
// with a 1-slot channel, a second concurrent send must fail immediately.
func TestMaxConnsSlotLogic(t *testing.T) {
	slots := make(chan struct{}, 1)

	acquire := func() bool {
		select {
		case slots <- struct{}{}:
			return true
		default:
			return false
		}
	}
	release := func() { <-slots }

	if !acquire() {
		t.Fatal("first acquire failed — slot channel is broken")
	}
	if acquire() {
		t.Error("second acquire succeeded despite max-conns=1 — slot overflow")
	}
	release()
	if !acquire() {
		t.Error("re-acquire after release failed")
	}
}
