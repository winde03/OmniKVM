package platform

import (
	"slices"
	"testing"

	"omnikvm/internal/window"
)

func TestDirectedRoute(t *testing.T) {
	for _, exposed := range []bool{false, true} {
		for _, posted := range []bool{false, true} {
			for _, kind := range []string{"down", "click"} {
				if directedRoute(kind, posted, exposed) == exposed {
					t.Fatalf("%s route did not follow hit test", kind)
				}
			}
			for _, kind := range []string{"up", "drag", "key", "text"} {
				if directedRoute(kind, posted, exposed) != posted {
					t.Fatalf("%s changed the input route", kind)
				}
			}
			for _, kind := range []string{"hover", "wheel"} {
				if directedRoute(kind, posted, exposed) != (posted || !exposed) {
					t.Fatalf("%s could hit an overlay", kind)
				}
			}
		}
	}
}

func TestDirectedBinding(t *testing.T) {
	d := directedFocus{}
	if !d.matches(directedFocus{}, 7, 8) || !d.matches(directedFocus{false, 7, 8}, 7, 8) {
		t.Fatal("background click or asynchronous focus rejected")
	}
	for _, now := range []directedFocus{{true, 7, 8}, {false, 7, 9}, {false, 7, 0}, {false, 6, 8}, {}} {
		if d.matches(now, 7, 8) {
			t.Fatalf("focus followed a new control, app or foreground change: %+v", now)
		}
	}
	d = directedFocus{true, 7, 8}
	if d.matches(directedFocus{false, 7, 8}, 7, 8) || d.matches(d, 0, 0) {
		t.Fatal("binding survived focus loss or invalid HWND")
	}
}

func TestDirectedMouse(t *testing.T) {
	for _, tc := range []struct {
		i    window.Input
		want []directedMessage
	}{
		{window.Input{Kind: "click", Mods: 3}, []directedMessage{{0x201, 13, 0x0002ffff}, {0x202, 12, 0x0002ffff}}},
		{window.Input{Kind: "down", Code: 1}, []directedMessage{{0x204, 2, 0x0002ffff}}},
		{window.Input{Kind: "drag", Code: 1, Mods: 1}, []directedMessage{{0x200, 6, 0x0002ffff}}},
		{window.Input{Kind: "up", Code: 1, Mods: 1}, []directedMessage{{0x205, 4, 0x0002ffff}}},
		{window.Input{Kind: "hover"}, []directedMessage{{0x200, 0, 0x0002ffff}}},
		{window.Input{Kind: "wheel", DY: 40, DX: 40, Mods: 2}, []directedMessage{{0x20a, 0x00780008, 0x0002ffff}, {0x20e, 0xff880008, 0x0002ffff}}},
		{window.Input{Kind: "wheel", DY: 32767, DX: 32767}, []directedMessage{{0x20a, 0x7fff0000, 0x0002ffff}, {0x20e, 0x80000000, 0x0002ffff}}},
		{window.Input{Kind: "down", Code: 2}, nil},
		{window.Input{Kind: "down", Mods: 4}, nil},
	} {
		if got := directedMouse(tc.i, -1, 2); !slices.Equal(got, tc.want) {
			t.Errorf("%+v: %+v", tc.i, got)
		}
		if directedMouse(tc.i, 32768, 2) != nil || directedMouse(tc.i, -1, -32769) != nil {
			t.Fatal("out-of-range packed coordinates")
		}
	}
	for _, kind := range []string{"down", "click", "drag", "up", "hover", "wheel", "text", "key"} {
		for held := 0; held <= 2; held++ {
			continuation := kind == "drag" || kind == "up"
			i := window.Input{Kind: kind, Code: 1}
			if directedGesture(i, held) != (continuation && held == 2 || !continuation && held == 0) {
				t.Errorf("gesture %s with held=%d", kind, held)
			}
		}
	}
}

func TestDirectedKeys(t *testing.T) {
	text := directedKeys(window.Input{Kind: "text", Text: "A中🙂"}, 0)
	if !slices.Equal(text, []directedMessage{{0x102, 'A', 1}, {0x102, '中', 1}, {0x102, 0xd83d, 1}, {0x102, 0xde42, 1}}) {
		t.Fatal("incorrect IME or surrogate pair", text)
	}
	for _, tc := range []struct {
		code   int
		scan   uint16
		vk, lp uintptr
	}{{36, 0x1c, 0xd, 0x1c0001}, {76, 0x11c, 0xd, 0x11c0001}, {123, 0x14b, 0x25, 0x14b0001}} {
		i := window.Input{Kind: "key", Code: tc.code}
		if got := directedKeys(i, tc.scan); !slices.Equal(got, []directedMessage{{0x100, tc.vk, tc.lp}, {0x101, tc.vk, tc.lp | 0xc0000000}}) {
			t.Fatal("key flags", got)
		}
	}
	for _, i := range []window.Input{
		{Kind: "key", Code: 48, Mods: 1}, {Kind: "key", Code: 8, Mods: 2}, {Kind: "key", Code: 53, Mods: 4},
		{Kind: "text", Text: "Hello", Mods: 2}, {Kind: "key", Code: 999}, {Kind: "release"},
	} {
		if directedKeys(i, 1) != nil {
			t.Fatal("unsupported posted shortcut", i)
		}
	}
}
