package scanner

import (
	"net"
	"strconv"
	"testing"
	"time"
)

func udpPort(t *testing.T, serve func(pc net.PacketConn)) int {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	go serve(pc)
	return pc.LocalAddr().(*net.UDPAddr).Port
}

func TestUDPScanStates(t *testing.T) {
	answers := udpPort(t, func(pc net.PacketConn) {
		b := make([]byte, 100)
		for {
			_, from, err := pc.ReadFrom(b)
			if err != nil {
				return
			}
			pc.WriteTo([]byte("hi"), from)
		}
	})
	loses := udpPort(t, func(pc net.PacketConn) { // answers only the second probe
		b := make([]byte, 100)
		pc.ReadFrom(b)
		_, from, err := pc.ReadFrom(b)
		if err == nil {
			pc.WriteTo([]byte("hi"), from)
		}
	})
	silent := udpPort(t, func(net.PacketConn) {})
	gone, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := gone.LocalAddr().(*net.UDPAddr).Port
	gone.Close()

	s := New(ScannerConfig{Timeout: 900 * time.Millisecond, ScanType: UDPScan, SKipHostDomain: true, OutputFormat: "json"})
	want := map[int]string{answers: "open", loses: "open", silent: StateNoReply, closed: "closed"}
	for port, state := range want {
		if got, _ := s.probeUDP("127.0.0.1", port); got != state {
			t.Errorf("port state = %q, want %q", got, state)
		}
	}

	res, err := s.ScanHost("127.0.0.1", strconv.Itoa(answers))
	if err != nil || len(res.OpenPorts) != 1 || res.OpenPorts[0].Protocol != "udp" {
		t.Errorf("ScanHost = %+v, %v", res, err)
	}
	res, err = s.ScanHost("127.0.0.1", strconv.Itoa(silent))
	if err != nil || len(res.OpenPorts) != 0 || len(res.FilteredPorts) != 1 {
		t.Errorf("a silent port must not be listed as open: %+v, %v", res, err)
	}
}

func TestSNMPProbeLength(t *testing.T) {
	if p := udpProbes[161]; len(p) != int(p[1])+2 {
		t.Errorf("probe is %d bytes but declares %d", len(p), int(p[1])+2)
	}
}
