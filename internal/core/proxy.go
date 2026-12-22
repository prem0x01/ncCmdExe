package core

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"
)

// contextDialer is what *net.Dialer and proxyDialer have in common.
type contextDialer interface {
	DialContext(ctx context.Context, network, addr string) (net.Conn, error)
}

// Proxy protocols, named as in nc -X.
const (
	ProxySOCKS5  = "5"
	ProxyConnect = "connect"
)

// Proxy is an outgoing proxy without authentication. The zero value is none.
type Proxy struct {
	Proto string // ProxySOCKS5 or ProxyConnect
	Addr  string // host:port
}

// ParseProxy reads nc's -X protocol and -x address[:port].
func ParseProxy(proto, addr string) (Proxy, error) {
	port := "1080"
	switch proto {
	case ProxySOCKS5:
	case ProxyConnect:
		port = "3128"
	default:
		return Proxy{}, fmt.Errorf("proxy protocol %q: want 5 (SOCKS5) or connect (HTTP)", proto)
	}
	host := addr
	if h, p, err := net.SplitHostPort(addr); err == nil {
		if _, err := validPort(p); err != nil {
			return Proxy{}, fmt.Errorf("proxy %q: %w", addr, err)
		}
		host, port = h, p
	}
	host = strings.Trim(host, "[]")
	if host == "" || strings.ContainsAny(host, "/@ ") {
		return Proxy{}, fmt.Errorf("proxy %q: want address[:port]", addr)
	}
	return Proxy{Proto: proto, Addr: net.JoinHostPort(host, port)}, nil
}

// proxyDialer connects through a proxy. The target name is resolved by the
// proxy, not here, so it does not leak to the local DNS server.
type proxyDialer struct {
	proxy Proxy
	d     *net.Dialer
}

func (p *proxyDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	conn, err := p.d.DialContext(ctx, network, p.proxy.Addr)
	if err != nil {
		return nil, fmt.Errorf("proxy: %w", err)
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	if p.d.Timeout > 0 {
		conn.SetDeadline(time.Now().Add(p.d.Timeout)) //nolint:errcheck
	}
	if p.proxy.Proto == ProxyConnect {
		err = httpConnect(conn, addr)
	} else {
		err = socks5Connect(conn, addr)
	}
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("proxy %s: %w", p.proxy.Addr, err)
	}
	conn.SetDeadline(time.Time{}) //nolint:errcheck
	return conn, nil
}

// httpConnect asks an HTTP proxy for a tunnel to addr.
func httpConnect(conn net.Conn, addr string) error {
	if strings.ContainsAny(addr, "\r\n ") {
		return errors.New("invalid target address")
	}
	if _, err := fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", addr, addr); err != nil {
		return err
	}
	// One byte at a time: what follows the header belongs to the session.
	var head []byte
	for b := make([]byte, 1); !strings.HasSuffix(string(head), "\r\n\r\n"); head = append(head, b[0]) {
		if len(head) > 16*1024 {
			return errors.New("reply header is too long")
		}
		if _, err := io.ReadFull(conn, b); err != nil {
			return fmt.Errorf("no answer to CONNECT: %w", err)
		}
	}
	line, _, _ := strings.Cut(string(head), "\r\n")
	f := strings.Fields(line)
	if len(f) < 2 || !strings.HasPrefix(f[0], "HTTP/") {
		return fmt.Errorf("not an HTTP proxy: answered %q", line)
	}
	if len(f[1]) != 3 || f[1][0] != '2' {
		return fmt.Errorf("refused: %q", line)
	}
	return nil
}

var socksErrors = map[byte]string{
	1: "general failure", 2: "not allowed by its rules", 3: "network unreachable", 4: "host unreachable",
	5: "connection refused", 6: "timed out", 7: "command not supported", 8: "address type not supported",
}

// socks5Connect asks a SOCKS5 proxy for a connection to addr (RFC 1928).
func socks5Connect(conn net.Conn, addr string) error {
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	port, err := strconv.ParseUint(portStr, 10, 16)
	if err != nil {
		return err
	}
	if _, err := conn.Write([]byte{5, 1, 0}); err != nil { // one method: no authentication
		return err
	}
	var hello [2]byte
	if _, err := io.ReadFull(conn, hello[:]); err != nil {
		return fmt.Errorf("no answer: %w", err)
	}
	if hello[0] != 5 {
		return errors.New("not a SOCKS5 proxy")
	}
	if hello[1] != 0 {
		return errors.New("it requires a login, which is not supported")
	}

	req := []byte{5, 1, 0}
	if ip := net.ParseIP(host); ip == nil {
		if len(host) > 255 {
			return errors.New("host name is too long")
		}
		req = append(append(req, 3, byte(len(host))), host...)
	} else if v4 := ip.To4(); v4 != nil {
		req = append(append(req, 1), v4...)
	} else {
		req = append(append(req, 4), ip...)
	}
	if _, err := conn.Write(append(req, byte(port>>8), byte(port))); err != nil {
		return err
	}

	var rep [4]byte
	if _, err := io.ReadFull(conn, rep[:]); err != nil {
		return fmt.Errorf("no answer: %w", err)
	}
	if rep[1] != 0 {
		if msg := socksErrors[rep[1]]; msg != "" {
			return errors.New(msg)
		}
		return fmt.Errorf("error %d", rep[1])
	}
	// The address it connected from; not needed, but it must be read.
	size := 0
	switch rep[3] {
	case 1:
		size = 4
	case 4:
		size = 16
	case 3:
		var l [1]byte
		if _, err := io.ReadFull(conn, l[:]); err != nil {
			return err
		}
		size = int(l[0])
	default:
		return errors.New("malformed reply")
	}
	_, err = io.ReadFull(conn, make([]byte, size+2))
	return err
}
