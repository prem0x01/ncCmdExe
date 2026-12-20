//go:build !windows
// +build !windows

package core

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/prem0x01/ncCmdExe/internal/protocol"
)

// ── uploadFile / downloadFile round-trips ─────────────────────────────────────

// TestClientUploadFileRoundtrip uploads a small file through the full wire
// protocol and verifies the server receives the exact bytes.
// recvFile sends its own MsgFileAck, so the server goroutine does not send one.
func TestClientUploadFileRoundtrip(t *testing.T) {
	t.Parallel()
	want := []byte("uploaded content for test\n")

	src := filepath.Join(t.TempDir(), "upload.txt")
	if err := os.WriteFile(src, want, 0o600); err != nil {
		t.Fatal(err)
	}

	cConn, sConn := net.Pipe()
	t.Cleanup(func() { cConn.Close(); sConn.Close() })
	destDir := t.TempDir()

	srvDone := make(chan string, 1)
	go func() {
		// recvFile reads header+body and sends its own ack.
		dest, err := recvFile(sConn, destDir)
		if err != nil {
			srvDone <- "recv error: " + err.Error()
			return
		}
		srvDone <- dest
	}()

	cli := &Client{sendFile: src}
	cli.uploadFile(cConn)

	select {
	case result := <-srvDone:
		if len(result) > 0 && result[:len("recv error")] == "recv error" {
			t.Fatal(result)
		}
		got, err := os.ReadFile(result)
		if err != nil {
			t.Fatalf("read saved file: %v", err)
		}
		if string(got) != string(want) {
			t.Errorf("file content = %q, want %q", got, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("server did not receive file within 5 s")
	}
}

// TestClientDownloadFileRoundtrip asks the server to send a file and verifies
// the client saves it correctly.
func TestClientDownloadFileRoundtrip(t *testing.T) {
	// Not parallel — temporarily changes working directory.
	want := []byte("server-side content\n")

	serveFile := filepath.Join(t.TempDir(), "serve.txt")
	if err := os.WriteFile(serveFile, want, 0o600); err != nil {
		t.Fatal(err)
	}

	cConn, sConn := net.Pipe()
	t.Cleanup(func() { cConn.Close(); sConn.Close() })

	go func() {
		sendFile(sConn, serveFile) //nolint:errcheck
		// Drain the ack that recvFile writes back; net.Pipe is unbuffered.
		sConn.Read(make([]byte, 16)) //nolint:errcheck
	}()

	origWD, _ := os.Getwd()
	destDir := t.TempDir()
	os.Chdir(destDir)                      //nolint:errcheck
	t.Cleanup(func() { os.Chdir(origWD) }) //nolint:errcheck

	cli := &Client{}
	cli.downloadFile(cConn)

	entries, _ := os.ReadDir(destDir)
	if len(entries) != 1 {
		t.Fatalf("expected 1 saved file, got %d", len(entries))
	}
	got, _ := os.ReadFile(filepath.Join(destDir, entries[0].Name()))
	if string(got) != string(want) {
		t.Errorf("downloaded = %q, want %q", got, want)
	}
}

// ── execUpload ────────────────────────────────────────────────────────────────

// TestExecUploadSendsFileAndWaitsAck verifies the in-REPL upload helper.
func TestExecUploadSendsFileAndWaitsAck(t *testing.T) {
	t.Parallel()
	want := []byte("exec-upload payload\n")

	src := filepath.Join(t.TempDir(), "exec_up.txt")
	if err := os.WriteFile(src, want, 0o600); err != nil {
		t.Fatal(err)
	}

	cConn, sConn := net.Pipe()
	t.Cleanup(func() { cConn.Close(); sConn.Close() })
	destDir := t.TempDir()

	srvDone := make(chan error, 1)
	go func() {
		_, err := recvFile(sConn, destDir)
		srvDone <- err
	}()

	cli := &Client{}
	cli.execUpload(cConn, src)

	select {
	case err := <-srvDone:
		if err != nil {
			t.Fatalf("server recv: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timeout waiting for server to receive file")
	}
}

// ── receiveFileInline ─────────────────────────────────────────────────────────

// TestReceiveFileInlineHappyPath verifies that a file sent on a live connection
// is saved to the working directory.
func TestReceiveFileInlineHappyPath(t *testing.T) {
	// Not parallel — temporarily changes working directory.
	want := []byte("inline receive\n")

	cConn, sConn := net.Pipe()
	t.Cleanup(func() { cConn.Close(); sConn.Close() })

	go func() {
		p := filepath.Join(t.TempDir(), "inline.txt")
		os.WriteFile(p, want, 0o600) //nolint:errcheck
		sendFile(sConn, p)           //nolint:errcheck
		// Drain the ack receiveFileInline sends back; net.Pipe is unbuffered.
		sConn.Read(make([]byte, 16)) //nolint:errcheck
	}()

	origWD, _ := os.Getwd()
	destDir := t.TempDir()
	os.Chdir(destDir)                      //nolint:errcheck
	t.Cleanup(func() { os.Chdir(origWD) }) //nolint:errcheck

	// Read the header manually so we can call receiveFileInline.
	cConn.SetReadDeadline(time.Now().Add(5 * time.Second)) //nolint:errcheck
	_, hdrPayload, err := protocol.ReadPacket(cConn)
	if err != nil {
		t.Fatalf("read header: %v", err)
	}
	name, size, err := protocol.DecodeFileHeader(hdrPayload)
	if err != nil {
		t.Fatalf("decode header: %v", err)
	}

	cli := &Client{}
	cli.receiveFileInline(cConn, name, size)

	entries, _ := os.ReadDir(destDir)
	if len(entries) != 1 {
		t.Fatalf("expected 1 saved file, got %d", len(entries))
	}
	got, _ := os.ReadFile(filepath.Join(destDir, entries[0].Name()))
	if string(got) != string(want) {
		t.Errorf("inline file = %q, want %q", got, want)
	}
}

// ── shortPath ─────────────────────────────────────────────────────────────────

func TestShortPathReplacesHomePrefix(t *testing.T) {
	home, _ := os.UserHomeDir()
	cases := []struct {
		in, want string
	}{
		{home + "/foo/bar", "~/foo/bar"},
		{home, "~"},
		{"/other/path", "/other/path"},
	}
	for _, tc := range cases {
		got := shortPath(tc.in)
		if got != tc.want {
			t.Errorf("shortPath(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// ── collectWithInterrupt ──────────────────────────────────────────────────────

// TestCollectOutputReceivesData verifies collectOutput captures MsgData frames
// and returns the exit code from MsgCmdExit.
func TestCollectOutputReceivesData(t *testing.T) {
	t.Parallel()
	cConn, sConn := net.Pipe()
	t.Cleanup(func() { cConn.Close(); sConn.Close() })

	go func() {
		protocol.SendPacket(sConn, protocol.MsgData, []byte("hello\n"))              //nolint:errcheck
		protocol.SendPacket(sConn, protocol.MsgData, []byte("world\n"))              //nolint:errcheck
		protocol.SendPacket(sConn, protocol.MsgCmdExit, protocol.EncodeExitCode(42)) //nolint:errcheck
	}()

	cli := &Client{}
	code := cli.collectOutput(cConn)
	if code != 42 {
		t.Errorf("collectOutput exit code = %d, want 42", code)
	}
}

// TestCollectOutputConnClosedReturnsError verifies that a closed connection
// causes collectOutput to return -1.
func TestCollectOutputConnClosedReturnsError(t *testing.T) {
	t.Parallel()
	cConn, sConn := net.Pipe()
	t.Cleanup(func() { cConn.Close(); sConn.Close() })

	sConn.Close()
	cli := &Client{}
	code := cli.collectOutput(cConn)
	if code != -1 {
		t.Errorf("collectOutput on closed conn = %d, want -1", code)
	}
}

// TestCollectOutputCwdUpdated verifies that MsgCwd packets update the cwd out-param.
func TestCollectOutputCwdUpdated(t *testing.T) {
	t.Parallel()
	cConn, sConn := net.Pipe()
	t.Cleanup(func() { cConn.Close(); sConn.Close() })

	go func() {
		protocol.SendPacket(sConn, protocol.MsgCwd, []byte("/tmp/newdir"))          //nolint:errcheck
		protocol.SendPacket(sConn, protocol.MsgCmdExit, protocol.EncodeExitCode(0)) //nolint:errcheck
	}()

	cli := &Client{}
	cwd := ""
	cli.collectWithInterrupt(context.Background(), cConn, &cwd)
	if cwd != "/tmp/newdir" {
		t.Errorf("cwd = %q, want /tmp/newdir", cwd)
	}
}

// ── NewClient / TestConnection ────────────────────────────────────────────────

// TestNewClientFieldMapping verifies that NewClient maps config fields correctly.
func TestNewClientFieldMapping(t *testing.T) {
	cfg := ClientConfig{
		Host:    "127.0.0.1",
		Port:    1234,
		Timeout: 5,
		Retries: 3,
		Mode:    ModeExecREPL,
	}
	cli := NewClient(cfg)
	if cli.host != "127.0.0.1" || cli.port != 1234 || cli.timeout != 5 || cli.retries != 3 {
		t.Errorf("NewClient: unexpected field values: %+v", cli)
	}
	if !cli.execMode {
		t.Error("NewClient: execMode should be true for ModeExecREPL")
	}
}

// TestConnectionAccepted verifies TestConnection returns nil when the port is open.
func TestConnectionAccepted(t *testing.T) {
	t.Parallel()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, _ := ln.Accept()
		if c != nil {
			c.Close()
		}
	}()

	_, portStr, _ := net.SplitHostPort(ln.Addr().String())
	var p int
	for _, c := range portStr {
		p = p*10 + int(c-'0')
	}
	cli := NewClient(ClientConfig{Host: "127.0.0.1", Port: p, Timeout: 2})
	if err := cli.TestConnection(); err != nil {
		t.Errorf("TestConnection: %v", err)
	}
}

// TestConnectionRefused verifies TestConnection returns an error when the port is closed.
func TestConnectionRefused(t *testing.T) {
	t.Parallel()
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	_, portStr, _ := net.SplitHostPort(ln.Addr().String())
	ln.Close()

	var p int
	for _, c := range portStr {
		p = p*10 + int(c-'0')
	}
	cli := NewClient(ClientConfig{Host: "127.0.0.1", Port: p, Timeout: 1})
	if err := cli.TestConnection(); err == nil {
		t.Error("TestConnection on closed port: expected error, got nil")
	}
}

// ── Mode.String ───────────────────────────────────────────────────────────────

func TestModeString(t *testing.T) {
	cases := map[Mode]string{
		ModeRelay:    "relay",
		ModeExecute:  "execute",
		ModeShell:    "shell",
		ModeExecREPL: "exec-mode",
		ModeTTY:      "tty",
		ModeStream:   "stream",
	}
	for mode, want := range cases {
		got := mode.String()
		if got != want {
			t.Errorf("Mode(%d).String() = %q, want %q", mode, got, want)
		}
	}
}
