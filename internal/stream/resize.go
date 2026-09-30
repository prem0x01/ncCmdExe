package stream

import "image"

// scaleRGBA returns img resized to percent of its original dimensions using
// nearest-neighbor sampling. percent <= 0 or == 100 returns img unchanged —
// callers should treat "no scaling requested" as the common case and skip
// calling this at all, but it's also safe to call unconditionally.
//
// Nearest-neighbor (not a smoother filter) is deliberate: this runs on every
// streamed frame, so encode-time cost matters more than resample quality for
// a live screen share.
func scaleRGBA(img *image.RGBA, percent int) *image.RGBA {
	if percent <= 0 || percent == 100 {
		return img
	}

	srcBounds := img.Bounds()
	srcW, srcH := srcBounds.Dx(), srcBounds.Dy()
	dstW := srcW * percent / 100
	dstH := srcH * percent / 100
	if dstW < 1 {
		dstW = 1
	}
	if dstH < 1 {
		dstH = 1
	}

	// Use the *image.RGBA-specific RGBAAt/SetRGBA accessors rather than the
	// generic image.Image At()/Set() interface methods: this loop runs on
	// every streamed frame, and At()/Set() box the pixel through a
	// color.Color interface (plus a color-model conversion in Set) on every
	// call, which RGBAAt/SetRGBA skip entirely for a same-type copy.
	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	for y := 0; y < dstH; y++ {
		srcY := srcBounds.Min.Y + y*srcH/dstH
		for x := 0; x < dstW; x++ {
			srcX := srcBounds.Min.X + x*srcW/dstW
			dst.SetRGBA(x, y, img.RGBAAt(srcX, srcY))
		}
	}
	return dst
}
