package core

import (
	"context"
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/prem0x01/ncCmdExe/internal/protocol"
	"github.com/prem0x01/ncCmdExe/internal/stream"
)

// fakeSource yields frames until limit is reached, then ends (limit 0 = never).
type fakeSource struct{ n, limit int }

func (f *fakeSource) Next(ctx context.Context) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if f.limit > 0 && f.n >= f.limit {
		return nil, fmt.Errorf("%w: stopped", stream.ErrSourceEnded)
	}
	f.n++
	time.Sleep(time.Millisecond)
	return []byte("frame"), nil
}
func (f *fakeSource) Close() error { return nil }

func runSendFrames(src stream.Source) (net.Conn, <-chan struct{}) {
	a, b := net.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer a.Close()
		(&Server{}).sendFrames(context.Background(), a, src)
	}()
	return b, done
}

func waitDone(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("sendFrames did not return")
	}
}

// sendFrames waits for its capture goroutine, so returning proves that capture
// stopped when the viewer left.
func TestSendFramesStopsWhenViewerLeaves(t *testing.T) {
	b, done := runSendFrames(&fakeSource{})
	if typ, _, err := protocol.ReadPacket(b); err != nil || typ != protocol.MsgFrame {
		t.Fatalf("first packet: type %d, %v", typ, err)
	}
	b.Close()
	waitDone(t, done)
}

func TestSendFramesStopsWhenSourceEnds(t *testing.T) {
	b, done := runSendFrames(&fakeSource{limit: 3})
	defer b.Close()
	go func() {
		for {
			if _, _, err := protocol.ReadPacket(b); err != nil {
				return
			}
		}
	}()
	waitDone(t, done)
}
