//go:build linux

package stream

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
)

const (
	portalDest  = "org.freedesktop.portal.Desktop"
	portalPath  = "/org/freedesktop/portal/desktop"
	castIface   = "org.freedesktop.portal.ScreenCast"
	reqIface    = "org.freedesktop.portal.Request"
	dialogLimit = 2 * time.Minute
)

// portalSource captures the screen through the xdg-desktop-portal ScreenCast
// interface and a GStreamer pipeline (pipewiresrc → jpegenc). Unlike the
// Screenshot portal it makes no sound and no flash, and it delivers frames at
// video rates.
type portalSource struct {
	opts    CaptureOptions
	conn    *dbus.Conn
	session dbus.ObjectPath
	cmd     *exec.Cmd
	frames  chan []byte
	done    chan struct{}
	mu      sync.Mutex
	err     error
	stderr  bytes.Buffer
	pace    pacer
}

func newPortalSource(ctx context.Context, opts CaptureOptions) (Source, error) {
	gst, err := exec.LookPath("gst-launch-1.0")
	if err != nil {
		return nil, errors.New("gst-launch-1.0 not found")
	}
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return nil, fmt.Errorf("session bus: %w", err)
	}
	p := &portalSource{opts: opts, conn: conn, pace: newPacer(opts.fps()), frames: make(chan []byte, 1), done: make(chan struct{})}
	if err := p.open(ctx, gst); err != nil {
		p.Close() //nolint:errcheck
		return nil, err
	}
	return p, nil
}

// token turns a connection's unique name into the form portals use in
// request paths (":1.42" → "1_42").
func senderToken(unique string) string {
	return strings.ReplaceAll(strings.TrimPrefix(unique, ":"), ".", "_")
}

// request calls a portal method that answers through a Request/Response
// signal and returns the results. The signal match is installed first so the
// reply cannot be missed.
func (p *portalSource) request(ctx context.Context, wait time.Duration, method string, args func(token string) []any) (map[string]dbus.Variant, error) {
	token := "ncx" + strconv.FormatInt(time.Now().UnixNano(), 36)
	path := dbus.ObjectPath("/org/freedesktop/portal/desktop/request/" + senderToken(p.conn.Names()[0]) + "/" + token)

	sig := make(chan *dbus.Signal, 8)
	p.conn.Signal(sig)
	defer p.conn.RemoveSignal(sig)
	match := []dbus.MatchOption{dbus.WithMatchObjectPath(path), dbus.WithMatchInterface(reqIface), dbus.WithMatchMember("Response")}
	if err := p.conn.AddMatchSignal(match...); err != nil {
		return nil, err
	}
	defer p.conn.RemoveMatchSignal(match...) //nolint:errcheck

	obj := p.conn.Object(portalDest, portalPath)
	if call := obj.CallWithContext(ctx, method, 0, args(token)...); call.Err != nil {
		return nil, call.Err
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for {
		select {
		case s := <-sig:
			if s.Path != path || len(s.Body) < 2 {
				continue
			}
			code, _ := s.Body[0].(uint32)
			res, _ := s.Body[1].(map[string]dbus.Variant)
			switch code {
			case 0:
				return res, nil
			case 1:
				return nil, errors.New("screen sharing was cancelled")
			default:
				return nil, fmt.Errorf("portal request failed (code %d)", code)
			}
		case <-timer.C:
			return nil, errors.New("timed out waiting for the screen-sharing dialog")
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func (p *portalSource) open(ctx context.Context, gst string) error {
	opts := func(token string, extra map[string]dbus.Variant) map[string]dbus.Variant {
		m := map[string]dbus.Variant{"handle_token": dbus.MakeVariant(token)}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}

	res, err := p.request(ctx, 10*time.Second, castIface+".CreateSession", func(t string) []any {
		return []any{opts(t, map[string]dbus.Variant{"session_handle_token": dbus.MakeVariant("ncxsession" + t)})}
	})
	if err != nil {
		return fmt.Errorf("ScreenCast.CreateSession: %w", err)
	}
	h, _ := res["session_handle"].Value().(string)
	if h == "" {
		return errors.New("portal returned no session handle")
	}
	p.session = dbus.ObjectPath(h)

	sources := map[string]dbus.Variant{
		"types":       dbus.MakeVariant(uint32(1)), // monitors
		"multiple":    dbus.MakeVariant(false),
		"cursor_mode": dbus.MakeVariant(uint32(2)), // draw the cursor into the stream
	}
	approval := ""
	if p.opts.Remember {
		sources["persist_mode"] = dbus.MakeVariant(uint32(2)) // until revoked
		// An approval is good for one use; the desktop then hands out the next.
		if approval = takeApproval(); approval != "" {
			sources["restore_token"] = dbus.MakeVariant(approval)
		}
	}
	if _, err := p.request(ctx, 10*time.Second, castIface+".SelectSources", func(t string) []any {
		return []any{p.session, opts(t, sources)}
	}); err != nil {
		return fmt.Errorf("ScreenCast.SelectSources: %w", err)
	}

	if approval == "" {
		fmt.Fprintln(os.Stderr, "Approve the screen-sharing request on the desktop to start streaming…")
	}
	res, err = p.request(ctx, dialogLimit, castIface+".Start", func(t string) []any {
		return []any{p.session, "", opts(t, nil)}
	})
	if err != nil {
		return fmt.Errorf("ScreenCast.Start: %w", err)
	}
	if p.opts.Remember {
		next, _ := res["restore_token"].Value().(string)
		if err := saveApproval(next); err != nil {
			fmt.Fprintf(os.Stderr, "Could not remember the approval: %v\n", err)
		}
	}
	var streams []struct {
		Node  uint32
		Props map[string]dbus.Variant
	}
	if v, ok := res["streams"]; !ok || v.Store(&streams) != nil || len(streams) == 0 {
		return errors.New("portal returned no stream")
	}

	var fd dbus.UnixFD
	if err := p.conn.Object(portalDest, portalPath).CallWithContext(ctx, castIface+".OpenPipeWireRemote", 0,
		p.session, map[string]dbus.Variant{}).Store(&fd); err != nil {
		return fmt.Errorf("ScreenCast.OpenPipeWireRemote: %w", err)
	}
	pw := os.NewFile(uintptr(fd), "pipewire-remote")
	defer pw.Close()

	pipeline := fmt.Sprintf(
		"pipewiresrc fd=3 path=%d always-copy=true do-timestamp=true ! videorate drop-only=true ! video/x-raw,framerate=%d/1 ! videoconvert ! jpegenc quality=%d ! fdsink fd=1",
		streams[0].Node, p.opts.fps(), p.opts.quality())
	p.cmd = exec.Command(gst, append([]string{"-q"}, strings.Fields(strings.ReplaceAll(pipeline, "!", " ! "))...)...)
	p.cmd.ExtraFiles = []*os.File{pw}
	p.cmd.Stderr = &lockedWriter{mu: &p.mu, b: &p.stderr}
	out, err := p.cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := p.cmd.Start(); err != nil {
		return fmt.Errorf("start gst-launch-1.0: %w", err)
	}
	go p.pump(bufio.NewReaderSize(out, 1<<20))

	select {
	case <-time.After(15 * time.Second):
		return errors.New("no frames arrived from the screen-share stream")
	case <-p.done:
		return p.failure()
	case <-ctx.Done():
		return ctx.Err()
	case f := <-p.frames:
		// Keep it for the first Next call, unless pump already queued a
		// newer one (a blocking send would then hang forever).
		select {
		case p.frames <- f:
		default:
		}
		return nil
	}
}

type lockedWriter struct {
	mu *sync.Mutex
	b  *bytes.Buffer
}

func (w *lockedWriter) Write(b []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.b.Len() < 8192 {
		w.b.Write(b)
	}
	return len(b), nil
}

// pump reads JPEGs from the pipeline and keeps only the newest one.
func (p *portalSource) pump(r *bufio.Reader) {
	defer close(p.done)
	for {
		f, err := readJPEG(r)
		if err != nil {
			p.mu.Lock()
			p.err = err
			p.mu.Unlock()
			return
		}
		select {
		case p.frames <- f:
		default:
			select {
			case <-p.frames:
			default:
			}
			p.frames <- f
		}
	}
}

func (p *portalSource) failure() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	msg := strings.TrimSpace(p.stderr.String())
	if msg == "" && p.err != nil {
		msg = p.err.Error()
	}
	return fmt.Errorf("%w: GStreamer pipeline stopped: %s", ErrSourceEnded, msg)
}

func (p *portalSource) Next(ctx context.Context) ([]byte, error) {
	// Belt and braces for sources that ignore the pipeline's rate cap: never
	// deliver faster than --fps. Waiting here lets newer frames replace older
	// ones, so what we return is always the freshest.
	if err := p.pace.wait(ctx); err != nil {
		return nil, err
	}
	select {
	case f := <-p.frames:
		return postProcess(f, p.opts)
	case <-p.done:
		select { // deliver a frame that arrived just before the end
		case f := <-p.frames:
			return postProcess(f, p.opts)
		default:
		}
		return nil, p.failure()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (p *portalSource) Close() error {
	if p.cmd != nil && p.cmd.Process != nil {
		p.cmd.Process.Kill() //nolint:errcheck
		p.cmd.Wait()         //nolint:errcheck
	}
	if p.session != "" {
		p.conn.Object(portalDest, p.session).Call("org.freedesktop.portal.Session.Close", 0) //nolint:errcheck
	}
	return p.conn.Close()
}
