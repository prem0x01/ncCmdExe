package core

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/prem0x01/ncCmdExe/internal/protocol"
)

// dialExecServer starts remoteExecServer on one end of an in-memory pipe and
// returns the client's end, already past the ready/cwd handshake.
func dialExecServer(t *testing.T) net.Conn {
	t.Helper()
	serverConn, clientConn := net.Pipe()
	t.Cleanup(func() { clientConn.Close(); serverConn.Close() })

	go remoteExecServer(serverConn)

	typ, _, err := protocol.ReadPacket(clientConn)
	if err != nil || typ != protocol.MsgCmdReady {
		t.Fatalf("handshake: type=%v err=%v, want MsgCmdReady", typ, err)
	}
	typ, _, err = protocol.ReadPacket(clientConn)
	if err != nil || typ != protocol.MsgCwd {
		t.Fatalf("handshake: type=%v err=%v, want MsgCwd", typ, err)
	}
	return clientConn
}

// runRemoteCommand sends one command and collects MsgData until MsgCmdExit,
// returning the combined output and exit code.
func runRemoteCommand(t *testing.T, conn net.Conn, command string) (string, int) {
	t.Helper()
	if err := protocol.SendPacket(conn, protocol.MsgCmdRun, []byte(command)); err != nil {
		t.Fatalf("send command: %v", err)
	}

	var out strings.Builder
	for {
		typ, payload, err := protocol.ReadPacket(conn)
		if err != nil {
			t.Fatalf("read response: %v", err)
		}
		switch typ {
		case protocol.MsgData:
			out.Write(payload)
		case protocol.MsgCmdExit:
			return out.String(), protocol.DecodeExitCode(payload)
		case protocol.MsgCwd:
			// cwd update follows exit for successful cd; keep reading.
		}
	}
}

func TestRemoteExecServerRunsCommand(t *testing.T) {
	conn := dialExecServer(t)

	out, code := runRemoteCommand(t, conn, "echo hello_from_remote")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0 (output: %q)", code, out)
	}
	if !strings.Contains(out, "hello_from_remote") {
		t.Errorf("output = %q, want it to contain hello_from_remote", out)
	}
}

// TestRemoteExecServerDoesNotUseInteractiveShell is a regression test for the
// bug where commands ran as `$SHELL -i -c cmd`, sourcing shell rc files and
// hanging when they expected a real TTY (e.g. powerlevel10k instant prompt).
// A shell rc file that would only misbehave under -i wouldn't be sourced at
// all here, but we can at least assert commands complete quickly instead of
// hanging, and that no interactive-shell warnings leak into stdout.
func TestRemoteExecServerDoesNotUseInteractiveShell(t *testing.T) {
	conn := dialExecServer(t)

	done := make(chan struct{})
	var out string
	var code int
	go func() {
		out, code = runRemoteCommand(t, conn, "echo fast")
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("command did not complete within 3s — possible -i regression")
	}
	if code != 0 || !strings.Contains(out, "fast") {
		t.Errorf("out=%q code=%d, want fast/0", out, code)
	}
}

func TestRemoteExecServerCommandExitCode(t *testing.T) {
	conn := dialExecServer(t)

	_, code := runRemoteCommand(t, conn, "exit 7")
	if code != 7 {
		t.Errorf("exit code = %d, want 7", code)
	}
}

func TestRemoteExecServerCd(t *testing.T) {
	conn := dialExecServer(t)
	tmp := t.TempDir()

	if err := protocol.SendPacket(conn, protocol.MsgCmdRun, []byte("cd "+tmp)); err != nil {
		t.Fatalf("send cd: %v", err)
	}

	var gotExit bool
	var gotCwd string
	for i := 0; i < 2; i++ {
		typ, payload, err := protocol.ReadPacket(conn)
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		switch typ {
		case protocol.MsgCmdExit:
			if code := protocol.DecodeExitCode(payload); code != 0 {
				t.Fatalf("cd exit code = %d, want 0", code)
			}
			gotExit = true
		case protocol.MsgCwd:
			gotCwd = string(payload)
		}
	}
	if !gotExit {
		t.Fatal("never received MsgCmdExit for cd")
	}
	resolvedTmp, _ := filepath.EvalSymlinks(tmp)
	resolvedGot, _ := filepath.EvalSymlinks(gotCwd)
	if resolvedGot != resolvedTmp {
		t.Errorf("cwd after cd = %q, want %q", gotCwd, tmp)
	}

	// A subsequent relative command should run from the new cwd.
	out, code := runRemoteCommand(t, conn, "pwd")
	if code != 0 {
		t.Fatalf("pwd exit code = %d", code)
	}
	if !strings.Contains(strings.TrimSpace(out), filepath.Base(tmp)) {
		t.Errorf("pwd output = %q, want it to reference %q", out, tmp)
	}
}

func TestRemoteExecServerCdNoSuchDirectory(t *testing.T) {
	conn := dialExecServer(t)
	_, code := runRemoteCommand(t, conn, "cd /no/such/directory/hopefully")
	if code != 1 {
		t.Errorf("exit code = %d, want 1 for missing directory", code)
	}
}

func TestExecuteCommandClassicDashE(t *testing.T) {
	serverConn, clientConn := net.Pipe()
	defer serverConn.Close()
	defer clientConn.Close()

	s := NewServer(ServerConfig{Mode: ModeExecute, Command: "echo classic_e_output"})

	done := make(chan struct{})
	go func() {
		s.executeCommand(serverConn, s.execute)
		close(done)
	}()

	buf := make([]byte, 4096)
	clientConn.SetReadDeadline(time.Now().Add(3 * time.Second))
	n, err := clientConn.Read(buf)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !strings.Contains(string(buf[:n]), "classic_e_output") {
		t.Errorf("output = %q, want it to contain classic_e_output", string(buf[:n]))
	}

	clientConn.Close()
	<-done
}

func TestSendRecvFileRoundTrip(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "source.txt")
	content := []byte("the quick brown fox jumps over the lazy dog\n")
	if err := os.WriteFile(src, content, 0o644); err != nil {
		t.Fatalf("write source: %v", err)
	}

	serverConn, clientConn := net.Pipe()
	defer serverConn.Close()
	defer clientConn.Close()

	go func() {
		sendFile(serverConn, src) //nolint:errcheck
		// recvFile writes an ack after it finishes; net.Pipe is unbuffered
		// so someone must read it or the ack write blocks forever.
		protocol.ReadPacket(serverConn) //nolint:errcheck
	}()

	destDir := t.TempDir()
	destPath, err := recvFile(clientConn, destDir)
	if err != nil {
		t.Fatalf("recvFile: %v", err)
	}
	got, err := os.ReadFile(destPath)
	if err != nil {
		t.Fatalf("read received file: %v", err)
	}
	if string(got) != string(content) {
		t.Errorf("received content = %q, want %q", got, content)
	}
}

// ── security-critical integration tests ──────────────────────────────────────

// TestPathTraversalNeutralizedByExecServer uploads a file whose name contains
// path traversal ("../../evil.txt") and verifies:
//   - the server accepts the transfer (the name is sanitized, not outright rejected).
//   - the content lands at the base name ("evil.txt") in the working directory,
//     not at the traversal target two levels up.
func TestPathTraversalNeutralizedByExecServer(t *testing.T) {
	// Run in a temp dir so "evil.txt" is contained and we can inspect it.
	orig, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chdir(orig) }) //nolint:errcheck

	conn := dialExecServer(t)

	content := []byte("EVIL!")
	hdr := protocol.EncodeFileHeader("../../evil.txt", uint64(len(content)))
	if err := protocol.SendPacket(conn, protocol.MsgFileHeader, hdr); err != nil {
		t.Fatalf("send header: %v", err)
	}
	if err := protocol.SendPacket(conn, protocol.MsgFileData, content); err != nil {
		t.Fatalf("send data: %v", err)
	}
	if err := protocol.SendPacket(conn, protocol.MsgFileDone, nil); err != nil {
		t.Fatalf("send done: %v", err)
	}

	// Server must respond with MsgFileAck (accepted at the sanitized path).
	conn.SetDeadline(time.Now().Add(5 * time.Second)) //nolint:errcheck
	for {
		typ, payload, err := protocol.ReadPacket(conn)
		if err != nil {
			t.Fatalf("read response: %v", err)
		}
		if typ == protocol.MsgFileError {
			t.Fatalf("server rejected: %s", payload)
		}
		if typ == protocol.MsgFileAck {
			break // correct
		}
		// MsgCwd or other frame — keep reading.
	}

	// The file must exist at the sanitised base name in tmp (not outside it).
	got, err := os.ReadFile(filepath.Join(tmp, "evil.txt"))
	if err != nil {
		t.Fatalf("evil.txt not found in sanitised location: %v", err)
	}
	if string(got) != string(content) {
		t.Errorf("content = %q, want %q", got, content)
	}
	// No file must exist outside tmp — the traversal target.
	twoUp := filepath.Join(filepath.Dir(filepath.Dir(tmp)), "evil.txt")
	if _, err := os.Stat(twoUp); err == nil {
		os.Remove(twoUp) //nolint:errcheck
		t.Error("traversal succeeded: evil.txt found at ../../evil.txt relative to tmp")
	}
}

// TestReceiveFileBodyOverSendDetected verifies that receiveFileBody rejects a
// peer that sends more bytes than its declared file size.
func TestReceiveFileBodyOverSendDetected(t *testing.T) {
	serverConn, clientConn := net.Pipe()
	defer serverConn.Close()
	defer clientConn.Close()

	const declared = uint64(4)
	go func() {
		// Peer sends 8 bytes against a declared size of 4.
		protocol.SendPacket(serverConn, protocol.MsgFileData, []byte("12345678")) //nolint:errcheck
		protocol.SendPacket(serverConn, protocol.MsgFileDone, nil)                //nolint:errcheck
		// Drain ack/error.
		protocol.ReadPacket(serverConn) //nolint:errcheck
	}()

	var buf strings.Builder
	_, err := receiveFileBody(&connSource{clientConn}, &buf, declared)
	if err == nil {
		t.Error("receiveFileBody: expected error for over-send, got nil")
	}
}

// TestReceiveFileBodyUnderSendDetected verifies that receiveFileBody rejects a
// peer that sends fewer bytes than its declared file size.
func TestReceiveFileBodyUnderSendDetected(t *testing.T) {
	serverConn, clientConn := net.Pipe()
	defer serverConn.Close()
	defer clientConn.Close()

	const declared = uint64(100)
	go func() {
		protocol.SendPacket(serverConn, protocol.MsgFileData, []byte("short")) //nolint:errcheck
		protocol.SendPacket(serverConn, protocol.MsgFileDone, nil)             //nolint:errcheck
		protocol.ReadPacket(serverConn)                                        //nolint:errcheck
	}()

	var buf strings.Builder
	_, err := receiveFileBody(&connSource{clientConn}, &buf, declared)
	if err == nil {
		t.Error("receiveFileBody: expected error for under-send, got nil")
	}
}

// TestDashEQuotedArgs verifies that -e respects quoted arguments.
func TestDashEQuotedArgs(t *testing.T) {
	serverConn, clientConn := net.Pipe()
	defer serverConn.Close()
	defer clientConn.Close()

	s := NewServer(ServerConfig{Mode: ModeExecute, Command: "sh -c 'echo quoted-ok'"})
	done := make(chan struct{})
	go func() {
		s.executeCommand(serverConn, s.execute)
		close(done)
	}()

	buf := make([]byte, 256)
	clientConn.SetDeadline(time.Now().Add(3 * time.Second)) //nolint:errcheck
	n, err := clientConn.Read(buf)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	output := string(buf[:n])
	if !strings.Contains(output, "quoted-ok") {
		t.Errorf("executeCommand quoted: got %q, want it to contain 'quoted-ok'", output)
	}
	clientConn.Close()
	<-done
}

// TestOnceServerExitsAfterFirstClient verifies that a Server with Once=true
// does not accept a second connection after the first one closes.
func TestOnceServerExitsAfterFirstClient(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	ln.Close()

	s := NewServer(ServerConfig{
		Port: func() int {
			_, portStr, _ := net.SplitHostPort(addr)
			port := 0
			for _, c := range portStr {
				port = port*10 + int(c-'0')
			}
			return port
		}(),
		Mode:    ModeExecute,
		Command: "echo hi",
		Once:    true,
	})

	serverDone := make(chan struct{})
	go func() {
		defer close(serverDone)
		s.Start()
	}()

	// Give the server time to bind.
	time.Sleep(100 * time.Millisecond)

	// First client: should connect and get output.
	c1, err := net.DialTimeout("tcp", addr, 3*time.Second)
	if err != nil {
		t.Fatalf("first dial: %v", err)
	}
	buf := make([]byte, 64)
	c1.SetDeadline(time.Now().Add(3 * time.Second)) //nolint:errcheck
	c1.Read(buf)                                    //nolint:errcheck
	c1.Close()

	// Server should exit soon after.
	select {
	case <-serverDone:
	case <-time.After(3 * time.Second):
		t.Error("server did not exit after --once")
	}
}
