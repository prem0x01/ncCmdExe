package scanner

import (
	"context"
	"fmt"
	"net"
	"testing"
	"time"
)

func TestScanLiveReportsProgressAndStops(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	port := l.Addr().(*net.TCPAddr).Port
	sc := New(ScannerConfig{Timeout: time.Second, MaxWorkers: 8})

	calls, found := 0, 0
	rows := sc.ScanLive(context.Background(), "127.0.0.1", fmt.Sprintf("1,2,3,%d", port), func(done, total int, open *ScanResult) {
		calls++
		if done != calls || total != 4 {
			t.Errorf("progress %d/%d on call %d", done, total, calls)
		}
		if open != nil {
			found = open.Port
		}
	})
	if calls != 4 || found != port || len(rows) != 1 {
		t.Errorf("calls %d found %d rows %v", calls, found, rows)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	n := 0
	sc.ScanLive(ctx, "127.0.0.1", "1-5000", func(int, int, *ScanResult) { n++ })
	if n != 0 {
		t.Errorf("a cancelled scan probed %d ports", n)
	}
}
