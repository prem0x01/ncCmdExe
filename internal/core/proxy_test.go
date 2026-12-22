package core

import (
	"bufio"
	"context"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func TestParseProxy(t *testing.T) {
	for _, tc := range []struct{ proto, in, want string }{
		{"5", "localhost", "localhost:1080"}, {"5", "10.0.0.1:9050", "10.0.0.1:9050"},
		{"connect", "proxy", "proxy:3128"}, {"5", "[::1]:1", "[::1]:1"}, {"5", "::1", "[::1]:1080"},
	} {
		if p, err := ParseProxy(tc.proto, tc.in); err != nil || p.Addr != tc.want {
			t.Errorf("ParseProxy(%q, %q) = %q, %v", tc.proto, tc.in, p.Addr, err)
		}
	}
	for _, tc := range [][2]string{{"4", "h:1"}, {"5", "h:0"}, {"5", ":80"}, {"5", "http://h:80"}, {"5", "u:p@h:80"}} {
		if p, err := ParseProxy(tc[0], tc[1]); err == nil {
			t.Errorf("ParseProxy(%q, %q) = %v, want an error", tc[0], tc[1], p)
		}
	}
}

// fakeProxy answers one connection with script and returns its address.
func fakeProxy(t *testing.T, script func(c net.Conn, r *bufio.Reader)) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		script(c, bufio.NewReader(c))
	}()
	return l.Addr().String()
}

func dialVia(proto, proxy, target string) (string, error) {
	d := &proxyDialer{proxy: Proxy{Proto: proto, Addr: proxy}, d: &net.Dialer{Timeout: 500 * time.Millisecond}}
	c, err := d.DialContext(context.Background(), "tcp", target)
	if err != nil {
		return "", err
	}
	defer c.Close()
	b, _ := io.ReadAll(c)
	return string(b), nil
}

func TestSOCKS5(t *testing.T) {
	reply := func(code byte, bound ...byte) func(net.Conn, *bufio.Reader) {
		return func(c net.Conn, r *bufio.Reader) {
			io.ReadFull(r, make([]byte, 3))
			c.Write([]byte{5, 0})
			want := "\x05\x01\x00\x03\x0bexample.com\x00\x50" // the name, unresolved
			got := make([]byte, len(want))
			io.ReadFull(r, got)
			if string(got) != want {
				t.Errorf("request = %q", got)
			}
			// The session's first bytes arrive together with the reply.
			c.Write(append(append([]byte{5, code, 0}, bound...), "hello"...))
		}
	}
	for name, bound := range map[string][]byte{
		"ipv4": {1, 1, 2, 3, 4, 0, 9}, "ipv6": append([]byte{4}, make([]byte, 18)...), "name": {3, 2, 'a', 'b', 0, 9},
	} {
		if got, err := dialVia("5", fakeProxy(t, reply(0, bound...)), "example.com:80"); err != nil || got != "hello" {
			t.Errorf("%s: %q, %v", name, got, err)
		}
	}
	if _, err := dialVia("5", fakeProxy(t, reply(5, 1, 0, 0, 0, 0, 0, 0)), "example.com:80"); err == nil || !strings.Contains(err.Error(), "connection refused") {
		t.Errorf("refusal: %v", err)
	}
	login := func(c net.Conn, r *bufio.Reader) { io.ReadFull(r, make([]byte, 3)); c.Write([]byte{5, 0xff}) }
	if _, err := dialVia("5", fakeProxy(t, login), "h:80"); err == nil || !strings.Contains(err.Error(), "login") {
		t.Errorf("login needed: %v", err)
	}
}

func TestHTTPConnect(t *testing.T) {
	answer := func(s string) func(net.Conn, *bufio.Reader) {
		return func(c net.Conn, r *bufio.Reader) {
			if line, _ := r.ReadString('\n'); line != "CONNECT example.com:443 HTTP/1.1\r\n" {
				t.Errorf("request = %q", line)
			}
			for l, err := "", error(nil); l != "\r\n" && err == nil; l, err = r.ReadString('\n') {
			}
			c.Write([]byte(s))
		}
	}
	got, err := dialVia("connect", fakeProxy(t, answer("HTTP/1.1 200 OK\r\nX: y\r\n\r\nhello")), "example.com:443")
	if err != nil || got != "hello" {
		t.Errorf("%q, %v", got, err)
	}
	for _, bad := range []string{"HTTP/1.1 407 Login\r\n\r\n", "\x1b[2J garbage\r\n\r\n", strings.Repeat("x", 20000)} {
		if _, err := dialVia("connect", fakeProxy(t, answer(bad)), "example.com:443"); err == nil || strings.Contains(err.Error(), "\x1b") {
			t.Errorf("answer %.20q: %v; want an error without raw escape codes", bad, err)
		}
	}
}

func TestSilentProxyTimesOut(t *testing.T) {
	for _, proto := range []string{ProxySOCKS5, ProxyConnect} {
		addr := fakeProxy(t, func(c net.Conn, r *bufio.Reader) { io.Copy(io.Discard, r) })
		within(t, proto, func() {
			if _, err := dialVia(proto, addr, "h:80"); err == nil {
				t.Error("connected through a proxy that never answered")
			}
		})
	}
}
