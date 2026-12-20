package scanner

import (
	"encoding/json"
	"io"
	"net"
	"os"
	"testing"
	"time"
)

func TestIsPortOpenDetectsOpenPort(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			conn.Close()
		}
	}()

	s := New(ScannerConfig{Timeout: 500 * time.Millisecond})
	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port := mustAtoi(t, portStr)

	if !s.isPortOpen(host, port) {
		t.Errorf("isPortOpen(%s, %d) = false, want true for a listening port", host, port)
	}
}

func TestIsPortOpenDetectsClosedPort(t *testing.T) {
	// Grab a free port, then close it immediately so nothing is listening.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port := mustAtoi(t, portStr)
	ln.Close()

	s := New(ScannerConfig{Timeout: 500 * time.Millisecond})
	if s.isPortOpen(host, port) {
		t.Errorf("isPortOpen(%s, %d) = true, want false for a closed port", host, port)
	}
}

func mustAtoi(t *testing.T, s string) int {
	t.Helper()
	n := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			t.Fatalf("not a number: %q", s)
		}
		n = n*10 + int(c-'0')
	}
	return n
}

func TestProbePortStatesAndRTT(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	host, ps, _ := net.SplitHostPort(ln.Addr().String())
	openPort := mustAtoi(t, ps)
	s := New(ScannerConfig{Timeout: 2 * time.Second})

	state, rtt := s.probePort(host, openPort)
	if state != "open" || rtt <= 0 || rtt >= 2*time.Second {
		t.Errorf("open port: state=%q rtt=%v", state, rtt)
	}
	ln.Close()
	state, rtt = s.probePort(host, openPort)
	if state != "closed" {
		t.Errorf("refused port: state=%q, want closed", state)
	}
	if rtt >= 2*time.Second {
		t.Errorf("refused port reported the timeout as its RTT: %v", rtt)
	}
}

func TestIsHostAliveWhenPortsRefuse(t *testing.T) {
	// 127.0.0.1 answers (open or refused) on the probe ports, so it is alive.
	s := New(ScannerConfig{Timeout: time.Second})
	if !s.isHostAlive("127.0.0.1") {
		t.Fatal("loopback reported down")
	}
}

func TestScanHostJSONModePrintsNothing(t *testing.T) {
	r, w, _ := os.Pipe()
	old := os.Stdout
	os.Stdout = w
	s := New(ScannerConfig{Timeout: 300 * time.Millisecond, Verbose: true, OutputFormat: "json", SKipHostDomain: true})
	res, err := s.ScanHost("127.0.0.1", "1")
	os.Stdout = old
	w.Close()
	out, _ := io.ReadAll(r)
	if err != nil || res == nil {
		t.Fatalf("ScanHost: %v", err)
	}
	if len(out) != 0 {
		t.Errorf("json mode wrote to stdout: %q", out)
	}
	if _, err := json.Marshal(res); err != nil {
		t.Errorf("result not JSON-encodable: %v", err)
	}
}

func TestOpenPorts(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	host, ps, _ := net.SplitHostPort(ln.Addr().String())
	s := New(ScannerConfig{Timeout: time.Second, SKipHostDomain: true})
	got, err := s.OpenPorts(host, ps)
	if err != nil || len(got) != 1 || got[0] != mustAtoi(t, ps) {
		t.Fatalf("OpenPorts = %v, %v; want [%s]", got, err, ps)
	}
	if got, _ := s.OpenPorts(host, "1"); len(got) != 0 {
		t.Errorf("port 1 reported open: %v", got)
	}
	if _, err := s.OpenPorts(host, "bogus"); err == nil {
		t.Error("bad port list accepted")
	}
}
