package invite

import (
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
)

var pin = strings.Repeat("ab", 32)

func TestRoundTrip(t *testing.T) {
	for _, in := range []Invite{
		{Kind: "terminal", Host: "192.168.1.20", Port: 4444, PSK: "k7qm-2xpd-9rtw", Pin: pin},
		{Kind: "commands", Host: "::1", Port: 1},
		{Kind: "screen", Host: "my-box.local", Port: 65535, PSK: "pässword with spaces"},
	} {
		code, err := in.Encode()
		if err != nil {
			t.Fatalf("%+v: %v", in, err)
		}
		if !Looks(code) || strings.ContainsAny(code, " \n&?$'\"") {
			t.Errorf("code is not safe to paste: %q", code)
		}
		got, err := Decode(code)
		if err != nil || got != in {
			t.Errorf("got %+v, %v; want %+v", got, err, in)
		}
	}
}

func TestDecodeToleratesWrappedPaste(t *testing.T) {
	in := Invite{Kind: "terminal", Host: "10.0.0.5", Port: 4444, PSK: "x", Pin: pin}
	code, _ := in.Encode()
	got, err := Decode("  " + code[:20] + "\r\n  " + code[20:] + "\n")
	if err != nil || got != in {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestDecodeRejectsTruncatedOrEditedCodes(t *testing.T) {
	code, _ := Invite{Kind: "terminal", Host: "10.0.0.5", Port: 4444, PSK: "secret", Pin: pin}.Encode()
	for n := len(Prefix); n < len(code); n++ {
		if _, err := Decode(code[:n]); !errors.Is(err, ErrDamaged) {
			t.Fatalf("truncated to %d: %v", n, err)
		}
	}
	edited := []byte(code)
	edited[12] ^= 1
	if _, err := Decode(string(edited)); err == nil {
		t.Error("an edited code must be rejected")
	}
	if _, err := Decode("example.com:80"); err == nil {
		t.Error("an address is not an invite")
	}
}

// A correctly checksummed code from a stranger must still not smuggle terminal
// escape sequences onto the screen through the host.
func TestDecodeRejectsHostileHost(t *testing.T) {
	b := []byte{0, 0x11, 0x5c, 5, '\x1b', '[', '2', 'J', 'x', 0}
	sum := sha256.Sum256(b)
	code := Prefix + base64.RawURLEncoding.EncodeToString(append(b, sum[:checksumLen]...))
	if in, err := Decode(code); err == nil {
		t.Fatalf("accepted %+v", in)
	}
}

func FuzzDecode(f *testing.F) {
	code, _ := Invite{Kind: "terminal", Host: "10.0.0.5", Port: 4444, PSK: "secret", Pin: pin}.Encode()
	f.Add(code)
	f.Add(Prefix)
	f.Fuzz(func(t *testing.T, s string) {
		in, err := Decode(s)
		if err != nil {
			return
		}
		if again, err := in.Encode(); err != nil {
			t.Fatalf("decoded %+v but cannot encode it: %v", in, err)
		} else if back, err := Decode(again); err != nil || back != in {
			t.Fatalf("round trip changed %+v into %+v (%v)", in, back, err)
		}
	})
}
