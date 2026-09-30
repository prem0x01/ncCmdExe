package scanner

import (
	"net"
	"reflect"
	"testing"
)

func TestParsePorts(t *testing.T) {
	s := New(ScannerConfig{})

	cases := []struct {
		name  string
		input string
		want  []int
	}{
		{"range", "80-83", []int{80, 81, 82, 83}},
		{"single port", "443", []int{443}},
		{"comma list", "22,80,443", []int{22, 80, 443}},
		{"comma list with spaces", "22, 80, 443", []int{22, 80, 443}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := s.parsePorts(tc.input)
			if err != nil {
				t.Fatalf("parsePorts(%q): unexpected error: %v", tc.input, err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("parsePorts(%q) = %v, want %v", tc.input, got, tc.want)
			}
		})
	}
}

// TestParsePortsInvalid asserts that malformed port specs now return a clear
// error instead of silently swallowing the strconv error and returning an
// empty/partial port list (the previous behavior — see parsePorts).
func TestParsePortsInvalid(t *testing.T) {
	s := New(ScannerConfig{})

	invalid := []string{
		"not-a-port",
		"1-2-3",
		"80-",
		"-80",
		"abc",
		"22,abc,443",
		"100-50", // start after end
	}

	for _, input := range invalid {
		t.Run(input, func(t *testing.T) {
			if _, err := s.parsePorts(input); err == nil {
				t.Errorf("parsePorts(%q): expected error, got nil", input)
			}
		})
	}
}

func TestParseIPRange(t *testing.T) {
	got, err := parseIPRange("192.168.1.1-192.168.1.3")
	if err != nil {
		t.Fatalf("parseIPRange: %v", err)
	}
	want := []string{"192.168.1.1", "192.168.1.2", "192.168.1.3"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("parseIPRange = %v, want %v", got, want)
	}
}

func TestParseIPRangeAcrossOctetBoundary(t *testing.T) {
	got, err := parseIPRange("192.168.1.254-192.168.2.1")
	if err != nil {
		t.Fatalf("parseIPRange: %v", err)
	}
	want := []string{"192.168.1.254", "192.168.1.255", "192.168.2.0", "192.168.2.1"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("parseIPRange = %v, want %v", got, want)
	}
}

func TestParseIPRangeInvalid(t *testing.T) {
	cases := []string{
		"not-a-range",
		"192.168.1.1",
		"192.168.1.1-not-an-ip",
		"not-an-ip-192.168.1.1",
	}
	for _, in := range cases {
		if _, err := parseIPRange(in); err == nil {
			t.Errorf("parseIPRange(%q): expected error, got nil", in)
		}
	}
}

func TestNextIP(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"10.0.0.1", "10.0.0.2"},
		{"10.0.0.255", "10.0.1.0"},
		{"255.255.255.255", "0.0.0.0"}, // wraps; parseIPRange's loop guards against infinite iteration via Equal(endIP)
	}
	for _, tc := range cases {
		ip := mustParseIPv4(t, tc.in)
		got := nextIP(ip).String()
		if got != tc.want {
			t.Errorf("nextIP(%s) = %s, want %s", tc.in, got, tc.want)
		}
	}
}

func mustParseIPv4(t *testing.T, s string) net.IP {
	t.Helper()
	ip := net.ParseIP(s).To4()
	if ip == nil {
		t.Fatalf("could not parse IP %q", s)
	}
	return ip
}
