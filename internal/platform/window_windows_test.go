package platform

import (
	"testing"
	"time"
	"unsafe"

	"omnikvm/internal/window"
)

func TestSharedWindowUnarmedMouse(t *testing.T) {
	s := &sharedWindow{}
	for _, kind := range []string{"hover", "wheel"} {
		if s.Apply(window.Input{Kind: kind, Revision: 1, DY: 1}) != nil || s.armed {
			t.Fatalf("unarmed %s was not ignored", kind)
		}
	}
	s.armed = true
	s.focus = controlFocus{pinned: 20}
	s.Apply(window.Input{Kind: "release"})
	if s.armed || s.focus != (controlFocus{}) {
		t.Fatal("release retained the target child")
	}
}

// These tests exercise formatting and policy only. None calls PrintWindow,
// reads the foreground window, moves the mouse, or injects an OS event.
func TestSharedWindowABI(t *testing.T) {
	if unsafe.Sizeof(guiThreadInfo{}) != 72 || unsafe.Offsetof(guiThreadInfo{}.moveSize) != 40 ||
		unsafe.Sizeof(dibHeader{}) != 40 || unsafe.Offsetof(dibHeader{}.bits) != 14 {
		t.Fatal("unexpected 64-bit window capture ABI")
	}
	for _, p := range []point{{-3840, -2160}, {-1, 100}, {2048, -7}, {0, 0}} {
		n := packedPoint(int(p.x), int(p.y))
		if int32(n) != p.x || int32(n>>32) != p.y {
			t.Fatalf("packed %v as %x", p, n)
		}
	}
}

func TestSharedWindowMove(t *testing.T) {
	d := windowDrag{start: point{200, 110}, bounds: rect{100, 100, 900, 700}}
	moved := rect{100, 400, 900, 1000}
	resized := rect{100, 100, 900, 940}
	for _, tc := range []struct {
		name                  string
		pos                   point
		after                 rect
		moving, caption, want bool
	}{
		{"move", point{200, 410}, moved, true, false, true},
		{"custom caption", point{200, 410}, moved, false, false, true},
		{"outline only", point{200, 410}, d.bounds, true, true, true},
		{"title click", point{200, 111}, d.bounds, true, true, false},
		{"file drag", point{200, 410}, d.bounds, false, false, false},
		{"text drag", point{200, 410}, d.bounds, false, true, false},
		{"resize", point{200, 410}, resized, true, false, false},
		{"outline resize", point{200, 410}, d.bounds, true, false, false},
		{"unrelated layout", point{350, 200}, moved, false, false, false},
	} {
		if got := d.moved(tc.pos, tc.after, tc.moving, tc.caption); got != tc.want {
			t.Errorf("%s: %t", tc.name, got)
		}
	}
	d.maximized = true
	if !d.moved(point{200, 410}, rect{110, 395, 510, 800}, true, false) {
		t.Fatal("restore from maximized")
	}
}

func TestSharedWindowPixels(t *testing.T) {
	buf := []byte{1, 2, 3, 0, 4, 5, 6, 1, 7, 8, 9, 2, 10, 11, 12, 3}
	img := fromBGRA(buf, 2, 2, 4096)
	if img == nil || img.RGBAAt(0, 0).R != 3 || img.RGBAAt(1, 0).G != 5 || img.RGBAAt(1, 1).B != 10 || img.RGBAAt(0, 1).A != 255 {
		t.Fatal("BGRA conversion")
	}
	if fromBGRA(make([]byte, 16), 2, 2, 4096) != nil {
		t.Fatal("blank output treated as a live window")
	}
	buf = make([]byte, 8192*4*4)
	buf[8192*4*2+2*4+2] = 201
	img = fromBGRA(buf, 8192, 4, 4096)
	if img == nil || img.Rect.Dx() != 4096 || img.Rect.Dy() != 2 || img.RGBAAt(1, 1).R != 201 {
		t.Fatal("in-place downscale with an unscaled client area")
	}
	r := rect{-900, -700, -100, -50}
	if x, y, ok := atClientPoint(r, 799, 649); !ok || x != -101 || y != -51 {
		t.Fatalf("negative origin %d %d", x, y)
	}
	for _, p := range []point{{-1, 0}, {0, -1}, {800, 0}, {0, 650}} {
		if _, _, ok := atClientPoint(r, int(p.x), int(p.y)); ok {
			t.Fatalf("click outside client %v", p)
		}
	}
}

func TestSharedWindowTextAndShortcuts(t *testing.T) {
	inputs := textBatch("Hi中🙂")
	units := []uint16{'H', 'i', '中', 0xd83d, 0xde42}
	if len(inputs) != 2*len(units) {
		t.Fatal("unexpected number of text events")
	}
	for i := range inputs {
		k := *(*keyInput)(unsafe.Pointer(&inputs[i].mouse))
		if inputs[i].kind != 1 || k.vk != 0 || k.scan != units[i/2] || k.flags != uint32(4+2*(i%2)) {
			t.Fatalf("Unicode unit %d %+v", i, k)
		}
	}
	seq := appendMods(nil, 3, false)
	seq = append(seq, physicalKey(8, false), physicalKey(8, true))
	seq = appendMods(seq, 3, true)
	for i, scan := range []uint16{0x2a, 0x1d, 0x2e, 0x2e, 0x1d, 0x2a} {
		k := *(*keyInput)(unsafe.Pointer(&seq[i].mouse))
		if k.scan != scan || k.flags != uint32(8+2*(i/3)) {
			t.Fatalf("shortcut %d %+v", i, k)
		}
	}
}

func TestSharedWindowRevision(t *testing.T) {
	s := &sharedWindow{}
	r := rect{0, 0, 640, 480}
	s.updateLocked(r, "")
	s.armed = true
	s.picture = picture{data: []byte{1}}
	s.updateLocked(r, "")
	if !s.armed || s.revision != 1 || s.picture.data == nil {
		t.Fatal("steady frames invalidated the keyboard")
	}
	s.updateLocked(rect{}, "lost focus")
	if s.armed || s.revision != 2 || s.picture.data != nil {
		t.Fatal("pause retained image or keyboard")
	}
	s.updateLocked(r, "")
	if s.revision != 3 || s.armed {
		t.Fatal("stale input would survive resume")
	}
	s.armed = true
	if s.Apply(window.Input{Kind: "release"}) != nil || s.armed {
		t.Fatal("release failed to disarm")
	}
	s.Close()
	if s.Apply(window.Input{Kind: "text", Text: "a", Revision: 3}) == nil {
		t.Fatal("closed window consumed text")
	}
}

func TestSharedWindowIdentityAndClose(t *testing.T) {
	base := windowTarget{hwnd: 1, tid: 2, pid: 3, class: "Test"}
	first := &sharedWindow{windowTarget: base}
	second := &sharedWindow{windowTarget: base}
	if !first.SameWindow(second) || first.SameWindow(nil) {
		t.Fatal("same-window transfer not recognized")
	}
	for _, different := range []windowTarget{
		{hwnd: 4, tid: 2, pid: 3, class: "Test"},
		{hwnd: 1, tid: 4, pid: 3, class: "Test"},
		{hwnd: 1, tid: 2, pid: 4, class: "Test"},
		{hwnd: 1, tid: 2, pid: 3, class: "Other"},
	} {
		if first.SameWindow(&sharedWindow{windowTarget: different}) {
			t.Fatal("unrelated source identified as original", different)
		}
	}
	// A hidden-to-tray window closes after a brief grace period. A
	// minimized window keeps WS_VISIBLE and must remain resumable.
	now := time.Now()
	if first.hiddenTooLong(false, now) || first.hiddenTooLong(false, now.Add(200*time.Millisecond)) ||
		first.hiddenTooLong(true, now.Add(time.Second)) || first.hiddenTooLong(false, now.Add(2*time.Second)) ||
		!first.hiddenTooLong(false, now.Add(3*time.Second)) {
		t.Fatal("unexpected hidden-window lifecycle")
	}
	first.Close()
	if !first.Closed() || second.closed {
		t.Fatal("sibling closed with original")
	}
}

func TestSharedWindowActivationScope(t *testing.T) {
	s := &sharedWindow{revision: 4, bounds: rect{-100, -200, 200, 200}, picture: picture{data: []byte{7}}}
	valid := window.Input{Kind: "down", Revision: 4, X: 299, Y: 399}
	if s.validClickLocked(valid) || s.PrepareClick(valid) == nil {
		t.Fatal("legacy peer can request foreground activation")
	}
	s.SetMulti(true)
	if !s.validClickLocked(valid) || !s.validClickLocked(window.Input{Kind: "click", Revision: 4, X: 0, Y: 0}) {
		t.Fatal("valid click rejected")
	}
	for _, bad := range []window.Input{
		{Kind: "down", Revision: 3}, {Kind: "down", Revision: 4, X: 300}, {Kind: "click", Revision: 4, Y: 400},
		{Kind: "down", Revision: 4, Code: 3}, {Kind: "up", Revision: 4}, {Kind: "hover", Revision: 4},
		{Kind: "drag", Revision: 4}, {Kind: "wheel", Revision: 4, DY: 1}, {Kind: "key", Revision: 4, Code: 36},
		{Kind: "text", Revision: 4, Text: "文字"}, {Kind: "release"}, {Kind: "close"},
	} {
		if s.validClickLocked(bad) || s.PrepareClick(bad) == nil {
			t.Fatal("invalid foreground request", bad)
		}
	}
	s.status = "暂停"
	if s.validClickLocked(valid) {
		t.Fatal("paused source was activatable")
	}
	s.status = ""
	s.picture = picture{}
	if s.validClickLocked(valid) {
		t.Fatal("no frame yet")
	}
	s.Close()
	if s.PrepareClick(valid) == nil {
		t.Fatal("stale click after close")
	}
}
