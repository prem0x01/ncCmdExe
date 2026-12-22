package cmd

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// These tests run the real program (this test binary, re-executed) in the ways
// people use nc, against itself and, where installed, against OpenBSD nc.

func TestMain(m *testing.M) {
	if os.Getenv("NCX_RUN_MAIN") != "" {
		os.Exit(Main())
	}
	os.Exit(m.Run())
}

type proc struct {
	*exec.Cmd
	out, err bytes.Buffer
}

func start(t *testing.T, stdin []byte, name string, args ...string) *proc {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	p := &proc{}
	if name == "ncx" {
		p.Cmd = exec.CommandContext(ctx, os.Args[0], args...)
		p.Env = append(os.Environ(), "NCX_RUN_MAIN=1")
	} else {
		p.Cmd = exec.CommandContext(ctx, name, args...)
	}
	p.Stdout, p.Stderr = &p.out, &p.err
	if stdin != nil { // nil: /dev/null, as in a cron job
		p.Stdin = bytes.NewReader(stdin)
	}
	if err := p.Start(); err != nil {
		t.Fatal(err)
	}
	return p
}

// code waits for the program and returns its exit code (-1: it had to be killed).
func (p *proc) code() int {
	err := p.Wait()
	var ee *exec.ExitError
	if err == nil {
		return 0
	} else if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	return -2
}

var portsGiven sync.Map

// freePort returns a port no other test was given: the system may hand out the
// same one again as soon as it is closed.
func freePort(t *testing.T) string {
	t.Helper()
	for {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		port := strconv.Itoa(l.Addr().(*net.TCPAddr).Port)
		l.Close()
		if _, taken := portsGiven.LoadOrStore(port, true); !taken {
			return port
		}
	}
}

// waitListening looks for the socket without connecting, since a connection
// would use up a one-shot listener.
func waitListening(t *testing.T, port string) {
	t.Helper()
	n, _ := strconv.Atoi(port)
	want := ":" + strings.ToUpper(strconv.FormatInt(int64(n), 16))
	if len(want) < 5 {
		want = ":" + strings.Repeat("0", 5-len(want)) + want[1:]
	}
	for i := 0; i < 250; i++ {
		for _, f := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
			b, _ := os.ReadFile(f)
			for _, l := range strings.Split(string(b), "\n") {
				if f := strings.Fields(l); len(f) > 3 && strings.HasSuffix(f[1], want) && f[3] == "0A" {
					return
				}
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("nothing is listening on %s", port)
}

func needProc(t *testing.T) {
	if _, err := os.Stat("/proc/net/tcp"); err != nil {
		t.Skip("needs /proc/net/tcp")
	}
}

func TestPipesLikeNetcat(t *testing.T) {
	needProc(t)
	pairs := [][2]string{{"ncx", "ncx"}}
	if help, _ := exec.Command("nc", "-h").CombinedOutput(); strings.Contains(string(help), "OpenBSD") {
		pairs = append(pairs, [2]string{"nc", "ncx"}, [2]string{"ncx", "nc"})
	} else {
		t.Log("OpenBSD nc not found: testing ncCmdExe against itself only")
	}
	file := make([]byte, 3<<20)
	rand.Read(file)
	args := func(prog string, a ...string) []string {
		if prog == "nc" {
			return append([]string{"-N"}, a...)
		}
		return a
	}

	for _, p := range pairs {
		server, client := p[0], p[1]
		for _, tc := range []struct {
			name         string
			sIn, cIn     []byte
			wantS, wantC []byte
		}{
			{"client sends a file", nil, file, file, nil},
			{"server sends a file", file, nil, nil, file},
			{"client sends an empty file", nil, []byte{}, nil, nil},
			{"both send", []byte("from server"), []byte("from client"), []byte("from client"), []byte("from server")},
		} {
			t.Run(server+" server, "+client+" client, "+tc.name, func(t *testing.T) {
				t.Parallel()
				port := freePort(t)
				s := start(t, tc.sIn, server, args(server, "-l", "127.0.0.1", port)...)
				waitListening(t, port)
				c := start(t, tc.cIn, client, args(client, "127.0.0.1", port)...)
				if code := c.code(); code != 0 {
					t.Errorf("client exit code %d: %s", code, &c.err)
				}
				if code := s.code(); code != 0 {
					t.Errorf("server exit code %d: %s", code, &s.err)
				}
				if !bytes.Equal(s.out.Bytes(), tc.wantS) {
					t.Errorf("server stdout: %d bytes, want %d unchanged", s.out.Len(), len(tc.wantS))
				}
				if !bytes.Equal(c.out.Bytes(), tc.wantC) {
					t.Errorf("client stdout: %d bytes, want %d unchanged", c.out.Len(), len(tc.wantC))
				}
			})
		}
	}
}

func TestFileOverTLSStaysClean(t *testing.T) {
	t.Parallel()
	needProc(t)
	port := freePort(t)
	s := start(t, nil, "ncx", "-l", "127.0.0.1", port, "--tls", "--psk", "k")
	waitListening(t, port)
	data := bytes.Repeat([]byte("data"), 200000)
	c := start(t, data, "ncx", "127.0.0.1", port, "--tls", "--psk", "k")
	if a, b := c.code(), s.code(); a != 0 || b != 0 || !bytes.Equal(s.out.Bytes(), data) || c.out.Len() != 0 {
		t.Errorf("exit %d/%d, server got %d bytes of %d, client stdout %q", a, b, s.out.Len(), len(data), &c.out)
	}
}

func TestExitCodes(t *testing.T) {
	port := freePort(t)
	for _, args := range [][]string{{"127.0.0.1", port}, {"127.0.0.1", "-p", port}, {"127.0.0.1", "nope"}, {"a", "1", "2"}, {"-l", port, "-p", "9"}} {
		p := start(t, nil, "ncx", args...)
		if code := p.code(); code != 1 || p.out.Len() != 0 || p.err.Len() == 0 {
			t.Errorf("%v: exit %d stdout %q stderr %q; want 1, nothing, a reason", args, code, &p.out, &p.err)
		}
	}
}

func TestKeepOpenServesSeveral(t *testing.T) {
	t.Parallel()
	needProc(t)
	port := freePort(t)
	s := start(t, nil, "ncx", "-l", "127.0.0.1", port, "--keep-open")
	waitListening(t, port)
	for _, msg := range []string{"one ", "two"} {
		if code := start(t, []byte(msg), "ncx", "127.0.0.1", port).code(); code != 0 {
			t.Fatalf("%q: exit %d", msg, code)
		}
	}
	s.Process.Signal(syscall.SIGINT)
	if code := s.code(); code != 0 || s.out.String() != "one two" {
		t.Errorf("exit %d stdout %q", code, &s.out)
	}
}

func TestCtrlCEndsARunningSession(t *testing.T) {
	t.Parallel()
	needProc(t)
	port := freePort(t)
	s := start(t, []byte("x"), "ncx", "-l", "127.0.0.1", port)
	waitListening(t, port)
	c, err := net.Dial("tcp", "127.0.0.1:"+port)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.Write([]byte("hi"))
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	c.Read(make([]byte, 1)) // the session is running
	s.Process.Signal(syscall.SIGINT)
	if code := s.code(); code != 0 {
		t.Errorf("exit %d", code)
	}
}

func TestNetcatArgs(t *testing.T) {
	reset := func() {
		listen, zeroIO, scan, portSetExplicitly, portsSetExplicitly = false, false, false, false, false
		port, bindAddr, scanPorts = 4444, "", "1-1000"
	}
	defer reset()
	reset()
	if rest, err := netcatArgs([]string{"h", "80"}); err != nil || len(rest) != 1 || rest[0] != "h" || port != 80 {
		t.Errorf("HOST PORT: %v %v port %d", rest, err, port)
	}
	reset()
	if rest, err := netcatArgs([]string{"h"}); err != nil || len(rest) != 1 || portSetExplicitly {
		t.Errorf("HOST alone must still open the guided flow: %v %v", rest, err)
	}
	reset()
	listen = true
	if _, err := netcatArgs([]string{"10.0.0.1", "80"}); err != nil || port != 80 || bindAddr != "10.0.0.1" {
		t.Errorf("-l ADDRESS PORT: %v port %d bind %q", err, port, bindAddr)
	}
	reset()
	zeroIO = true
	if _, err := netcatArgs([]string{"h", "20-30"}); err != nil || scanPorts != "20-30" {
		t.Errorf("-z HOST RANGE: %v ports %q", err, scanPorts)
	}
}
