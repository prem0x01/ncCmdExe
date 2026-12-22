// Package stream captures the primary display as JPEG-encoded bytes.
package stream

import (
	"bytes"
	"fmt"
	"image"
	"image/jpeg"
	"sync"

	"github.com/kbinani/screenshot"
	"github.com/prem0x01/ncCmdExe/pkg/utils"
)

// Quality is the JPEG quality used when encoding frames (1-100).
// Lower values produce smaller frames (less bandwidth) at the cost of detail.
// 60 is a good balance for screen streaming.
var Quality = 60

// bufPool recycles encode buffers to avoid per-frame heap allocations.
var bufPool = sync.Pool{
	New: func() any { return new(bytes.Buffer) },
}

// CaptureOptions controls what CaptureJPEG grabs and at what size.
// The zero value captures display 0 at native resolution — the same
// behavior CaptureJPEG had before these options existed.
type CaptureOptions struct {
	Display int              // display index to capture; ignored if Region is set
	Region  *image.Rectangle // absolute virtual-screen rect; overrides Display when set
	Scale   int              // percent of native resolution, e.g. 50; 0 or 100 means no scaling

	// AllowScreenshots lets Wayland sessions fall back to per-frame
	// screenshots (shutter sound and flash) when silent capture is unavailable.
	AllowScreenshots bool
}

// MaxRegionDim caps a single Region dimension (width or height). Without
// this, an oversized or typo'd region reaches screenshot.CaptureRect
// unchecked — the underlying library allocates the full requested buffer
// before it ever checks whether the rect overlaps a real display, so a
// large-but-representable size (tens of GB) can OOM-kill the whole process
// on the first captured frame. 16384 comfortably covers any real display
// (8K is 7680x4320) with headroom for stitched multi-monitor layouts.
const MaxRegionDim = 16384

// validateRegion checks a Region rect independent of display state, so it
// can be validated (and tested) without a running X session.
func validateRegion(r image.Rectangle) error {
	if r.Dx() <= 0 || r.Dy() <= 0 {
		return fmt.Errorf("region must have positive width/height, got %dx%d", r.Dx(), r.Dy())
	}
	if r.Dx() > MaxRegionDim || r.Dy() > MaxRegionDim {
		return fmt.Errorf("region %dx%d exceeds maximum supported dimension of %dpx", r.Dx(), r.Dy(), MaxRegionDim)
	}
	return nil
}

// CaptureJPEG grabs a frame per opts and returns a JPEG-encoded snapshot.
// The caller owns the returned slice.
func CaptureJPEG(opts CaptureOptions) ([]byte, error) {
	if opts.Region != nil {
		if err := validateRegion(*opts.Region); err != nil {
			return nil, err
		}
	}

	n := screenshot.NumActiveDisplays()
	if n == 0 {
		return nil, fmt.Errorf("no active displays found (headless?)")
	}

	var bounds image.Rectangle
	if opts.Region != nil {
		bounds = *opts.Region
	} else {
		if err := utils.ValidateDisplay(opts.Display, n, false); err != nil {
			return nil, err
		}
		bounds = screenshot.GetDisplayBounds(opts.Display)
	}

	img, err := screenshot.CaptureRect(bounds)
	if err != nil {
		return nil, fmt.Errorf("capture: %w", err)
	}
	if utils.IsBlankCapture(img) {
		return nil, fmt.Errorf("capture: got a blank/zeroed frame (possible X auth issue)")
	}

	// scaleRGBA already no-ops for Scale<=0 or ==100; no need to guard here too.
	img = scaleRGBA(img, opts.Scale)

	buf := bufPool.Get().(*bytes.Buffer)
	buf.Reset()
	defer bufPool.Put(buf)

	if err := jpeg.Encode(buf, img, &jpeg.Options{Quality: Quality}); err != nil {
		return nil, fmt.Errorf("encode: %w", err)
	}

	// Return a copy so the caller is independent of the pooled buffer.
	out := make([]byte, buf.Len())
	copy(out, buf.Bytes())
	return out, nil
}
