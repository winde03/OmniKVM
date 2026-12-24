package platform

import (
	"slices"
	"testing"

	"omnikvm/internal/window"
)

func TestGameKeyboardHeldState(t *testing.T) {
	type stroke struct {
		scan  uint16
		flags uint32
	}
	var events []stroke
	send := func(scan uint16, down bool) bool {
		code, flags := scanStroke(scan, down)
		events = append(events, stroke{code, flags})
		return true
	}
	var g gameKeyboard
	change := func(code int, down bool) bool {
		kind := "game-key-up"
		if down {
			kind = "game-key-down"
		}
		return g.apply(window.Input{Kind: kind, Code: code, Revision: 1}, send)
	}
	if change(13, true) || len(events) != 0 {
		t.Fatal("unarmed")
	}
	g.active = true
	for _, code := range []int{56, 13, 13, 126, 49, 49} {
		if !change(code, true) {
			t.Fatal("unexpected drop", code)
		}
	}
	if !slices.Equal(events, []stroke{{0x2a, 8}, {0x11, 8}, {0x48, 9}, {0x39, 8}}) || !g.pressed() {
		t.Fatal("held/repeat", events)
	}
	if !change(49, false) || !change(49, false) || !change(126, false) || !g.held[13] || !g.held[56] {
		t.Fatal("partial release")
	}
	g.reset(send)
	g.reset(send)
	if !slices.Equal(events[4:], []stroke{{0x39, 10}, {0x48, 11}, {0x11, 10}, {0x2a, 10}}) || g.pressed() || g.active {
		t.Fatal("cleanup", events)
	}
	for _, code := range []int{123, 124, 125, 126} {
		g.active = true
		if !change(code, true) || !change(code, false) {
			t.Fatal("arrow", code)
		}
		down, up := events[len(events)-2], events[len(events)-1]
		if down.scan != up.scan || down.flags != 9 || up.flags != 11 {
			t.Fatal("arrow mapped as numpad", down, up)
		}
	}
}

func TestGameKeyboardModifiersAndFailures(t *testing.T) {
	g := gameKeyboard{active: true}
	ok := func(uint16, bool) bool { return true }
	fail := func(uint16, bool) bool { return false }
	down := window.Input{Kind: "game-key-down", Code: 59, Revision: 3}
	if g.apply(down, fail) || g.pressed() {
		t.Fatal("failed press retained")
	}
	if !g.apply(down, ok) {
		t.Fatal("control")
	}
	leftCtrlAndMouse := func(vk uintptr) bool { return vk == 0xa2 || vk == 1 }
	if g.localConflict(1, leftCtrlAndMouse) || !g.localConflict(0, leftCtrlAndMouse) ||
		!g.localConflict(1, func(vk uintptr) bool { return vk == 0xa3 }) {
		t.Fatal("local/owned chord confusion")
	}
	if g.apply(window.Input{Kind: "game-key-down", Code: 53, Revision: 3}, ok) {
		t.Fatal("Ctrl+Esc")
	}
	down.Kind = "game-key-up"
	if g.apply(down, fail) || !g.pressed() {
		t.Fatal("lost pending up")
	}
	n := 0
	g.reset(func(scan uint16, down bool) bool {
		if down || scan != 0x1d {
			t.Fatal("wrong key")
		}
		n++
		return true
	})
	if n != 1 || g.active || g.pressed() {
		t.Fatal("release recovery")
	}
}

func TestGameKeyboardPosted(t *testing.T) {
	for _, tc := range []struct {
		code        int
		vk, raw, lp uintptr
	}{
		{123, 0x25, 0xe04b, 0x014b0001}, {124, 0x27, 0xe04d, 0x014d0001},
		{125, 0x28, 0xe050, 0x01500001}, {126, 0x26, 0xe048, 0x01480001},
		{13, 'W', 0x11, 0x00110001}, {49, 0x20, 0x39, 0x00390001},
	} {
		scan := window.WindowsScan(tc.code)
		if gameScanForVK(scan) != tc.raw || gameKeyMessage(tc.vk, scan, true) != (directedMessage{0x100, tc.vk, tc.lp}) ||
			gameKeyMessage(tc.vk, scan, false) != (directedMessage{0x101, tc.vk, tc.lp | 0xc0000000}) {
			t.Fatal(tc)
		}
	}
}
