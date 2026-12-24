package wincapture

import (
	"bytes"
	"math"
	"testing"
	"unsafe"
)

func TestCaptureLayouts(t *testing.T) {
	if unsafe.Sizeof(rect{}) != 16 || unsafe.Sizeof(size{}) != 8 || unsafe.Sizeof(box{}) != 24 || unsafe.Sizeof(textureDesc{}) != 44 {
		t.Fatal("unexpected Windows ABI")
	}
	if (size{1920, 1080}).packed() != uintptr(1080)<<32|1920 {
		t.Fatal("invalid SizeInt32 register layout")
	}
	for _, s := range []size{{0, 1}, {-1, 7}, {8, 0}, {math.MaxInt32, 1}, {4097, 4096}, {1, 16385}} {
		if s.valid() || mappedBytes(s, 8192) != 0 {
			t.Fatal(s)
		}
	}
}

func TestWindowClientCrop(t *testing.T) {
	client := size{1920, 1080}
	for _, tc := range []struct {
		name  string
		frame size
		x, y  int32
		outer rect
		want  box
	}{
		{"borderless", client, 0, 0, rect{0, 0, 1920, 1080}, box{0, 0, 0, 1920, 1080, 1}},
		{"secondary monitor", size{1922, 1112}, -1920, -1080, rect{-1921, -1111, 1, 1}, box{1, 31, 0, 1921, 1111, 1}},
		{"virtual borders", size{1936, 1119}, 8, 31, rect{0, 0, 1936, 1119}, box{8, 31, 0, 1928, 1111, 1}},
		{"resize", client, 0, 0, rect{0, 0, 1919, 1080}, box{}},
		{"cropped left", client, -1, 0, rect{0, 0, 1920, 1080}, box{}},
		{"cropped bottom", client, 0, 1, rect{0, 0, 1920, 1080}, box{}},
		{"overflow", client, math.MaxInt32, 0, rect{math.MinInt32, 0, math.MinInt32 + 1920, 1080}, box{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := crop(tc.frame, client, tc.x, tc.y, tc.outer)
			if ok != (tc.want != box{}) || got != tc.want {
				t.Fatal(got, ok)
			}
		})
	}
}

func TestTextureBounds(t *testing.T) {
	client := size{1280, 720}
	b := box{1, 30, 0, 1281, 750, 1}
	valid := textureDesc{width: 1282, height: 751, mips: 1, array: 1, format: bgra8, samples: 1}
	if !valid.canCopy(b, client) {
		t.Fatal("rejected valid client texture")
	}
	for _, field := range []string{"width", "height", "array", "mips", "samples", "format", "quality"} {
		d := valid
		switch field {
		case "width":
			d.width = b.right - 1
		case "height":
			d.height = b.bottom - 1
		case "array":
			d.array = 2
		case "mips":
			d.mips = 0
		case "samples":
			d.samples = 2
		case "format":
			d.format = 28
		case "quality":
			d.quality = 1
		}
		if d.canCopy(b, client) {
			t.Fatal(field)
		}
	}
	if valid.canCopy(b, size{1279, 720}) {
		t.Fatal("accepted oversized source")
	}
}

func TestMappedRows(t *testing.T) {
	var scratch []byte
	s := size{1, 2}
	src := []byte{1, 2, 3, 4, 99, 99, 99, 99, 5, 6, 7, 8}
	want := []byte{1, 2, 3, 4, 5, 6, 7, 8}
	got := compactRows(src, s, 8, &scratch)
	if !bytes.Equal(got, want) || len(got) != cap(got) {
		t.Fatal("row padding exposed", got)
	}
	if &got[0] != &compactRows(src, s, 8, &scratch)[0] {
		t.Fatal("did not reuse scratch")
	}
	tight := compactRows(want, s, 4, &scratch)
	if !bytes.Equal(tight, want) || &tight[0] != &want[0] {
		t.Fatal("unnecessary copy")
	}
	if compactRows(src[:11], s, 8, &scratch) != nil {
		t.Fatal("truncated final row")
	}
	for _, bad := range []uint32{0, 1, 3, 1<<20 + 1, math.MaxUint32} {
		if compactRows(src, s, bad, &scratch) != nil {
			t.Fatal(bad)
		}
	}
}
