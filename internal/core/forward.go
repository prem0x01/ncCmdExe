package core

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ForwardConfig describes a TCP port forward: every connection accepted on
// Listen is relayed to Target.
type ForwardConfig struct {
	Listen      string        // host:port to listen on
	Target      string        // host:port to connect to
	DialTimeout time.Duration // per-connection dial timeout (default 10s)
	Family      string        // "4" or "6": only that IP version
	MaxConns    int           // concurrent connections (0 = unlimited)
	Logf        func(format string, args ...any)
}

// ParseForward parses "[bind:]lport:host:port" (the ssh -L form). The listener
// binds to bind, or to loopback when it is omitted. Use defaultBind to let
// --bind override that default. IPv6 hosts must be bracketed: [::1].
func ParseForward(spec, defaultBind string) (ForwardConfig, error) {
	parts, err := splitColon(spec)
	if err != nil {
		return ForwardConfig{}, err
	}
	bind := defaultBind
	if bind == "" {
		bind = "127.0.0.1"
	}
	switch len(parts) {
	case 3:
	case 4:
		bind = strings.Trim(parts[0], "[]")
		parts = parts[1:]
	default:
		return ForwardConfig{}, fmt.Errorf("forward %q: want [bind:]port:host:port", spec)
	}
	lport, err := validPort(parts[0])
	if err != nil {
		return ForwardConfig{}, fmt.Errorf("forward %q: listen %w", spec, err)
	}
	rport, err := validPort(parts[2])
	if err != nil {
		return ForwardConfig{}, fmt.Errorf("forward %q: target %w", spec, err)
	}
	rhost := strings.Trim(parts[1], "[]")
	if rhost == "" {
		return ForwardConfig{}, fmt.Errorf("forward %q: empty target host", spec)
	}
	return ForwardConfig{
		Listen: net.JoinHostPort(bind, lport),
		Target: net.JoinHostPort(rhost, rport),
	}, nil
}

// splitColon splits on ':' but keeps [bracketed] IPv6 groups intact.
func splitColon(s string) ([]string, error) {
	var parts []string
	var cur strings.Builder
	depth := 0
	for _, r := range s {
		switch {
		case r == '[':
			depth++
			cur.WriteRune(r)
		case r == ']':
			depth--
			cur.WriteRune(r)
		case r == ':' && depth == 0:
			parts = append(parts, cur.String())
			cur.Reset()
		default:
			cur.WriteRune(r)
		}
	}
	if depth != 0 {
		return nil, fmt.Errorf("forward %q: unbalanced brackets", s)
	}
	return append(parts, cur.String()), nil
}

func validPort(s string) (string, error) {
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 || n > 65535 {
		return "", fmt.Errorf("port %q is not 1-65535", s)
	}
	return s, nil
}

// Forwarder relays TCP connections from a listener to a fixed target.
type Forwarder struct {
	cfg ForwardConfig
	ln  net.Listener
}

// NewForwarder starts listening. Call Serve to begin relaying.
func NewForwarder(cfg ForwardConfig) (*Forwarder, error) {
	if cfg.DialTimeout <= 0 {
		cfg.DialTimeout = 10 * time.Second
	}
	if cfg.Logf == nil {
		cfg.Logf = func(string, ...any) {}
	}
	ln, err := net.Listen("tcp"+cfg.Family, cfg.Listen)
	if err != nil {
		return nil, err
	}
	return &Forwarder{cfg: cfg, ln: ln}, nil
}

// Addr is the address actually being listened on.
func (f *Forwarder) Addr() net.Addr { return f.ln.Addr() }

// Serve accepts connections until ctx is cancelled, then waits for the
// in-flight relays to finish.
func (f *Forwarder) Serve(ctx context.Context) error {
	go func() { <-ctx.Done(); f.ln.Close() }()

	var slots chan struct{}
	if f.cfg.MaxConns > 0 {
		slots = make(chan struct{}, f.cfg.MaxConns)
	}
	var wg sync.WaitGroup
	defer wg.Wait()

	for {
		c, err := f.ln.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		if slots != nil {
			select {
			case slots <- struct{}{}:
			default:
				f.cfg.Logf("refused %s: --max-conns reached", c.RemoteAddr())
				c.Close()
				continue
			}
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			if slots != nil {
				defer func() { <-slots }()
			}
			f.relay(ctx, c)
		}()
	}
}

func (f *Forwarder) relay(ctx context.Context, in net.Conn) {
	defer in.Close()
	d := net.Dialer{Timeout: f.cfg.DialTimeout}
	out, err := d.DialContext(ctx, "tcp"+f.cfg.Family, f.cfg.Target)
	if err != nil {
		f.cfg.Logf("%s -> %s failed: %v", in.RemoteAddr(), f.cfg.Target, err)
		return
	}
	defer out.Close()
	f.cfg.Logf("%s -> %s open", in.RemoteAddr(), f.cfg.Target)

	done := make(chan struct{}, 2)
	pipe := func(dst, src net.Conn) {
		io.Copy(dst, src) //nolint:errcheck
		// Half-close so the other side sees EOF but can still drain.
		if tc, ok := dst.(*net.TCPConn); ok {
			tc.CloseWrite() //nolint:errcheck
		}
		done <- struct{}{}
	}
	go pipe(out, in)
	go pipe(in, out)
	select {
	case <-done:
		<-done
	case <-ctx.Done():
	}
	f.cfg.Logf("%s -> %s closed", in.RemoteAddr(), f.cfg.Target)
}
