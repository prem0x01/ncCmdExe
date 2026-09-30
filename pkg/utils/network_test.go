package utils

import (
	"image"
	"image/color"
	"testing"

	"github.com/kbinani/screenshot"
)

func TestIsBlankCaptureDetectsZeroedFrame(t *testing.T) {
	// This is exactly the failure mode found in a sandboxed X session with
	// no valid .Xauthority: the capture call reports success but returns a
	// fully transparent/zeroed buffer instead of real screen content.
	img := image.NewRGBA(image.Rect(0, 0, 100, 100))
	if !IsBlankCapture(img) {
		t.Error("IsBlankCapture(zeroed image) = false, want true")
	}
}

func TestIsBlankCaptureAllowsRealContent(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 100, 100))
	for y := 0; y < 100; y++ {
		for x := 0; x < 100; x++ {
			img.Set(x, y, color.RGBA{R: 255, G: 255, B: 255, A: 255})
		}
	}
	if IsBlankCapture(img) {
		t.Error("IsBlankCapture(opaque white image) = true, want false")
	}
}

func TestIsBlankCaptureAllowsSingleOpaquePixel(t *testing.T) {
	// A single opaque sample among otherwise-transparent pixels should
	// still be treated as real content, not a failed capture.
	img := image.NewRGBA(image.Rect(0, 0, 100, 100))
	img.Set(50, 50, color.RGBA{R: 10, G: 10, B: 10, A: 255})
	if IsBlankCapture(img) {
		t.Error("IsBlankCapture(mostly transparent with one opaque pixel) = true, want false")
	}
}

func TestIsBlankCaptureEmptyBounds(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 0, 0))
	if !IsBlankCapture(img) {
		t.Error("IsBlankCapture(zero-size image) = false, want true")
	}
}

// TestTakeScreenShotNoDisplay only asserts the no-display error path;
// it's skipped when a real display is present (e.g. running locally with
// a desktop session) since the capture path needs an actual screen.
func TestTakeScreenShotNoDisplay(t *testing.T) {
	if screenshot.NumActiveDisplays() > 0 {
		t.Skip("a display is active; this test only covers the headless error path")
	}
	_, err := TakeScreenShot(t.TempDir(), -1)
	if err == nil {
		t.Fatal("expected error with no active displays, got nil")
	}
}

func TestTakeScreenShotDisplayOutOfRange(t *testing.T) {
	n := screenshot.NumActiveDisplays()
	if n == 0 {
		t.Skip("no active displays to test an out-of-range index against")
	}
	_, err := TakeScreenShot(t.TempDir(), n) // one past the last valid index
	if err == nil {
		t.Fatal("expected error for out-of-range display index, got nil")
	}
}

// TestTakeScreenShotRejectsNonSentinelNegative is a regression test: only
// -1 is the documented "capture all displays" sentinel. Any other negative
// value used to fall through the same `display < 0` branch and silently
// capture everything instead of being rejected.
func TestTakeScreenShotRejectsNonSentinelNegative(t *testing.T) {
	if screenshot.NumActiveDisplays() == 0 {
		t.Skip("no active displays available")
	}
	_, err := TakeScreenShot(t.TempDir(), -2)
	if err == nil {
		t.Fatal("expected error for display=-2 (only -1 is a valid sentinel), got nil")
	}
}

func TestValidateDisplay(t *testing.T) {
	cases := []struct {
		name     string
		display  int
		n        int
		allowAll bool
		wantErr  bool
	}{
		{"in range", 1, 3, false, false},
		{"in range, allowAll irrelevant", 1, 3, true, false},
		{"at upper bound is out of range", 3, 3, false, true},
		{"negative rejected when allowAll false", -1, 3, false, true},
		{"sentinel -1 accepted when allowAll true", -1, 3, true, false},
		{"non-sentinel negative rejected even when allowAll true", -2, 3, true, true},
		{"zero n always rejects a non-sentinel index", 0, 0, false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateDisplay(tc.display, tc.n, tc.allowAll)
			if tc.wantErr && err == nil {
				t.Errorf("ValidateDisplay(%d, %d, %v) = nil, want error", tc.display, tc.n, tc.allowAll)
			}
			if !tc.wantErr && err != nil {
				t.Errorf("ValidateDisplay(%d, %d, %v) = %v, want nil", tc.display, tc.n, tc.allowAll, err)
			}
		})
	}
}
