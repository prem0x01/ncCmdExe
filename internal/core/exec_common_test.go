package core

import (
	"bytes"
	"context"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/prem0x01/ncCmdExe/internal/protocol"
)

func TestParseCDNotACdCommand(t *testing.T) {
	if _, ok := parseCD("ls -la", "/tmp"); ok {
		t.Fatal("expected ok=false for a non-cd command")
	}
	if _, ok := parseCD("cdthing", "/tmp"); ok {
		t.Fatal("expected ok=false for a command merely prefixed with cd")
	}
}

func TestParseCDBareGoesHome(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home directory available")
	}
	for _, cmd := range []string{"cd", "cd ", "cd ~"} {
		dir, ok := parseCD(cmd, "/tmp")
		if !ok {
			t.Fatalf("parseCD(%q): expected ok=true", cmd)
		}
		if dir != home {
			t.Errorf("parseCD(%q) = %q, want %q", cmd, dir, home)
		}
	}
}

func TestParseCDRelative(t *testing.T) {
	dir, ok := parseCD("cd sub/dir", "/tmp/base")
	if !ok {
		t.Fatal("expected ok=true")
	}
	want := filepath.Clean("/tmp/base/sub/dir")
	if dir != want {
		t.Errorf("parseCD relative = %q, want %q", dir, want)
	}
}

func TestParseCDAbsolute(t *testing.T) {
	dir, ok := parseCD("cd /etc/nginx", "/tmp/base")
	if !ok {
		t.Fatal("expected ok=true")
	}
	if dir != "/etc/nginx" {
		t.Errorf("parseCD absolute = %q, want /etc/nginx", dir)
	}
}

func TestParseCDHomeExpansion(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home directory available")
	}
	dir, ok := parseCD("cd ~/projects", "/tmp")
	if !ok {
		t.Fatal("expected ok=true")
	}
	want := filepath.Clean(filepath.Join(home, "projects"))
	if dir != want {
		t.Errorf("parseCD(~/projects) = %q, want %q", dir, want)
	}
}

func TestParseCDDotDot(t *testing.T) {
	dir, ok := parseCD("cd ..", "/tmp/base/sub")
	if !ok {
		t.Fatal("expected ok=true")
	}
	if dir != filepath.Clean("/tmp/base") {
		t.Errorf("parseCD('cd ..') = %q, want /tmp/base", dir)
	}
}

func TestEnvWithCwdSetsPWD(t *testing.T) {
	env := envWithCwd("/some/dir")
	found := false
	for _, e := range env {
		if e == "PWD=/some/dir" {
			found = true
		}
	}
	if !found {
		t.Errorf("envWithCwd did not set PWD=/some/dir, got %v", env)
	}
}

func TestSafeDestPath(t *testing.T) {
	dir := filepath.Join("some", "dir")
	good := map[string]string{
		"a.txt":              filepath.Join(dir, "a.txt"),
		"../../etc/passwd":   filepath.Join(dir, "passwd"),
		"/etc/cron.d/x":      filepath.Join(dir, "x"),
		`..\..\win\evil.dll`: filepath.Join(dir, "evil.dll"),
		"sub/dir/f.bin":      filepath.Join(dir, "f.bin"),
	}
	for in, want := range good {
		got, err := safeDestPath(dir, in)
		if err != nil || got != want {
			t.Errorf("safeDestPath(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", ".", "..", "a/..", "a/", "x\x00y"} {
		if got, err := safeDestPath(dir, in); err == nil {
			t.Errorf("safeDestPath(%q) = %q; want error", in, got)
		}
	}
}

func TestReceiveFileBody(t *testing.T) {
	cases := []struct {
		name    string
		size    uint64
		chunks  []int
		wantErr bool
		want    int
	}{
		{"exact", 10, []int{4, 6}, false, 10},
		{"empty", 0, nil, false, 0},
		{"overrun", 10, []int{6, 6}, true, 6},
		{"overrun single chunk", 3, []int{100}, true, 0},
		{"short", 10, []int{4}, true, 4},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a, b := net.Pipe()
			defer a.Close()
			defer b.Close()
			go func() {
				for _, n := range tc.chunks {
					protocol.SendPacket(b, protocol.MsgFileData, make([]byte, n)) //nolint:errcheck
				}
				protocol.SendPacket(b, protocol.MsgFileDone, nil)     //nolint:errcheck
				protocol.SendPacket(b, protocol.MsgCmdInterrupt, nil) //nolint:errcheck
			}()
			var buf bytes.Buffer
			got, err := receiveFileBody(&connSource{a}, &buf, tc.size)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
			if int(got) != tc.want || buf.Len() != tc.want {
				t.Fatalf("wrote %d (returned %d), want %d", buf.Len(), got, tc.want)
			}
			// The stream must still be framed: next packet is the sentinel.
			if typ, _, err := protocol.ReadPacket(a); err != nil || typ != protocol.MsgCmdInterrupt {
				t.Fatalf("stream desynced: typ=%d err=%v", typ, err)
			}
		})
	}
}

func TestSplitArgs(t *testing.T) {
	cases := []struct {
		in   string
		want []string
		err  bool
	}{
		{"echo hello", []string{"echo", "hello"}, false},
		{`echo "hello world"`, []string{"echo", "hello world"}, false},
		{`sh -c 'echo hi'`, []string{"sh", "-c", "echo hi"}, false},
		{`cmd "a\"b"`, []string{"cmd", `a"b`}, false},
		{`cmd "a\\b"`, []string{"cmd", `a\b`}, false},
		{"  spaces  ", []string{"spaces"}, false},
		{"", nil, false},
		{"unclosed '", nil, true},
		{`unclosed "`, nil, true},
	}
	for _, tc := range cases {
		got, err := splitArgs(tc.in)
		if tc.err {
			if err == nil {
				t.Errorf("splitArgs(%q): want error, got %v", tc.in, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("splitArgs(%q): unexpected error: %v", tc.in, err)
			continue
		}
		if len(got) != len(tc.want) {
			t.Errorf("splitArgs(%q) = %v, want %v", tc.in, got, tc.want)
			continue
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Errorf("splitArgs(%q)[%d] = %q, want %q", tc.in, i, got[i], tc.want[i])
			}
		}
	}
}

func TestSplitArgsEmptyQuotedArgs(t *testing.T) {
	cases := map[string][]string{
		`sh -c ""`:    {"sh", "-c", ""},
		`a '' b`:      {"a", "", "b"},
		`a ""x`:       {"a", "x"},
		`   `:         nil,
		``:            nil,
		`x "a b" 'c'`: {"x", "a b", "c"},
	}
	for in, want := range cases {
		got, err := splitArgs(in)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("splitArgs(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
}

func TestRunCommandEmptyReportsEmpty(t *testing.T) {
	if out := string(runCommand("   ")); !strings.Contains(out, "empty command") || strings.Contains(out, "<nil>") {
		t.Fatalf("unexpected output %q", out)
	}
}

func TestAdmitFileLimits(t *testing.T) {
	t.Cleanup(func() { SetMaxFileSize(DefaultMaxFileSize) })
	dir := t.TempDir()

	SetMaxFileSize(100)
	if err := admitFile(dir, 100); err != nil {
		t.Errorf("size at the limit rejected: %v", err)
	}
	if err := admitFile(dir, 101); err == nil {
		t.Error("size over the limit accepted")
	}
	SetMaxFileSize(0)
	if err := admitFile(dir, 1<<62); err == nil || !strings.Contains(err.Error(), "free disk space") {
		t.Errorf("absurd size on unlimited config: err = %v, want free-disk error", err)
	}
	if _, err := incomingPath(dir, "../x", 1); err != nil {
		t.Errorf("traversal name should be reduced, not rejected: %v", err)
	}
	if _, err := incomingPath(dir, "ok.bin", 1<<62); err == nil {
		t.Error("incomingPath accepted an unfittable size")
	}
}

func TestRecvFileRejectsOversizeAndStaysInSync(t *testing.T) {
	t.Cleanup(func() { SetMaxFileSize(DefaultMaxFileSize) })
	SetMaxFileSize(10)
	dir := t.TempDir()
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	go func() {
		protocol.SendPacket(b, protocol.MsgFileHeader, protocol.EncodeFileHeader("big.bin", 1000)) //nolint:errcheck
		protocol.SendPacket(b, protocol.MsgFileData, make([]byte, 1000))                           //nolint:errcheck
		protocol.SendPacket(b, protocol.MsgFileDone, nil)                                          //nolint:errcheck
		protocol.SendPacket(b, protocol.MsgCmdInterrupt, nil)                                      //nolint:errcheck
	}()
	if _, err := recvFile(a, dir); err == nil || !strings.Contains(err.Error(), "--max-file-size") {
		t.Fatalf("err = %v, want max-file-size rejection", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "big.bin")); err == nil {
		t.Fatal("rejected file was created")
	}
	if typ, _, err := protocol.ReadPacket(a); err != nil || typ != protocol.MsgCmdInterrupt {
		t.Fatalf("stream desynced: typ=%d err=%v", typ, err)
	}
}

func TestDialWithRetry(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close() // nothing listening: first dial is refused

	// Bring the listener back after the first failure; the retry must connect.
	var retries int
	go func() {
		time.Sleep(300 * time.Millisecond)
		l2, err := net.Listen("tcp", addr)
		if err != nil {
			return
		}
		defer l2.Close()
		c, _ := l2.Accept()
		if c != nil {
			c.Close()
		}
		time.Sleep(200 * time.Millisecond)
	}()
	conn, err := dialWithRetry(context.Background(), &net.Dialer{Timeout: time.Second}, "tcp", addr, 3,
		func(int, time.Duration, error) { retries++ })
	if err != nil {
		t.Fatalf("dialWithRetry: %v", err)
	}
	conn.Close()
	if retries == 0 {
		t.Error("expected at least one retry notification")
	}
}

func TestDialWithRetryGivesUp(t *testing.T) {
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := ln.Addr().String()
	ln.Close()
	calls := 0
	_, err := dialWithRetry(context.Background(), &net.Dialer{Timeout: time.Second}, "tcp", addr, 0, func(int, time.Duration, error) { calls++ })
	if err == nil || calls != 0 {
		t.Fatalf("err=%v calls=%d, want an immediate error with no retries", err, calls)
	}
}

func TestDialWithRetryStopsOnCancel(t *testing.T) {
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := ln.Addr().String()
	ln.Close()
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(200 * time.Millisecond); cancel() }()
	start := time.Now()
	_, err := dialWithRetry(ctx, &net.Dialer{Timeout: time.Second}, "tcp", addr, 10, nil)
	if err == nil || time.Since(start) > 3*time.Second {
		t.Fatalf("err=%v after %v, want a quick stop on cancel", err, time.Since(start))
	}
}

// TestAdmitFileRejectsOversized verifies admitFile rejects files above the limit.
func TestAdmitFileRejectsOversized(t *testing.T) {
	orig := maxFileSize.Load()
	SetMaxFileSize(100)
	t.Cleanup(func() { SetMaxFileSize(orig) })

	if err := admitFile(t.TempDir(), 101); err == nil {
		t.Error("admitFile: expected error for oversized file")
	}
	if err := admitFile(t.TempDir(), 100); err != nil {
		t.Errorf("admitFile: unexpected error at exact limit: %v", err)
	}
}

// TestAdmitFileAllowsUnlimited verifies that limit=0 means no size cap.
// Uses a small size so the disk-space check also passes.
func TestAdmitFileAllowsUnlimited(t *testing.T) {
	SetMaxFileSize(0)
	t.Cleanup(func() { SetMaxFileSize(DefaultMaxFileSize) })

	if err := admitFile(t.TempDir(), 1024); err != nil {
		t.Errorf("admitFile with no limit: unexpected error: %v", err)
	}
}

// ── receiveUpload error paths ─────────────────────────────────────────────────

// TestReceiveUploadRejectsOversizedFile verifies that receiveUpload drains all
// frames and sends MsgFileError when incomingPath rejects the file (size > cap).
func TestReceiveUploadRejectsOversizedFile(t *testing.T) {
	SetMaxFileSize(10)
	t.Cleanup(func() { SetMaxFileSize(DefaultMaxFileSize) })

	conn, remote := net.Pipe()
	defer conn.Close()

	ch1 := make(chan pkt, 4)
	src := &chanPacketSource{ch: ch1}
	// Put a FileDone so the drain loop exits.
	ch1 <- pkt{typ: protocol.MsgFileDone}

	errCh := make(chan []byte, 1)
	go func() {
		// Server side reads the error packet.
		msgType, payload, _ := protocol.ReadPacket(remote)
		if msgType == protocol.MsgFileError {
			errCh <- payload
		} else {
			errCh <- nil
		}
		remote.Close()
	}()

	receiveUpload(conn, "big.bin", 1<<20 /* 1 MiB > 10-byte cap */, src)

	select {
	case msg := <-errCh:
		if msg == nil {
			t.Error("expected MsgFileError, got different type")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timeout waiting for MsgFileError")
	}
}

// TestReceiveUploadHappyPath verifies that receiveUpload writes the file and
// sends MsgFileAck on success.
func TestReceiveUploadHappyPath(t *testing.T) {
	payload := []byte("test upload content\n")

	conn, remote := net.Pipe()
	defer conn.Close()

	ch2 := make(chan pkt, 4)
	src := &chanPacketSource{ch: ch2}
	ch2 <- pkt{typ: protocol.MsgFileData, payload: payload}
	ch2 <- pkt{typ: protocol.MsgFileDone}

	ackCh := make(chan bool, 1)
	go func() {
		msgType, _, _ := protocol.ReadPacket(remote)
		ackCh <- (msgType == protocol.MsgFileAck)
		remote.Close()
	}()

	origDir, _ := os.Getwd()
	destDir := t.TempDir()
	os.Chdir(destDir)                       //nolint:errcheck
	t.Cleanup(func() { os.Chdir(origDir) }) //nolint:errcheck

	receiveUpload(conn, "ok.txt", uint64(len(payload)), src)

	select {
	case ok := <-ackCh:
		if !ok {
			t.Error("expected MsgFileAck, got different type")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timeout waiting for MsgFileAck")
	}

	got, err := os.ReadFile(filepath.Join(destDir, "ok.txt"))
	if err != nil {
		t.Fatalf("read saved file: %v", err)
	}
	if string(got) != string(payload) {
		t.Errorf("content = %q, want %q", got, payload)
	}
}
