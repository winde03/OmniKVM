package platform

import (
	"testing"
	"unsafe"
)

// No test posts real input or opens the user's clipboard.
func TestWindowsABI(t *testing.T) {
	if unsafe.Sizeof(input{}) != 40 || unsafe.Offsetof(input{}.mouse) != 8 ||
		unsafe.Sizeof(mouseInput{}) != 32 || unsafe.Sizeof(keyInput{}) != 24 ||
		unsafe.Sizeof(monitorInfo{}) != 104 || unsafe.Sizeof(devMode{}) != 220 ||
		unsafe.Offsetof(devMode{}.orientation) != 84 || unsafe.Sizeof(windowClass{}) != 80 ||
		unsafe.Sizeof(notifyIcon{}) != 976 || unsafe.Sizeof(windowMessage{}) != 48 {
		t.Fatal("unexpected Win32 64-bit ABI")
	}
}

func TestDesktopCoordinates(t *testing.T) {
	const origin = -1440
	for _, w := range []int{1, 1080, 1440, 1920, 2560, 3440, 3840, 5760, 7680, 11040, 15360} {
		for p := origin - 10; p < origin+w+10; p++ {
			got := int(absolute(p, origin, w))*w/65536 + origin
			if got != min(max(p, origin), origin+w-1) {
				t.Fatalf("width %d: %d mapped to %d", w, p, got)
			}
		}
	}
}

func TestMacToPC(t *testing.T) {
	for _, tcase := range []struct {
		code            int
		native, swapped uint16
	}{
		{-1, 0, 0}, {128, 0, 0}, {0, 0x1e, 0x1e}, {8, 0x2e, 0x2e},
		{55, 0x15b, 0x1d}, {54, 0x15c, 0x11d}, {59, 0x1d, 0x15b}, {62, 0x11d, 0x15c},
		{36, 0x1c, 0x1c}, {76, 0x11c, 0x11c}, {123, 0x14b, 0x14b}, {83, 0x4f, 0x4f},
	} {
		if scanCode(tcase.code, false) != tcase.native || scanCode(tcase.code, true) != tcase.swapped {
			t.Fatalf("unexpected key mapping for macOS %d", tcase.code)
		}
	}
}
