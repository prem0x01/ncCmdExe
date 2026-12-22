// Package invite packs everything needed to join a shared session (what is
// shared, where, the password and the server's certificate fingerprint) into
// one string that can be pasted on the other computer.
//
// An invite contains the password. Treat it like one.
package invite

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"unicode"
)

// Prefix starts every invite code; the digit is the format version.
const Prefix = "ncx1-"

const (
	checksumLen = 4
	flagPinned  = 1 << 7 // a certificate fingerprint follows, so TLS is on
)

// Kinds that can be shared by invite. The position is the wire value, so only
// append.
var kinds = []string{"terminal", "commands", "screen"}

// Invite is the decoded form of a code.
type Invite struct {
	Kind string // one of terminal, commands, screen
	Host string
	Port int
	PSK  string // "" = no password
	Pin  string // hex SHA-256 of the server certificate; "" = not encrypted
}

// ErrDamaged means the text looks like an invite but does not decode, usually
// because only part of it was copied.
var ErrDamaged = errors.New("this invite code is incomplete or damaged, copy the whole code again")

// Looks reports whether s is meant to be an invite code.
func Looks(s string) bool { return strings.HasPrefix(strings.TrimSpace(s), Prefix) }

// Encode builds the code: base64url(kind|flags, port, host, psk, [pin], checksum).
func (in Invite) Encode() (string, error) {
	kind := -1
	for i, k := range kinds {
		if k == in.Kind {
			kind = i
		}
	}
	if kind < 0 {
		return "", fmt.Errorf("%q cannot be shared by invite", in.Kind)
	}
	if err := in.validate(); err != nil {
		return "", err
	}
	first := byte(kind)
	var pin []byte
	if in.Pin != "" {
		var err error
		if pin, err = hex.DecodeString(in.Pin); err != nil || len(pin) != sha256.Size {
			return "", errors.New("fingerprint must be a hex SHA-256")
		}
		first |= flagPinned
	}
	b := []byte{first}
	b = binary.BigEndian.AppendUint16(b, uint16(in.Port))
	b = append(b, byte(len(in.Host)))
	b = append(b, in.Host...)
	b = append(b, byte(len(in.PSK)))
	b = append(b, in.PSK...)
	b = append(b, pin...)
	sum := sha256.Sum256(b)
	return Prefix + base64.RawURLEncoding.EncodeToString(append(b, sum[:checksumLen]...)), nil
}

// Decode parses a code. Whitespace anywhere is ignored, because terminals add
// line breaks when a long line is copied.
func Decode(s string) (Invite, error) {
	s = strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
	body, ok := strings.CutPrefix(s, Prefix)
	if !ok {
		return Invite{}, errors.New("not an invite code")
	}
	b, err := base64.RawURLEncoding.DecodeString(body)
	if err != nil || len(b) < checksumLen {
		return Invite{}, ErrDamaged
	}
	b, sum := b[:len(b)-checksumLen], b[len(b)-checksumLen:]
	if want := sha256.Sum256(b); string(want[:checksumLen]) != string(sum) {
		return Invite{}, ErrDamaged
	}

	r := reader{b: b}
	first := r.take(1)
	port := r.take(2)
	host := r.field()
	psk := r.field()
	var pin []byte
	if len(first) == 1 && first[0]&flagPinned != 0 {
		pin = r.take(sha256.Size)
	}
	if r.bad || len(r.b) != 0 {
		return Invite{}, ErrDamaged
	}
	kind := int(first[0] &^ flagPinned)
	if kind >= len(kinds) {
		return Invite{}, errors.New("this invite was made by a newer version of ncCmdExe")
	}
	in := Invite{
		Kind: kinds[kind],
		Host: string(host),
		Port: int(binary.BigEndian.Uint16(port)),
		PSK:  string(psk),
		Pin:  hex.EncodeToString(pin),
	}
	if err := in.validate(); err != nil {
		return Invite{}, err
	}
	return in, nil
}

func (in Invite) validate() error {
	if in.Port < 1 || in.Port > 65535 {
		return errors.New("invite has an invalid port")
	}
	if len(in.PSK) > 255 {
		return errors.New("password is too long for an invite code")
	}
	if !ValidHost(in.Host) {
		return errors.New("invite has an invalid address")
	}
	return nil
}

// ValidHost accepts host names and IP addresses only. The host is shown on
// screen and may come from a stranger, so nothing else (spaces, control
// characters) is let through.
func ValidHost(h string) bool {
	if h == "" || len(h) > 253 {
		return false
	}
	for _, r := range h {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9',
			r == '.', r == '-', r == '_', r == ':', r == '%':
		default:
			return false
		}
	}
	return h[0] != '-'
}

// reader consumes length-prefixed fields and remembers if it ran out.
type reader struct {
	b   []byte
	bad bool
}

func (r *reader) take(n int) []byte {
	if r.bad || len(r.b) < n {
		r.bad = true
		return nil
	}
	out := r.b[:n]
	r.b = r.b[n:]
	return out
}

func (r *reader) field() []byte {
	n := r.take(1)
	if n == nil {
		return nil
	}
	return r.take(int(n[0]))
}
