package core

import (
	"bytes"
	"context"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func tcpPair(t *testing.T) (a, b net.Conn) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if a, err = net.Dial("tcp", l.Addr().String()); err != nil {
		t.Fatal(err)
	}
	if b, err = l.Accept(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close(); b.Close() })
	return a, b
}

func within(t *testing.T, what string, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); f() }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("%s did not finish", what)
	}
}

func TestRelaySendsRequestThenReadsReply(t *testing.T) {
	a, b := tcpPair(t)
	go func() {
		req, _ := io.ReadAll(b) // only returns if the relay half-closes
		b.Write([]byte("reply to " + string(req)))
		b.Close()
	}()
	var out bytes.Buffer
	within(t, "relay", func() { relay(context.Background(), a, strings.NewReader("ping"), &out, relayOptions{}) })
	if out.String() != "reply to ping" {
		t.Errorf("out = %q", out.String())
	}
}

// slowReader has not been read to the end when the peer half-closes.
type slowReader struct{ left int }

func (s *slowReader) Read(p []byte) (int, error) {
	if s.left == 0 {
		return 0, io.EOF
	}
	time.Sleep(10 * time.Millisecond)
	s.left--
	return copy(p, "0123456789"), nil
}

func TestRelayDeliversEverythingAfterPeerHalfCloses(t *testing.T) {
	a, b := tcpPair(t)
	b.(*net.TCPConn).CloseWrite() // like "client </dev/null >file"
	go func() {
		relay(context.Background(), a, &slowReader{left: 20}, io.Discard, relayOptions{})
		a.Close()
	}()
	b.SetReadDeadline(time.Now().Add(5 * time.Second))
	if got, err := io.ReadAll(b); err != nil || len(got) != 200 {
		t.Errorf("got %d bytes, %v; want 200", len(got), err)
	}
}

func TestInteractiveRelayEndsWithThePeer(t *testing.T) {
	a, b := tcpPair(t)
	keyboard, w := io.Pipe() // nobody types, and it never ends
	defer w.Close()
	b.Close()
	within(t, "relay", func() { relay(context.Background(), a, keyboard, io.Discard, relayOptions{interactive: true}) })
}

func TestRelayOverUDPGivesUpWaiting(t *testing.T) {
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	c, err := net.Dial("udp", pc.LocalAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	within(t, "relay", func() {
		relay(context.Background(), c, strings.NewReader("x"), io.Discard, relayOptions{udpWait: 50 * time.Millisecond})
	})
}

// Peers such as web servers drop the reply if we hang up our side while they
// are still sending it.
func TestRelayWaitsForQuietBeforeHalfClosing(t *testing.T) {
	a, b := tcpPair(t)
	early := make(chan bool, 1)
	go func() {
		b.Read(make([]byte, 16)) // the request
		for i := 0; i < 8; i++ { // a reply lasting longer than the quiet time
			time.Sleep(50 * time.Millisecond)
			b.Write([]byte("part "))
		}
		b.SetReadDeadline(time.Now().Add(20 * time.Millisecond))
		_, err := b.Read(make([]byte, 1))
		early <- err == io.EOF
		b.SetReadDeadline(time.Now().Add(5 * time.Second))
		io.ReadAll(b) // the half-close does come once we go quiet
		b.Close()
	}()
	var out bytes.Buffer
	within(t, "relay", func() {
		relay(context.Background(), a, strings.NewReader("ping"), &out, relayOptions{quiet: 200 * time.Millisecond})
	})
	if <-early {
		t.Error("half-closed while the peer was still replying")
	}
	if out.String() != strings.Repeat("part ", 8) {
		t.Errorf("out = %q", out.String())
	}
}

func TestRelayWithoutInputNeverHalfCloses(t *testing.T) {
	a, b := tcpPair(t)
	go func() {
		b.SetReadDeadline(time.Now().Add(150 * time.Millisecond))
		if _, err := b.Read(make([]byte, 1)); err == io.EOF {
			b.Write([]byte("unexpected goodbye"))
		} else {
			b.Write([]byte("ok"))
		}
		b.Close()
	}()
	var out bytes.Buffer
	within(t, "relay", func() { relay(context.Background(), a, nil, &out, relayOptions{}) })
	if out.String() != "ok" {
		t.Errorf("out = %q", out.String())
	}
}
