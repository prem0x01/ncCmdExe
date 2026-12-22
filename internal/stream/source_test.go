package stream

import (
	"bufio"
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"testing"
	"time"
)

func testJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{uint8(x * 7), uint8(y * 5), uint8(x ^ y), 255})
		}
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: 80}); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestReadJPEGSplitsConcatenatedFrames(t *testing.T) {
	a, b, c := testJPEG(t, 64, 48), testJPEG(t, 33, 17), testJPEG(t, 200, 100)
	stream := bytes.Join([][]byte{{0x00, 0x01}, a, b, c}, nil) // leading junk is skipped
	r := bufio.NewReader(bytes.NewReader(stream))
	for i, want := range [][]byte{a, b, c} {
		got, err := readJPEG(r)
		if err != nil {
			t.Fatalf("frame %d: %v", i, err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("frame %d differs (%d vs %d bytes)", i, len(got), len(want))
		}
		if _, err := jpeg.Decode(bytes.NewReader(got)); err != nil {
			t.Fatalf("frame %d does not decode: %v", i, err)
		}
	}
	if _, err := readJPEG(r); err != io.EOF {
		t.Fatalf("want EOF after the last frame, got %v", err)
	}
}

func TestReadJPEGTruncated(t *testing.T) {
	a := testJPEG(t, 64, 48)
	if _, err := readJPEG(bufio.NewReader(bytes.NewReader(a[:len(a)/2]))); err == nil {
		t.Fatal("truncated frame must be an error")
	}
}

func TestReadJPEGByteAtATime(t *testing.T) {
	a := testJPEG(t, 40, 40)
	got, err := readJPEG(bufio.NewReaderSize(&oneByte{r: bytes.NewReader(a)}, 16))
	if err != nil || !bytes.Equal(got, a) {
		t.Fatalf("err=%v equal=%v", err, bytes.Equal(got, a))
	}
}

type oneByte struct{ r io.Reader }

func (o *oneByte) Read(p []byte) (int, error) { return o.r.Read(p[:1]) }

func TestPostProcess(t *testing.T) {
	src := testJPEG(t, 200, 100)
	same, err := postProcess(src, CaptureOptions{})
	if err != nil || !bytes.Equal(same, src) {
		t.Fatal("no region/scale must pass the frame through untouched")
	}
	r := image.Rect(10, 10, 110, 60)
	out, err := postProcess(src, CaptureOptions{Region: &r, Scale: 50})
	if err != nil {
		t.Fatal(err)
	}
	img, err := jpeg.Decode(bytes.NewReader(out))
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != 50 || b.Dy() != 25 {
		t.Fatalf("got %dx%d, want 50x25", b.Dx(), b.Dy())
	}
	off := image.Rect(500, 500, 600, 600)
	if _, err := postProcess(src, CaptureOptions{Region: &off}); err == nil {
		t.Fatal("region outside the screen must be rejected")
	}
}

func TestNewSourceWaylandWithoutPortalFailsLoudly(t *testing.T) {
	t.Setenv("XDG_SESSION_TYPE", "wayland")
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/nonexistent/bus")
	_, err := NewSource(context.Background(), CaptureOptions{})
	if err == nil || !bytes.Contains([]byte(err.Error()), []byte("--stream-fallback")) {
		t.Fatalf("want an error pointing at --stream-fallback, got %v", err)
	}
}

func TestPacer(t *testing.T) {
	p := newPacer(50) // 20ms apart
	start := time.Now()
	for i := 0; i < 6; i++ { // the first call is free
		if err := p.wait(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if d := time.Since(start); d < 100*time.Millisecond {
		t.Errorf("6 frames at 50 fps took %v, want at least 100ms", d)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := p.wait(ctx); err == nil {
		t.Error("a cancelled context must stop the wait")
	}
}

func TestQualityOptionChangesSize(t *testing.T) {
	src := testJPEG(t, 400, 300)
	size := func(q int) int {
		out, err := postProcess(src, CaptureOptions{Scale: 50, Quality: q})
		if err != nil {
			t.Fatal(err)
		}
		return len(out)
	}
	if lo, hi := size(20), size(90); lo >= hi {
		t.Errorf("quality 20 gave %d bytes, quality 90 gave %d", lo, hi)
	}
}
