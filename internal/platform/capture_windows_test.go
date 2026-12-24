package platform

import (
	"testing"
	"unsafe"

	"omnikvm/internal/window"
	"omnikvm/internal/wire"
)

func TestPhysicalKeyRoundTrip(t *testing.T) {
	if unsafe.Sizeof(keyRecord{}) != 24 || unsafe.Sizeof(mouseRecord{}) != 32 {
		t.Fatal("unexpected Win32 hook ABI")
	}
	for code := range 128 {
		scan := window.WindowsScan(code)
		if scan == 0 {
			continue
		}
		rec := keyRecord{scan: uint32(scan & 0xff), flags: uint32(scan >> 8)}
		if got := macPhysical(rec); got != code {
			t.Fatalf("scan %x yielded %d, want %d", scan, got, code)
		}
	}
	if macPhysical(keyRecord{vk: 0x90, scan: 0x45, flags: 1}) != 71 {
		t.Fatal("Num Lock")
	}
	if macPhysical(keyRecord{vk: 0x13, scan: 0x45}) != -1 {
		t.Fatal("Pause misidentified as Num Lock")
	}
}

// Exercise only the routing logic with fake events, no real hooks or input.
func TestHostKeyboardGatingAndEmergency(t *testing.T) {
	defer wantHost.Store(false)
	defer requested.Store(nil)
	var got []wire.Event
	h := hostInput{capture: func(e wire.Event) bool { got = append(got, e); return true }}
	a := keyRecord{scan: 0x1e}
	wantHost.Store(true)
	if h.routeKey(a) {
		t.Fatal("local key forwarded")
	}
	h.away = true
	if h.routeKey(a) {
		t.Fatal("inactive handoff forwarded key")
	}
	requested.Store(&cursorRequest{remote: true})
	wantHost.Store(false)
	if h.routeKey(a) {
		t.Fatal("disabled host forwarded key")
	}
	wantHost.Store(true)
	h.suspended = true
	if h.routeKey(a) {
		t.Fatal("suspended session forwarded key")
	}
	h.suspended = false
	if h.routeKey(keyRecord{scan: 0x1e, flags: 0x10}) || len(got) != 0 {
		t.Fatal("synthetic feedback")
	}
	for _, k := range []keyRecord{a, a, {scan: 0x1e, flags: 0x80}, {scan: 0x1d}, {scan: 0x38}, {scan: 1}} {
		if !h.routeKey(k) {
			t.Fatalf("key %#v not handled", k)
		}
	}
	if len(got) != 6 || got[0].Repeat || !got[1].Repeat || got[2].Down || got[3].Code != 59 ||
		got[4].Code != 58 || got[5].Kind != "emergency" {
		t.Fatalf("wrong sequence: %#v", got)
	}
}

func TestMouseMappingAndBoundaries(t *testing.T) {
	screens := []wire.Screen{{X: -1440, W: 1440, H: 2560}, {W: 2560, H: 1440}}
	for _, test := range []struct {
		start, end point
		hit        bool
	}{
		{point{-1439, 420}, point{-1440, 420}, true},
		{point{-1440, 420}, point{-1439, 420}, false},
		{point{2350, 900}, point{2559, 900}, true},
		{point{234, 600}, point{239, 607}, false},
		{point{234, 1438}, point{234, 1442}, true},
		{point{-1, 430}, point{0, 430}, false},
		{point{16, 430}, point{-3, 430}, false},
		{point{-3, 430}, point{16, 430}, false},
		{point{-3, 1425}, point{16, 1439}, false},
		{point{-3, 1480}, point{0, 1480}, true},
	} {
		e, moved := mouseEvent(0x200, mouseRecord{pt: test.end}, test.start)
		if !moved || atBoundary(screens, e) != test.hit {
			t.Fatalf("boundary mismatch %+v", test)
		}
	}
	for i, msg := range []uintptr{0x201, 0x204, 0x207, 0x20b, 0x20b} {
		for _, up := range []uintptr{0, 1} {
			e, ok := mouseEvent(msg+up, mouseRecord{data: uint32(max(i-2, 0)) << 16}, point{})
			if !ok || e.Code != i || e.Kind != "button" || e.Down != (up == 0) {
				t.Fatalf("button %d: %+v", i, e)
			}
		}
	}
	v, _ := mouseEvent(0x20a, mouseRecord{data: 120 << 16}, point{})
	h, _ := mouseEvent(0x20e, mouseRecord{data: 0xff88 << 16}, point{})
	if v.DY != 40 || h.DX != 40 {
		t.Fatalf("wrong wheel directions %+v %+v", v, h)
	}
}

func TestLocalMotionAndImmediateReclaim(t *testing.T) {
	defer requested.Store(nil)
	// Only an actual handoff may consume a local event. Never move the
	// cursor when moving between monitors or entering another computer.
	move := wire.Event{Kind: "move", X: 250, Y: 0, DY: -1}
	var targets []point
	var h hostInput
	locked := false
	h.setPosition = func(p point) bool {
		if locked || h.previous != p {
			t.Fatalf("pointer moved while locked or without rebasing: %+v", p)
		}
		targets = append(targets, p)
		return true
	}
	h.capture = func(wire.Event) bool { return true }
	if h.routeMouse(move) || len(targets) != 0 {
		t.Fatalf("swallowed local motion without a handoff: %v", targets)
	}
	h.capture = func(wire.Event) bool {
		locked = true
		defer func() { locked = false }()
		if h.away {
			requested.Store(&cursorRequest{x: -56, y: 601})
		} else {
			requested.Store(&cursorRequest{remote: true})
		}
		return true
	}
	if !h.routeMouse(move) || len(targets) != 0 {
		t.Fatalf("unexpected local reposition on outbound handoff: %v", targets)
	}
	h.away = true
	if !h.routeMouse(move) || len(targets) != 1 || targets[0] != (point{-56, 601}) {
		t.Fatalf("delayed or misplaced return: %v", targets)
	}
	if _, moved := mouseEvent(0x200, mouseRecord{pt: targets[0]}, h.previous); moved {
		t.Fatal("return produced another delta")
	}
	h.previous = point{-57, 601}
	h.restorePointer()
	if len(targets) != 1 || h.previous.x != -57 {
		t.Fatal("posted cleanup rewound subsequent motion")
	}
}

func TestIdleRequestCancellation(t *testing.T) {
	defer idlePoint.Store(nil)
	req := &point{110, 42}
	idlePoint.Store(req)
	h := hostInput{suspended: true}
	h.syncIdle()
	if h.parked || h.idleSeen != req {
		t.Fatal("suspended desktop tried to park")
	}
	h.suspended = false
	h.syncIdle()
	if h.parked {
		t.Fatal("stale idle request was replayed")
	}
	IdleCursor(false)
	h.syncIdle()
	if idlePoint.Load() != nil || h.idleSeen != nil {
		t.Fatal("idle request survived a handoff")
	}
}
