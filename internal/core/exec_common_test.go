package core

import (
	"bytes"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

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
			got, err := receiveFileBody(a, &buf, tc.size)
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
