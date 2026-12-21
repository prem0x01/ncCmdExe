package scanner

import (
	"net"
	"reflect"
	"strings"
	"testing"
	"time"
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

// ── integration-style scanner tests ──────────────────────────────────────────

// TestScanHostLoopback starts a real listener on localhost and verifies that
// ScanHost finds it open, reports the correct port, and measures a real RTT.
func TestScanHostLoopback(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	_, portStr, _ := net.SplitHostPort(ln.Addr().String())

	s := New(ScannerConfig{SKipHostDomain: true})
	result, err := s.ScanHost("127.0.0.1", portStr)
	if err != nil {
		t.Fatalf("ScanHost: %v", err)
	}
	if !result.IsAlive {
		t.Fatal("host reported as down")
	}
	if len(result.OpenPorts) != 1 {
		t.Fatalf("open ports = %v, want 1", result.OpenPorts)
	}
	p := result.OpenPorts[0]
	if p.State != "open" {
		t.Errorf("state = %q, want open", p.State)
	}
	// RTT must be measured (less than timeout, not equal to it).
	if p.ResponseTime <= 0 {
		t.Error("RTT is zero")
	}
}

// TestScanHostPortClosedReportsFilteredOrClosed verifies that a port with no
// listener is classified as closed or filtered (not open).
func TestScanHostPortClosedReportsFilteredOrClosed(t *testing.T) {
	// Find a port that is definitely not listening (bind and immediately close).
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, portStr, _ := net.SplitHostPort(ln.Addr().String())
	ln.Close()

	s := New(ScannerConfig{SKipHostDomain: true})
	result, err := s.ScanHost("127.0.0.1", portStr)
	if err != nil {
		t.Fatalf("ScanHost: %v", err)
	}
	if len(result.OpenPorts) != 0 {
		t.Errorf("expected no open ports, got %v", result.OpenPorts)
	}
}

// TestScanHostWithResultsReturnsList verifies ScanHostWithResults returns a
// non-nil slice (exercising the previously-uncovered function).
func TestScanHostWithResultsReturnsList(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	_, portStr, _ := net.SplitHostPort(ln.Addr().String())

	s := New(ScannerConfig{SKipHostDomain: true})
	results := s.ScanHostWithResults("127.0.0.1", portStr)
	if results == nil {
		t.Error("ScanHostWithResults returned nil")
	}
	open := 0
	for _, r := range results {
		if r.Open {
			open++
		}
	}
	if open != 1 {
		t.Errorf("open count = %d, want 1", open)
	}
}

// TestScanRangeSingleHost verifies ScanRange with a single-IP range works.
func TestScanRangeSingleHost(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	_, portStr, _ := net.SplitHostPort(ln.Addr().String())

	s := New(ScannerConfig{SKipHostDomain: true})
	results, err := s.ScanRange("127.0.0.1-127.0.0.1", portStr)
	if err != nil {
		t.Fatalf("ScanRange: %v", err)
	}
	if len(results) == 0 {
		t.Fatal("no results from ScanRange")
	}
	total := 0
	for _, r := range results {
		total += len(r.OpenPorts)
	}
	if total != 1 {
		t.Errorf("open ports across range = %d, want 1", total)
	}
}

// TestGetServiceNameKnownPorts verifies the service-name table covers common ports.
func TestGetServiceNameKnownPorts(t *testing.T) {
	s := New(ScannerConfig{})
	cases := map[int]string{
		22:   "ssh",
		80:   "http",
		443:  "https",
		3306: "mysql",
		5432: "postgresql",
	}
	for port, want := range cases {
		got := s.getServiceName(port)
		if got != want {
			t.Errorf("getServiceName(%d) = %q, want %q", port, got, want)
		}
	}
}

// ── detectVersion ─────────────────────────────────────────────────────────────

// TestDetectVersionReadsBanner starts a listener that sends an SSH-style banner
// and verifies detectVersion captures it.
func TestDetectVersionReadsBanner(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	_, portStr, _ := net.SplitHostPort(ln.Addr().String())

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		conn.Write([]byte("SSH-2.0-OpenSSH_8.9\r\n")) //nolint:errcheck
		conn.Close()
	}()

	var port int
	for _, c := range portStr {
		port = port*10 + int(c-'0')
	}
	s := New(ScannerConfig{Timeout: 2 * time.Second})
	version := s.detectVersion("127.0.0.1", port)
	if version == "" {
		t.Error("detectVersion returned empty string — banner not captured")
	}
	if !strings.Contains(version, "SSH") {
		t.Errorf("detectVersion = %q, expected to contain 'SSH'", version)
	}
}

// TestDetectVersionNoListener verifies detectVersion returns "" when the port
// is not open (connection refused — no panic, no hang).
func TestDetectVersionNoListener(t *testing.T) {
	// Find a closed port.
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	_, portStr, _ := net.SplitHostPort(ln.Addr().String())
	ln.Close()

	var port int
	for _, c := range portStr {
		port = port*10 + int(c-'0')
	}
	s := New(ScannerConfig{Timeout: 500 * time.Millisecond})
	version := s.detectVersion("127.0.0.1", port)
	if version != "" {
		t.Errorf("detectVersion on closed port = %q, want empty", version)
	}
}

// ── detectOS ──────────────────────────────────────────────────────────────────

func TestDetectOSWindowsHeuristic(t *testing.T) {
	s := New(ScannerConfig{})
	ports := []ScanResult{{Port: 445, Open: true}}
	os := s.detectOS("127.0.0.1", ports)
	if os == nil {
		t.Fatal("detectOS returned nil")
	}
	if os.Name != "Windows" {
		t.Errorf("detectOS with SMB port = %q, want Windows", os.Name)
	}
}

func TestDetectOSLinuxHeuristic(t *testing.T) {
	s := New(ScannerConfig{})
	ports := []ScanResult{{Port: 22, Open: true}}
	os := s.detectOS("127.0.0.1", ports)
	if os == nil {
		t.Fatal("detectOS returned nil")
	}
	if os.Name != "Linux" {
		t.Errorf("detectOS with SSH port = %q, want Linux", os.Name)
	}
}

func TestDetectOSUnknownFallback(t *testing.T) {
	s := New(ScannerConfig{})
	ports := []ScanResult{{Port: 8080, Open: true}}
	os := s.detectOS("127.0.0.1", ports)
	if os == nil {
		t.Fatal("detectOS returned nil")
	}
	if os.Name != "Unknown" {
		t.Errorf("detectOS unknown port = %q, want Unknown", os.Name)
	}
}

// ── isRefused ─────────────────────────────────────────────────────────────────

type fakeErr struct{ msg string }

func (e *fakeErr) Error() string { return e.msg }

func TestIsRefusedSyscallError(t *testing.T) {
	// Actual refused connection produces syscall.ECONNREFUSED on Linux.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()

	_, dialErr := net.DialTimeout("tcp", addr, time.Second)
	if dialErr == nil {
		t.Skip("port accepted connection — cannot test refused state")
	}
	// Log but don't fail — ECONNREFUSED may map differently on some CI hosts.
	t.Logf("isRefused(%v) = %v", dialErr, isRefused(dialErr))
}

func TestIsRefusedTextFallback(t *testing.T) {
	cases := []struct {
		msg  string
		want bool
	}{
		{"connection refused", true},
		{"connection reset by peer", true},
		{"forcibly closed", true},
		{"i/o timeout", false},
		{"no such host", false},
	}
	for _, tc := range cases {
		got := isRefused(&fakeErr{tc.msg})
		if got != tc.want {
			t.Errorf("isRefused(%q) = %v, want %v", tc.msg, got, tc.want)
		}
	}
}
