package stream

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"io"
	"os"
	"time"
)

// Source produces JPEG frames of the screen.
type Source interface {
	// Next returns the next frame. It may block until the screen changes.
	Next(ctx context.Context) ([]byte, error)
	Close() error
}

// pollSource takes a fresh screenshot per frame (X11, Windows, macOS).
type pollSource struct {
	opts CaptureOptions
	pace pacer
}

// pacer spaces calls at least interval apart.
type pacer struct {
	interval time.Duration
	last     time.Time
}

func newPacer(fps int) pacer { return pacer{interval: time.Second / time.Duration(fps)} }

// wait blocks until the next frame is due or ctx ends.
func (p *pacer) wait(ctx context.Context) error {
	if d := time.Until(p.last.Add(p.interval)); d > 0 {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-t.C:
		case <-ctx.Done():
		}
	}
	p.last = time.Now()
	return ctx.Err()
}

func (p *pollSource) Next(ctx context.Context) ([]byte, error) {
	if err := p.pace.wait(ctx); err != nil {
		return nil, err
	}
	return CaptureJPEG(p.opts)
}
func (*pollSource) Close() error { return nil }

// ErrNeedsSilentCapture is wrapped by NewSource when the session is Wayland and
// the silent PipeWire capture cannot be used.
var ErrNeedsSilentCapture = errors.New("silent screen capture unavailable")

// ErrSourceEnded is wrapped by Next when the source is finished for good, for
// example because the user stopped sharing the screen. Retrying cannot help.
var ErrSourceEnded = errors.New("screen capture ended")

// NewSource picks the capture method. On Wayland the only screenshot API the
// desktop offers plays the shutter sound and flashes on every frame, so the
// default there is the ScreenCast portal (what screen sharing uses). If that
// is unavailable, NewSource fails unless opts.AllowScreenshots is set.
func NewSource(ctx context.Context, opts CaptureOptions) (Source, error) {
	if os.Getenv("XDG_SESSION_TYPE") == "wayland" {
		src, err := newPortalSource(ctx, opts)
		if err == nil {
			return src, nil
		}
		if !opts.AllowScreenshots {
			return nil, fmt.Errorf("%w: %v\n"+
				"  Taking screenshots instead would play the shutter sound and flash on every frame.\n"+
				"  Install GStreamer with the PipeWire plugin (gst-launch-1.0, pipewiresrc, jpegenc), or\n"+
				"  pass --stream-fallback to accept the noisy screenshot method", ErrNeedsSilentCapture, err)
		}
	}
	if opts.Region != nil {
		if err := validateRegion(*opts.Region); err != nil {
			return nil, err
		}
	}
	return &pollSource{opts: opts, pace: newPacer(opts.fps())}, nil
}

// readJPEG reads one complete JPEG image from r. It walks the marker
// structure rather than searching for the end marker, because 0xFFD9 can
// legitimately appear inside table data.
func readJPEG(r *bufio.Reader) ([]byte, error) {
	var out bytes.Buffer
	// Find SOI, discarding anything before it.
	var prev byte
	for {
		b, err := r.ReadByte()
		if err != nil {
			return nil, err
		}
		if prev == 0xFF && b == 0xD8 {
			out.Write([]byte{0xFF, 0xD8})
			break
		}
		prev = b
	}
	pending := byte(0) // marker already consumed by copyEntropy
	for {
		m := pending
		pending = 0
		if m == 0 {
			var err error
			if m, err = nextMarker(r, &out); err != nil {
				return nil, err
			}
		}
		switch {
		case m == 0xD9: // EOI
			return out.Bytes(), nil
		case m == 0x01 || (m >= 0xD0 && m <= 0xD8):
			continue // no length
		}
		var l [2]byte
		if _, err := io.ReadFull(r, l[:]); err != nil {
			return nil, err
		}
		n := int(l[0])<<8 | int(l[1])
		if n < 2 {
			return nil, fmt.Errorf("bad JPEG segment length %d", n)
		}
		out.Write(l[:])
		if _, err := io.CopyN(&out, r, int64(n-2)); err != nil {
			return nil, err
		}
		if m == 0xDA { // SOS: entropy-coded data follows
			next, err := copyEntropy(r, &out)
			if err != nil {
				return nil, err
			}
			out.Write([]byte{0xFF, next})
			pending = next
		}
		if out.Len() > 64<<20 {
			return nil, fmt.Errorf("JPEG frame too large")
		}
	}
}

// nextMarker reads FF xx (skipping fill bytes), writes it to out and returns xx.
func nextMarker(r *bufio.Reader, out *bytes.Buffer) (byte, error) {
	b, err := r.ReadByte()
	if err != nil {
		return 0, err
	}
	if b != 0xFF {
		return 0, fmt.Errorf("expected JPEG marker, got 0x%02x", b)
	}
	for {
		m, err := r.ReadByte()
		if err != nil {
			return 0, err
		}
		if m != 0xFF {
			out.Write([]byte{0xFF, m})
			return m, nil
		}
	}
}

// copyEntropy copies entropy-coded scan data to out and returns the next real
// marker (already consumed; the caller records it). FF00 and the restart
// markers FFD0-FFD7 belong to the data.
func copyEntropy(r *bufio.Reader, out *bytes.Buffer) (byte, error) {
	for {
		b, err := r.ReadByte()
		if err != nil {
			return 0, err
		}
		if b != 0xFF {
			out.WriteByte(b)
			continue
		}
		for { // skip fill bytes, then look at the marker code
			m, err := r.ReadByte()
			if err != nil {
				return 0, err
			}
			if m == 0xFF {
				continue
			}
			if m == 0x00 || (m >= 0xD0 && m <= 0xD7) {
				out.Write([]byte{0xFF, m})
				break
			}
			return m, nil
		}
	}
}

// postProcess applies Region and Scale to a JPEG frame from a source that
// cannot do it natively. It returns the input unchanged when neither is set.
func postProcess(frame []byte, opts CaptureOptions) ([]byte, error) {
	if opts.Region == nil && (opts.Scale <= 0 || opts.Scale == 100) {
		return frame, nil
	}
	img, err := jpeg.Decode(bytes.NewReader(frame))
	if err != nil {
		return nil, err
	}
	rgba := image.NewRGBA(img.Bounds())
	draw.Draw(rgba, rgba.Bounds(), img, img.Bounds().Min, draw.Src)
	var out image.Image = rgba
	if opts.Region != nil {
		r := opts.Region.Intersect(rgba.Bounds())
		if r.Empty() {
			return nil, fmt.Errorf("region lies outside the captured screen")
		}
		out = rgba.SubImage(r)
	}
	cropped := image.NewRGBA(image.Rect(0, 0, out.Bounds().Dx(), out.Bounds().Dy()))
	draw.Draw(cropped, cropped.Bounds(), out, out.Bounds().Min, draw.Src)
	scaled := scaleRGBA(cropped, opts.Scale)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, scaled, &jpeg.Options{Quality: opts.quality()}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
