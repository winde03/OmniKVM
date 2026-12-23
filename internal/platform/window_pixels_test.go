package platform

import (
	"bytes"
	"fmt"
	"image/color"
	"testing"
)

func TestWindowPixels(t *testing.T) {
	for _, tc := range []struct{ w, h, limit int }{
		{1, 1, 1}, {1920, 1080, 1920}, {16384, 2, 8191}, {16383, 1, 2},
		{1080, 1920, 1280}, {1366, 768, 1024}, {3, 83, 4}, {47, 75, 1},
		{8192, 4, 4096}, {1007, 1001, 1006}, {1920, 1080, 1280},
	} {
		w, h, l := tc.w, tc.h, tc.limit
		t.Run(fmt.Sprintf("%dx%d_%d", w, h, l), func(t *testing.T) {
			raw := make([]byte, 4*w*h)
			for i := range raw {
				raw[i] = byte(i*17 + i/251 + 3)
			}
			// An odd buffer offset is safe, even with word-oriented loads.
			storage := append(append([]byte{0xaa}, raw...), 0xbb)
			img := fromBGRA(storage[1:len(storage)-1], w, h, l)
			width, height := w, h
			if s := max(w, h); s > l {
				width, height = max(1, w*l/s), max(1, h*l/s)
			}
			if img == nil || img.Rect.Dx() != width || img.Rect.Dy() != height || img.Stride != width*4 || &img.Pix[0] != &storage[1] || cap(img.Pix) != 4*width*height {
				t.Fatal("invalid image geometry or unexpected pixel copy")
			}
			if storage[0] != 0xaa || storage[len(storage)-1] != 0xbb || !bytes.Equal(storage[1+len(img.Pix):len(storage)-1], raw[len(img.Pix):]) {
				t.Fatal("wrote outside scaled output")
			}
			for y := range height {
				for x := range width {
					src := 4 * ((y*h/height)*w + x*w/width)
					want := color.RGBA{R: raw[src+2], G: raw[src+1], B: raw[src], A: 255}
					if got := img.RGBAAt(x, y); got != want {
						t.Fatalf("at (%d,%d), got %v want %v", x, y, got, want)
					}
				}
			}
		})
	}
}
func TestWindowPixelsRejectBlankAndInvalid(t *testing.T) {
	for _, l := range []int{1, 4, 8} {
		if fromBGRA(bytes.Repeat([]byte{0, 0, 0, 255}, 16), 4, 4, l) != nil {
			t.Fatal("accepted blank DIB")
		}
	}
	for _, tc := range []struct{ w, h, limit int }{{0, 1, 2}, {1, 1, 0}, {2, 1, 4}, {1, -1, 7}, {16385, 1, 1000}} {
		if fromBGRA([]byte{1, 2, 3, 4}, tc.w, tc.h, tc.limit) != nil {
			t.Fatal("accepted malformed DIB")
		}
	}
}
func BenchmarkWindowPixels(b *testing.B) {
	for _, tc := range []struct{ w, h, limit int }{{1920, 1080, 1920}, {1920, 1080, 1280}, {3840, 2160, 1280}} {
		b.Run(fmt.Sprintf("%dx%d_%d", tc.w, tc.h, tc.limit), func(b *testing.B) {
			raw := bytes.Repeat([]byte{0x17, 0x88, 0xcc, 0xff}, tc.w*tc.h)
			b.ReportAllocs()
			for b.Loop() {
				if fromBGRA(raw, tc.w, tc.h, tc.limit) == nil {
					b.Fatal("bad image")
				}
			}
		})
	}
}
