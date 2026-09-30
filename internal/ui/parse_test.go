package ui

import "testing"

func TestParsePort(t *testing.T) {
	cases := []struct {
		in      string
		want    int
		wantErr bool
	}{
		{"4444", 4444, false},
		{" 80 ", 80, false},
		{"1", 1, false},
		{"65535", 65535, false},
		{"0", 0, true},
		{"65536", 0, true},
		{"-1", 0, true},
		{"not-a-port", 0, true},
		{"", 0, true},
	}
	for _, tc := range cases {
		got, err := parsePort(tc.in)
		if tc.wantErr {
			if err == nil {
				t.Errorf("parsePort(%q): expected error, got port %d", tc.in, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("parsePort(%q): unexpected error: %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("parsePort(%q) = %d, want %d", tc.in, got, tc.want)
		}
	}
}

func TestParseHostPort(t *testing.T) {
	cases := []struct {
		in       string
		wantHost string
		wantPort int
		wantErr  bool
	}{
		{"example.com:80", "example.com", 80, false},
		{"127.0.0.1:4444", "127.0.0.1", 4444, false},
		{"  10.0.0.5:22  ", "10.0.0.5", 22, false},
		{"no-port-here", "", 0, true},
		{":4444", "", 0, true},
		{"example.com:not-a-port", "", 0, true},
		{"example.com:99999", "", 0, true},
	}
	for _, tc := range cases {
		host, port, err := parseHostPort(tc.in)
		if tc.wantErr {
			if err == nil {
				t.Errorf("parseHostPort(%q): expected error, got %q:%d", tc.in, host, port)
			}
			continue
		}
		if err != nil {
			t.Errorf("parseHostPort(%q): unexpected error: %v", tc.in, err)
			continue
		}
		if host != tc.wantHost || port != tc.wantPort {
			t.Errorf("parseHostPort(%q) = %q,%d want %q,%d", tc.in, host, port, tc.wantHost, tc.wantPort)
		}
	}
}

func TestParseHostPortUsesLastColon(t *testing.T) {
	// IPv6-ish or host:port strings with extra colons should split on the
	// last one, matching strings.LastIndex behavior in parseHostPort.
	host, port, err := parseHostPort("::1:4444")
	if err != nil {
		t.Fatalf("parseHostPort: %v", err)
	}
	if host != "::1" || port != 4444 {
		t.Errorf("parseHostPort(::1:4444) = %q,%d want ::1,4444", host, port)
	}
}
