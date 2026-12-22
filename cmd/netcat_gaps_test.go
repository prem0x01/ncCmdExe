package cmd

import (
	"bytes"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func hasNC() bool {
	help, _ := exec.Command("nc", "-h").CombinedOutput()
	return strings.Contains(string(help), "OpenBSD")
}

// held is a stdin that stays open after its text, like a quiet keyboard.
func startHeld(t *testing.T, text string, name string, args ...string) *proc {
	t.Helper()
	p := &proc{}
	p.Cmd = exec.Command(name, args...)
	if name == "ncx" {
		p.Cmd = exec.Command(os.Args[0], args...)
		p.Env = append(os.Environ(), "NCX_RUN_MAIN=1")
	}
	p.Stdout, p.Stderr = &p.out, &p.err
	in, err := p.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Process.Kill() })
	io.WriteString(in, text)
	return p
}

func waitUDP(t *testing.T, port string) {
	t.Helper()
	for i := 0; i < 250; i++ {
		pc, err := net.ListenPacket("udp", "127.0.0.1:"+port)
		if err != nil {
			return // taken: the listener is up
		}
		pc.Close()
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("no UDP listener")
}

func TestUDPListenerReplies(t *testing.T) {
	t.Parallel()
	port := freePort(t)
	s := startHeld(t, "reply", "ncx", "-u", "-l", "127.0.0.1", port, "-w", "2")
	waitUDP(t, port)
	c, err := net.Dial("udp", "127.0.0.1:"+port)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.Write([]byte("question"))
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	b := make([]byte, 100)
	if n, err := c.Read(b); err != nil || string(b[:n]) != "reply" {
		t.Fatalf("reply = %q, %v", b[:n], err)
	}
	stranger, err := net.Dial("udp", "127.0.0.1:"+port)
	if err != nil {
		t.Fatal(err)
	}
	defer stranger.Close()
	stranger.Write([]byte("INTRUDER"))
	stranger.Write([]byte("INTRUDER"))
	c.Write([]byte(" more"))
	if code := s.code(); code != 0 { // ends by itself through -w
		t.Errorf("exit %d", code)
	}
	if s.out.String() != "question more" {
		t.Errorf("stdout = %q", &s.out)
	}
	if n := strings.Count(s.err.String(), "ignoring"); n != 1 {
		t.Errorf("stranger mentioned %d times, want once:\n%s", n, &s.err)
	}
}

func TestUDPWithNetcat(t *testing.T) {
	if !hasNC() {
		t.Skip("needs OpenBSD nc")
	}
	for _, p := range [][2]string{{"ncx", "nc"}, {"nc", "ncx"}, {"ncx", "ncx"}} {
		t.Run(p[0]+" server, "+p[1]+" client", func(t *testing.T) {
			t.Parallel()
			port := freePort(t)
			s := startHeld(t, "from server", p[0], "-u", "-l", "-w", "2", "127.0.0.1", port)
			waitUDP(t, port)
			c := startHeld(t, "from client", p[1], "-u", "-w", "2", "127.0.0.1", port)
			c.code()
			s.code()
			if s.out.String() != "from client" || c.out.String() != "from server" {
				t.Errorf("server got %q, client got %q\n%s%s", &s.out, &c.out, &s.err, &c.err)
			}
		})
	}
}

func TestUDPKeepOpenReceivesFromEveryone(t *testing.T) {
	t.Parallel()
	port := freePort(t)
	s := start(t, nil, "ncx", "-u", "-l", "127.0.0.1", port, "--keep-open")
	waitUDP(t, port)
	for _, m := range []string{"a", "b"} {
		c, err := net.Dial("udp", "127.0.0.1:"+port)
		if err != nil {
			t.Fatal(err)
		}
		c.Write([]byte(m))
		c.Close()
	}
	time.Sleep(300 * time.Millisecond)
	s.Process.Signal(syscall.SIGINT)
	if code := s.code(); code != 0 || s.out.String() != "ab" {
		t.Errorf("exit %d, stdout %q", code, &s.out)
	}
}

func TestLargeUDPInputIsNotLost(t *testing.T) {
	t.Parallel()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	_, port, _ := net.SplitHostPort(pc.LocalAddr().String())
	data := bytes.Repeat([]byte("0123456789"), 7000)
	start(t, data, "ncx", "-u", "-w", "1", "127.0.0.1", port)
	var got []byte
	buf := make([]byte, 65536)
	pc.SetReadDeadline(time.Now().Add(3 * time.Second))
	for len(got) < len(data) {
		n, _, err := pc.ReadFrom(buf)
		if err != nil {
			t.Fatalf("got %d of %d bytes: %v", len(got), len(data), err)
		}
		got = append(got, buf[:n]...)
	}
	if !bytes.Equal(got, data) {
		t.Error("data differs")
	}
}

func TestIdleTimeout(t *testing.T) {
	needProc(t)
	t.Parallel()
	port := freePort(t)
	s := startHeld(t, "", "ncx", "-l", "127.0.0.1", port, "-w", "1")
	waitListening(t, port)
	c, err := net.Dial("tcp", "127.0.0.1:"+port)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	begin := time.Now()
	for i := 0; i < 5; i++ { // traffic keeps it alive past one second
		c.Write([]byte("x"))
		time.Sleep(400 * time.Millisecond)
	}
	code := s.code()
	if took := time.Since(begin); code != 0 || s.out.String() != "xxxxx" || took < 2*time.Second || took > 5*time.Second {
		t.Errorf("exit %d after %s, stdout %q", code, took, &s.out)
	}
}

func TestIPFamilies(t *testing.T) {
	needProc(t)
	t.Parallel()
	port := freePort(t)
	s := start(t, nil, "ncx", "-4", "-l", port)
	waitListening(t, port)
	if code := start(t, nil, "ncx", "-6", "::1", port).code(); code != 1 {
		t.Errorf("IPv6 client reached an IPv4-only listener: exit %d", code)
	}
	if code := start(t, nil, "ncx", "-6", "127.0.0.1", port).code(); code != 1 {
		t.Errorf("-6 connected to an IPv4 address: exit %d", code)
	}
	if code := start(t, []byte("hi"), "ncx", "-4", "localhost", port).code(); code != 0 || s.code() != 0 || s.out.String() != "hi" {
		t.Errorf("exit %d, stdout %q", code, &s.out)
	}

	if l, err := net.Listen("tcp6", "[::1]:0"); err != nil {
		t.Log("no IPv6 here")
	} else {
		l.Close()
		port := freePort(t)
		s := start(t, nil, "ncx", "-6", "-l", port)
		waitListening(t, port)
		if code := start(t, nil, "ncx", "127.0.0.1", port).code(); code != 1 {
			t.Errorf("IPv4 client reached an IPv6-only listener: exit %d", code)
		}
		if code := start(t, []byte("hi"), "ncx", "-6", "::1", port).code(); code != 0 || s.code() != 0 || s.out.String() != "hi" {
			t.Errorf("exit %d, stdout %q", code, &s.out)
		}
	}
}

func waitFile(t *testing.T, path string) {
	t.Helper()
	for i := 0; i < 250; i++ {
		if _, err := os.Stat(path); err == nil {
			time.Sleep(20 * time.Millisecond)
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("%s never appeared", path)
}

func TestUnixSockets(t *testing.T) {
	pairs := [][2]string{{"ncx", "ncx"}}
	if hasNC() {
		pairs = append(pairs, [2]string{"ncx", "nc"}, [2]string{"nc", "ncx"})
	}
	data := bytes.Repeat([]byte("data"), 200000)
	for _, p := range pairs {
		t.Run(p[0]+" server, "+p[1]+" client", func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "s")
			s := start(t, nil, p[0], "-l", "-U", path)
			waitFile(t, path)
			c := start(t, data, p[1], "-N", "-U", path)
			if a, b := c.code(), s.code(); a != 0 || b != 0 || !bytes.Equal(s.out.Bytes(), data) {
				t.Errorf("exit %d/%d, got %d bytes of %d\n%s%s", a, b, s.out.Len(), len(data), &s.err, &c.err)
			}
		})
	}
}

func TestUnixSocketShellIsPrivate(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "s")
	s := start(t, nil, "ncx", "-l", "-U", path, "-e", "echo ran", "--once")
	waitFile(t, path)
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, %v; want 0600", fi.Mode(), err)
	}
	c := start(t, nil, "ncx", "-U", path)
	if a, b := c.code(), s.code(); a != 0 || b != 0 || !strings.Contains(c.out.String(), "ran") {
		t.Errorf("exit %d/%d, stdout %q", a, b, &c.out)
	}
}

func TestConflictingFlagsAreRefused(t *testing.T) {
	for _, a := range []string{
		"-4 -6 h 1", "-U", "-U a b", "-U -u p", "-U -4 p", "-x p -l 1", "-x p -u h 1", "-x p -X 4 h 1", "-w 0 h 1", "-w 1 -l -s 1", "-6 -S --range 1.1.1.1-1.1.1.2",
		"-S -u -V 127.0.0.1", "-l --stream --remember-screen",
	} {
		p := start(t, nil, "ncx", strings.Fields(a)...)
		if code := p.code(); code != 1 || !strings.HasPrefix(p.err.String(), "Error: ") {
			t.Errorf("%s: exit %d, %q", a, code, &p.err)
		}
	}
}

func TestExecuteEndsWithTheCommand(t *testing.T) {
	needProc(t)
	t.Parallel()
	port := freePort(t)
	s := start(t, nil, "ncx", "-l", port, "-e", "head -n1", "--once")
	waitListening(t, port)
	c := startHeld(t, "first\nsecond\n", "ncx", "127.0.0.1", port) // never hangs up
	if code := s.code(); code != 0 {
		t.Errorf("server exit %d: %s", code, &s.err)
	}
	c.Process.Signal(syscall.SIGINT)
	c.Wait()
	if c.out.String() != "first\n" {
		t.Errorf("client stdout %q", &c.out)
	}
}

func TestUDPPortCheck(t *testing.T) {
	t.Parallel()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	go func() {
		b := make([]byte, 100)
		for {
			_, from, err := pc.ReadFrom(b)
			if err != nil {
				return
			}
			pc.WriteTo([]byte("hi"), from)
		}
	}()
	silent, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer silent.Close()
	_, open, _ := net.SplitHostPort(pc.LocalAddr().String())
	_, quiet, _ := net.SplitHostPort(silent.LocalAddr().String())

	p := start(t, nil, "ncx", "-z", "-u", "-w", "1", "127.0.0.1", open)
	if code := p.code(); code != 0 || p.out.String() != "127.0.0.1 "+open+" open\n" {
		t.Errorf("open: exit %d, %q", code, &p.out)
	}
	p = start(t, nil, "ncx", "-z", "-u", "-w", "1", "127.0.0.1", quiet)
	if code := p.code(); code != 1 || p.out.Len() != 0 || !strings.Contains(p.err.String(), "no reply on UDP "+quiet) {
		t.Errorf("silent: exit %d, %q, %q", code, &p.out, &p.err)
	}
}
