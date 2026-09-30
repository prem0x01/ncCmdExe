package stream

import (
	"image"
	"image/color"
	"testing"
)

func solidImage(w, h int, c color.RGBA) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, c)
		}
	}
	return img
}

func TestScaleRGBADimensions(t *testing.T) {
	cases := []struct {
		name          string
		w, h, percent int
		wantW, wantH  int
	}{
		{"50 percent", 200, 100, 50, 100, 50},
		{"25 percent", 400, 200, 25, 100, 50},
		{"odd dimensions rounds down", 101, 101, 50, 50, 50},
		{"tiny result clamped to 1px", 10, 10, 1, 1, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := solidImage(tc.w, tc.h, color.RGBA{R: 10, G: 20, B: 30, A: 255})
			got := scaleRGBA(src, tc.percent)
			if got.Bounds().Dx() != tc.wantW || got.Bounds().Dy() != tc.wantH {
				t.Errorf("scaleRGBA(%dx%d, %d%%) size = %dx%d, want %dx%d",
					tc.w, tc.h, tc.percent, got.Bounds().Dx(), got.Bounds().Dy(), tc.wantW, tc.wantH)
			}
		})
	}
}

func TestScaleRGBANoOpCases(t *testing.T) {
	src := solidImage(50, 50, color.RGBA{R: 1, G: 2, B: 3, A: 255})
	for _, percent := range []int{0, -1, 100} {
		got := scaleRGBA(src, percent)
		if got != src {
			t.Errorf("scaleRGBA(img, %d) should return the same image unchanged, got a different pointer", percent)
		}
	}
}

func TestScaleRGBAPreservesColor(t *testing.T) {
	want := color.RGBA{R: 200, G: 50, B: 25, A: 255}
	src := solidImage(300, 300, want)
	got := scaleRGBA(src, 33)

	if got.Bounds().Dx() == 0 || got.Bounds().Dy() == 0 {
		t.Fatal("scaled image has zero bounds")
	}
	r, g, b, a := got.At(got.Bounds().Dx()/2, got.Bounds().Dy()/2).RGBA()
	gotColor := color.RGBA{R: uint8(r >> 8), G: uint8(g >> 8), B: uint8(b >> 8), A: uint8(a >> 8)}
	if gotColor != want {
		t.Errorf("center pixel after scale = %v, want %v", gotColor, want)
	}
}

func TestScaleRGBAUpscale(t *testing.T) {
	src := solidImage(10, 10, color.RGBA{R: 5, G: 5, B: 5, A: 255})
	got := scaleRGBA(src, 200)
	if got.Bounds().Dx() != 20 || got.Bounds().Dy() != 20 {
		t.Errorf("upscale 10x10 by 200%% = %dx%d, want 20x20", got.Bounds().Dx(), got.Bounds().Dy())
	}
}
