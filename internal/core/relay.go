package core

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync/atomic"
	"time"

	"golang.org/x/term"
)

// status prints a message for the person at the keyboard. It goes to stderr
// because stdout carries the peer's data and may be a file or a pipe.
func status(a ...any) { fmt.Fprintln(os.Stderr, a...) }

// halfCloseAfter is how long the peer must be quiet before it is told that our
// input has ended.
const halfCloseAfter = 2 * time.Second

// relayOptions tunes relay.
type relayOptions struct {
	interactive bool          // in is a person typing: it never ends by itself
	quiet       time.Duration // see halfCloseAfter; 0 = tell the peer at once (-N)
	udpWait     time.Duration // UDP: how long to wait for a last reply; 0 = forever
	idle        time.Duration // end the session after this long without traffic; 0 = never (-w)
}

// udpChunk is the largest datagram sent. Bigger ones are refused by some
// systems, and the data in them would be lost.
const udpChunk = 8 * 1024

// relayStdio is the classic netcat session on this process's stdin and stdout.
func relayStdio(ctx context.Context, conn net.Conn, shutdownNow bool, udpWait, idle time.Duration) {
	o := relayOptions{interactive: term.IsTerminal(int(os.Stdin.Fd())), quiet: halfCloseAfter, udpWait: udpWait, idle: idle}
	if shutdownNow {
		o.quiet = 0
	}
	var in io.Reader = os.Stdin
	if fi, err := os.Stdin.Stat(); err == nil && fi.Mode()&os.ModeCharDevice != 0 && !o.interactive {
		in = nil // /dev/null
	}
	relay(ctx, conn, in, os.Stdout, o)
}

// relay copies in to conn and conn to out.
//
// When in ends, the peer is told by closing our sending side, so that a
// receiver of a file knows it has everything and hangs up. Some peers (web
// servers, nc) take that as a goodbye and drop the reply they are sending, so
// it waits until the peer has been quiet for a while. UDP cannot signal the
// end; there it waits udpWait for a last reply.
//
// A nil in means there is no input at all (/dev/null, as in cron jobs), so
// there is no end to announce either.
//
// When the peer finishes first, the rest of in is still delivered, because the
// peer may only have closed its sending side. Someone typing on a terminal
// never reaches the end, so an interactive session stops right away.
func relay(ctx context.Context, conn net.Conn, in io.Reader, out io.Writer, o relayOptions) {
	const bufSize = 64 * 1024
	cw, isStream := conn.(interface{ CloseWrite() error })
	heard := &activityWriter{w: out}
	sent, over := make(chan struct{}), make(chan struct{})
	defer close(over)

	var to io.Writer = conn
	bufIn := bufSize
	if !isStream {
		bufIn = udpChunk
		if in != nil {
			in = struct{ io.Reader }{in} // hide WriteTo, which picks its own size
		}
	}
	if o.idle > 0 {
		sentAt := &activityWriter{w: conn}
		to = sentAt
		heard.touch()
		sentAt.touch()
		go func() {
			for left := o.idle; left > 0; left = o.idle - min(heard.idle(), sentAt.idle()) {
				select {
				case <-time.After(left):
				case <-over:
					return
				}
			}
			status(cliInfo.Render(fmt.Sprintf("Nothing sent or received for %s: closing.", o.idle)))
			conn.Close()
		}()
	}

	go func() {
		var err error
		if in != nil {
			_, err = io.CopyBuffer(to, in, make([]byte, bufIn))
		}
		heard.touch()
		close(sent)
		switch {
		case err != nil: // the peer is gone
		case !isStream && (o.udpWait <= 0 || o.idle > 0): // only silence or Ctrl+C ends it
		case !isStream:
			conn.SetReadDeadline(time.Now().Add(o.udpWait)) //nolint:errcheck
		case in != nil:
			for left := o.quiet; left > 0; left = o.quiet - heard.idle() {
				select {
				case <-time.After(left):
				case <-over:
					return
				}
			}
			cw.CloseWrite() //nolint:errcheck
		}
	}()

	_, err := io.CopyBuffer(heard, conn, make([]byte, bufSize))
	if err != nil && !errors.Is(err, os.ErrDeadlineExceeded) || o.interactive {
		return
	}
	select {
	case <-sent:
	case <-ctx.Done():
	}
}

// activityWriter remembers when it was last written to.
type activityWriter struct {
	w    io.Writer
	last atomic.Int64
}

func (a *activityWriter) touch()              { a.last.Store(time.Now().UnixNano()) }
func (a *activityWriter) idle() time.Duration { return time.Since(time.Unix(0, a.last.Load())) }

func (a *activityWriter) Write(b []byte) (int, error) {
	a.touch()
	return a.w.Write(b)
}
