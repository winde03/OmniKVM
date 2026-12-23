package platform

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"testing"

	"omnikvm/internal/window"
)

// Alternating colored 1px strokes expose chroma bleed in a JPEG text surface.
func TestWindowImageQuality(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 5032, 40))
	for y := 0; y < 40; y++ {
		for x := 0; x < img.Rect.Dx(); x++ {
			c := color.RGBA{255, 255, 255, 255}
			if y%5 == 0 || x%3 == 0 {
				c = color.RGBA{byte(x), byte(y), byte(255 - x), 255}
			}
			img.SetRGBA(x, y, c)
		}
	}
	data := encodeWindowImage(img, true)
	var b bytes.Buffer
	if err := window.WriteFrame(&b, window.Frame{Image: data, Width: img.Rect.Dx(), Height: img.Rect.Dy(), Revision: 2}); err != nil {
		t.Fatal(err)
	}
	frame, err := window.ReadFrame(&b)
	if err != nil {
		t.Fatal(err)
	}
	got, err := png.Decode(bytes.NewReader(frame.Image))
	if err != nil || got.Bounds() != img.Bounds() {
		t.Fatalf("missing source pixels %v", err)
	}
	for y := 0; y < 40; y++ {
		for x := 0; x < img.Rect.Dx(); x++ {
			if got.At(x, y) != img.At(x, y) {
				t.Fatalf("pixel changed at %d,%d", x, y)
			}
		}
	}
	img = img.SubImage(image.Rect(0, 0, 500, 40)).(*image.RGBA)
	if _, err := jpeg.DecodeConfig(bytes.NewReader(encodeWindowImage(img, false))); err != nil {
		t.Fatal("legacy Mac needs JPEG", err)
	}
}
