package stream

import (
	"image"
	"strings"
	"testing"
)

// validateRegion is checked independent of display state/CaptureJPEG's
// NumActiveDisplays gate, so these run correctly even in a headless CI
// environment with zero active displays.

func TestValidateRegionRejectsNonPositiveDimensions(t *testing.T) {
	cases := []image.Rectangle{
		image.Rect(0, 0, 0, 100),
		image.Rect(0, 0, 100, 0),
		image.Rect(100, 100, 100, 100),
	}
	for _, r := range cases {
		if err := validateRegion(r); err == nil {
			t.Errorf("validateRegion(%v): expected error for non-positive dimensions, got nil", r)
		}
	}
}

func TestValidateRegionRejectsOversized(t *testing.T) {
	// This is the regression case: an oversized region used to reach
	// screenshot.CaptureRect unchecked, forcing a huge allocation before
	// the library ever checked whether the rect overlapped a real display.
	r := image.Rect(0, 0, 60000, 60000)
	err := validateRegion(r)
	if err == nil {
		t.Fatal("expected error for a 60000x60000 region, got nil")
	}
	if !strings.Contains(err.Error(), "exceeds maximum") {
		t.Errorf("error = %v, want mention of exceeding the maximum dimension", err)
	}
}

func TestValidateRegionAllowsReasonableSize(t *testing.T) {
	if err := validateRegion(image.Rect(0, 0, 1920, 1080)); err != nil {
		t.Errorf("validateRegion(1920x1080) = %v, want nil", err)
	}
	if err := validateRegion(image.Rect(-1920, 0, 0, 1080)); err != nil {
		t.Errorf("validateRegion with negative origin = %v, want nil (origin can be negative for non-primary monitors)", err)
	}
}

func TestValidateRegionAllowsExactlyMaxDim(t *testing.T) {
	r := image.Rect(0, 0, MaxRegionDim, MaxRegionDim)
	if err := validateRegion(r); err != nil {
		t.Errorf("validateRegion at exactly MaxRegionDim = %v, want nil", err)
	}
}

func TestCaptureJPEGRejectsOversizedRegionBeforeTouchingDisplay(t *testing.T) {
	// This must return the region-size error regardless of how many
	// displays are active (including zero, e.g. in headless CI) — region
	// shape is validated before CaptureJPEG ever calls NumActiveDisplays.
	huge := image.Rect(0, 0, 100000, 100000)
	_, err := CaptureJPEG(CaptureOptions{Region: &huge})
	if err == nil {
		t.Fatal("expected error for oversized region, got nil")
	}
	if !strings.Contains(err.Error(), "exceeds maximum") {
		t.Errorf("error = %v, want mention of exceeding the maximum dimension", err)
	}
}

func TestCaptureJPEGRejectsDegenerateRegionBeforeTouchingDisplay(t *testing.T) {
	zero := image.Rect(0, 0, 0, 0)
	_, err := CaptureJPEG(CaptureOptions{Region: &zero})
	if err == nil {
		t.Fatal("expected error for a zero-size region, got nil")
	}
}
