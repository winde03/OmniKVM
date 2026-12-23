package platform

import (
	"bytes"
	"fmt"
	"image"
	"image/jpeg"
	"sync"
	"testing"

	"omnikvm/internal/window"
)

// Fixed textured pattern, including edges and fine detail. Exercise nonzero
// origins and an input stride longer than the visible width as well.
func motionFixture(w, h int) *image.RGBA {
	m := image.NewRGBA(image.Rect(0, 0, w+8, h+6))
	for y := range m.Rect.Dy() {
		for x := range m.Rect.Dx() {
			i := m.PixOffset(x, y)
			m.Pix[i] = byte(x/5 + y/7 + (x*y>>5)&31)
			m.Pix[i+1] = byte(y/3 + ((x+5*y)/103&1)*120)
			m.Pix[i+2] = byte(x/13 + y/7 + (x^y)&31)
			m.Pix[i+3] = 255
		}
	}
	return m.SubImage(image.Rect(3, 2, w+3, h+2)).(*image.RGBA)
}

func checkMotionJPEG(t *testing.T, got []byte, want *image.YCbCr) {
	t.Helper()
	if len(got) == 0 || len(got) > window.MaxFrame {
		t.Fatalf("unexpected JPEG size %d", len(got))
	}
	decoded, err := jpeg.Decode(bytes.NewReader(got))
	if err != nil {
		t.Fatal(err)
	}
	actual := decoded.(*image.YCbCr)
	if actual.Rect != want.Rect || !bytes.Equal(actual.Y, want.Y) ||
		!bytes.Equal(actual.Cb, want.Cb) || !bytes.Equal(actual.Cr, want.Cr) {
		t.Fatal("JPEG differs from the serial encoder")
	}
}

func TestMotionJPEGStripes(t *testing.T) {
	for _, tc := range []struct{ w, h, q, n int }{
		{7, 17, 1, 2}, {23, 99, 100, 4}, {320, 240, 65, 3}, {457, 257, 88, 4}, {641, 359, 79, 2}, {1281, 721, 82, 4},
	} {
		img := motionFixture(tc.w, tc.h)
		ref, err := jpeg.Decode(bytes.NewReader(serialJPEG(img, tc.q)))
		if err != nil {
			t.Fatal(err)
		}
		got := stripedJPEG(img, tc.q, tc.n)
		if !bytes.Contains(got, []byte{0xff, 0xdd, 0, 4}) || !bytes.Contains(got, []byte{0xff, 0xd0}) {
			t.Fatal("did not exercise restart markers")
		}
		checkMotionJPEG(t, got, ref.(*image.YCbCr))
		checkMotionJPEG(t, encodeMotionJPEG(img, tc.q), ref.(*image.YCbCr))
	}
}

func TestMotionJPEGConcurrent(t *testing.T) {
	img := motionFixture(695, 435)
	ref, err := jpeg.Decode(bytes.NewReader(serialJPEG(img, 84)))
	if err != nil {
		t.Fatal(err)
	}
	var frames [8][]byte
	var wg sync.WaitGroup
	for i := range frames {
		wg.Go(func() { frames[i] = encodeMotionJPEG(img, 84) })
	}
	wg.Wait()
	if len(motionHelpers) != 0 {
		t.Fatal("leaked JPEG worker budget")
	}
	for _, f := range frames {
		checkMotionJPEG(t, f, ref.(*image.YCbCr))
	}
}

func TestMotionJPEGSize(t *testing.T) {
	if encodeMotionJPEG(nil, 80) != nil || encodeMotionJPEG(&image.RGBA{}, 80) != nil ||
		encodeMotionJPEG(&image.RGBA{Rect: image.Rect(0, 0, 8192, 4096)}, 80) != nil {
		t.Fatal("invalid dimensions accepted")
	}
	img := image.NewRGBA(image.Rect(0, 0, 2560, 1440))
	var x uint32 = 12345
	for i := range img.Pix {
		x = 1664525*x + 1013904223
		img.Pix[i] = byte(x >> 24)
	}
	if got := stripedJPEG(img, 100, 4); got != nil {
		t.Fatalf("oversized JPEG accepted (%d)", len(got))
	}
}

func BenchmarkMotionJPEG(b *testing.B) {
	for _, size := range []image.Point{{1280, 720}, {1920, 1080}} {
		img := motionFixture(size.X, size.Y)
		for _, test := range []struct {
			name   string
			encode func(*image.RGBA, int) []byte
		}{
			{"previousPNG", func(img *image.RGBA, _ int) []byte { return encodeWindowImage(img, true) }},
			{"serial", serialJPEG},
			{"motion", encodeMotionJPEG},
		} {
			b.Run(fmt.Sprintf("%dp/%s", size.Y, test.name), func(b *testing.B) {
				b.ReportAllocs()
				var data []byte
				for b.Loop() {
					data = test.encode(img, 82)
				}
				b.ReportMetric(float64(len(data)), "bytes/frame")
			})
		}
	}
}
