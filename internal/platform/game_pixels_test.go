package platform

import (
	"bytes"
	"testing"
)

func TestVideoNV12(t *testing.T) {
	for _, tc := range []struct {
		b, g, r, y, u, v byte
		lit              bool
	}{
		{0, 0, 0, 16, 128, 128, false}, {255, 255, 255, 235, 128, 128, true},
		{0, 0, 255, 63, 102, 240, true}, {255, 0, 0, 32, 240, 118, true},
		{0, 255, 0, 172, 42, 26, true},
	} {
		src := bytes.Repeat([]byte{tc.b, tc.g, tc.r, 255}, 15)
		dst := make([]byte, 6)
		if gameNV12(dst, src, 5, 3, 2, 2, make([]int, 2)) != tc.lit || !bytes.Equal(dst, []byte{tc.y, tc.y, tc.y, tc.y, tc.u, tc.v}) {
			t.Errorf("%+v: %v", tc, dst)
		}
		if gameNV12(dst, src[:len(src)-1], 5, 3, 2, 2, make([]int, 2)) || gameNV12(dst, src, 5, 3, 3, 2, make([]int, 3)) {
			t.Fatal("invalid buffer accepted")
		}
	}
}
func BenchmarkVideoNV12(b *testing.B) {
	const w, h = 1920, 1080
	src := bytes.Repeat([]byte{7, 23, 160, 255}, w*h)
	dst := make([]byte, w*h*3/2)
	xs := make([]int, w)
	b.ReportAllocs()
	for b.Loop() {
		gameNV12(dst, src, w, h, w, h, xs)
	}
}
