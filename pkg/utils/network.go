package utils

import (
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"

	"github.com/kbinani/screenshot"
)

// IsBlankCapture reports whether every sampled pixel is fully transparent.
// Some X setups (e.g. an anonymous connection with no valid .Xauthority)
// report a successful grab for outputs they can't actually read and hand
// back a zeroed buffer instead of returning an error. Genuine on-screen
// content is always fully opaque, so an all-transparent sample is a
// reliable signal that the capture silently failed.
func IsBlankCapture(img image.Image) bool {
	b := img.Bounds()
	if b.Dx() == 0 || b.Dy() == 0 {
		return true
	}
	const steps = 20
	dx, dy := b.Dx()/steps, b.Dy()/steps
	if dx == 0 {
		dx = 1
	}
	if dy == 0 {
		dy = 1
	}
	for y := b.Min.Y; y < b.Max.Y; y += dy {
		for x := b.Min.X; x < b.Max.X; x += dx {
			if _, _, _, a := img.At(x, y).RGBA(); a != 0 {
				return false
			}
		}
	}
	return true
}

// ActiveDisplayCount returns the number of currently active displays.
// It exists so callers outside this package (e.g. CLI flag validation)
// don't need to depend on the underlying screenshot library directly.
func ActiveDisplayCount() int { return screenshot.NumActiveDisplays() }

// ValidateDisplay checks display against n, the number of active displays.
// If allowAll is true, display == -1 is always valid (meaning "every
// display"); any other negative value is always invalid regardless of
// allowAll — only -1 is a recognized sentinel, not "any negative number".
func ValidateDisplay(display, n int, allowAll bool) error {
	if allowAll && display == -1 {
		return nil
	}
	if display < 0 || display >= n {
		return fmt.Errorf("display %d out of range (found %d active display(s))", display, n)
	}
	return nil
}

// TakeScreenShot captures one PNG per active display into dir and returns
// their paths. Pass display -1 to capture every active display (the
// original behavior); pass a specific index to capture only that display.
func TakeScreenShot(dir string, display int) ([]string, error) {
	if dir == "" {
		dir = os.TempDir()
	}

	n := screenshot.NumActiveDisplays()
	if n <= 0 {
		return nil, fmt.Errorf("no active displays found (headless host or no display server?)")
	}
	if err := ValidateDisplay(display, n, true); err != nil {
		return nil, err
	}

	indices := []int{display}
	if display == -1 {
		indices = make([]int, n)
		for i := range indices {
			indices[i] = i
		}
	}

	var paths []string
	for _, i := range indices {
		bounds := screenshot.GetDisplayBounds(i)
		img, err := screenshot.CaptureRect(bounds)
		if err != nil {
			return paths, fmt.Errorf("capture display %d: %w", i, err)
		}
		if IsBlankCapture(img) {
			return paths, fmt.Errorf("capture display %d: got a blank/zeroed frame (possible X auth issue)", i)
		}

		path := filepath.Join(dir, fmt.Sprintf("screenshot-%d.png", i))
		f, err := os.Create(path)
		if err != nil {
			return paths, fmt.Errorf("create %s: %w", path, err)
		}

		if err := png.Encode(f, img); err != nil {
			f.Close()
			return paths, fmt.Errorf("encode %s: %w", path, err)
		}
		f.Close()

		paths = append(paths, path)
	}

	return paths, nil
}
