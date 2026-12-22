package ui

import (
	"crypto/rand"
	"fmt"
	"math/big"
	"net"
	"strconv"
	"strings"
	"unicode"

	"github.com/prem0x01/ncCmdExe/internal/invite"
)

const defaultPort = 4444

func parsePort(s string) (int, error) {
	p, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return 0, fmt.Errorf("%q is not a valid port number (e.g. 4444)", s)
	}
	if p < 1 || p > 65535 {
		return 0, fmt.Errorf("port must be 1–65535 (got %d)", p)
	}
	return p, nil
}

func parseHostPort(s string) (string, int, error) {
	i := strings.LastIndex(s, ":")
	if i < 0 {
		return "", 0, fmt.Errorf("missing port — use host:port, e.g. example.com:80")
	}
	h := strings.Trim(strings.TrimSpace(s[:i]), "[]")
	if h == "" {
		return "", 0, fmt.Errorf("missing host — use host:port, e.g. example.com:80")
	}
	p, err := parsePort(s[i+1:])
	if err != nil {
		return "", 0, err
	}
	return h, p, nil
}

// parseTarget is parseHostPort with the port optional, since the sharing side
// uses defaultPort unless told otherwise.
func parseTarget(s string) (string, int, error) {
	s = strings.TrimSpace(s)
	host, port := s, defaultPort
	bare := strings.Trim(s, "[]")
	if strings.Contains(s, ":") && net.ParseIP(bare) == nil {
		var err error
		if host, port, err = parseHostPort(s); err != nil {
			return "", 0, err
		}
	} else {
		host = bare
	}
	if err := checkHost(host); err != nil {
		return "", 0, err
	}
	return host, port, nil
}

func checkHost(h string) error {
	if h == "" {
		return fmt.Errorf("type an address first")
	}
	if !invite.ValidHost(h) {
		return fmt.Errorf("that does not look like a host name or IP address")
	}
	return nil
}

// validatePortList checks "80", "80,443" and "1-1000" style lists.
func validatePortList(s string) error {
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			return fmt.Errorf("empty entry in the port list — use e.g. 22,80,443 or 1-1000")
		}
		lo, hi, isRange := strings.Cut(part, "-")
		a, err := parsePort(lo)
		if err != nil {
			return err
		}
		if isRange {
			b, err := parsePort(hi)
			if err != nil {
				return err
			}
			if b < a {
				return fmt.Errorf("range %q is backwards — put the smaller port first", part)
			}
		}
	}
	return nil
}

// newPassword returns something like "k7qm-2xpd-9rtw": 12 random characters
// (about 59 bits) from an alphabet without look-alikes such as 0/o and 1/l.
func newPassword() string {
	const alphabet = "abcdefghjkmnpqrstuvwxyz23456789"
	var b strings.Builder
	for i := 0; i < 12; i++ {
		if i > 0 && i%4 == 0 {
			b.WriteByte('-')
		}
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
		if err != nil {
			panic("no system randomness: " + err.Error())
		}
		b.WriteByte(alphabet[n.Int64()])
	}
	return b.String()
}

// portFree reports whether a listener on port would start.
func portFree(port int) bool {
	l, err := net.Listen("tcp", net.JoinHostPort("", strconv.Itoa(port)))
	if err != nil {
		return false
	}
	l.Close()
	return true
}

// pickPort returns defaultPort or the next free one after it.
func pickPort() int {
	for p := defaultPort; p < defaultPort+50; p++ {
		if portFree(p) {
			return p
		}
	}
	return defaultPort
}

// lanIP is the address other machines on the local network would use. Dialling
// UDP only looks up the route; nothing is sent.
func lanIP() string {
	c, err := net.Dial("udp", "192.0.2.1:9")
	if err != nil {
		return ""
	}
	defer c.Close()
	return c.LocalAddr().(*net.UDPAddr).IP.String()
}

// clean drops control characters from text that came from the network, so a
// service banner cannot send escape sequences to the terminal.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' || r == '\r' {
			return ' '
		}
		if !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, s)
}
