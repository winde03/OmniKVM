package platform

import (
	"os/exec"
	"path/filepath"
	"testing"

	"omnikvm/internal/window"
)

// Exercise only the callback bridge, without creating an NSWindow or tapping
// the keyboard. Busy simulates a render worker that has not yet responded.
func TestFloatingWindowInputAndFrameQueue(t *testing.T) {
	var out []window.Input
	v := &floatingView{id: 19, busy: true, send: func(i window.Input) bool {
		out = append(out, i)
		return true
	}}
	floatViews.Store(v.id, v)
	defer floatViews.Delete(v.id)
	omniFloatKey(19, 1)
	defer omniFloatKey(19, 0)
	for i := 1; i <= 64; i++ {
		v.Present(window.Frame{Revision: uint64(i), Width: 1280, Height: 720, Image: []byte{byte(i)}})
	}
	if v.pending == nil || v.pending.Revision != 64 || v.pending.Image[0] != 64 {
		t.Fatal("did not retain the latest frame")
	}
	// First event kind in window_darwin.h is FloatDown.
	if omniFloatInput(18, 64, 0, 20, 42, 0, 1, 0, 0, nil) != 0 || omniFloatInput(19, 63, 0, 20, 42, 0, 1, 0, 0, nil) != 0 {
		t.Fatal("accepted input from an expired window or geometry")
	}
	if omniFloatInput(19, 64, 0, 20, 42, 0, 1, 0, 0, nil) != 1 || len(out) != 1 || out[0] != (window.Input{Kind: "down", X: 20, Y: 42, Mods: 1, Revision: 64}) {
		t.Fatalf("wrong click target: %+v", out)
	}
	v.Present(window.Frame{Status: "等待 Windows 窗口恢复"})
	if omniFloatInput(19, 64, 0, 20, 42, 0, 1, 0, 0, nil) != 0 || len(out) != 1 || v.pending.Image != nil {
		t.Fatal("accepted input while paused or kept the old image")
	}
	if omniFloatInput(19, 0, 7, 0, 0, 0, 0, 0, 0, nil) != 1 || out[1].Kind != "release" {
		t.Fatal("lost held button release on pause")
	}
}

func TestFloatingWindowConcurrentViews(t *testing.T) {
	var a, b []string
	left := &floatingView{id: 83, busy: true, send: func(i window.Input) bool { a = append(a, i.Kind); return true }}
	right := &floatingView{id: 84, busy: true, send: func(i window.Input) bool { b = append(b, i.Kind); return true }}
	for _, v := range []*floatingView{left, right} {
		floatViews.Store(v.id, v)
		defer floatViews.Delete(v.id)
		v.Present(window.Frame{Revision: 9, Width: 20, Height: 30, Image: []byte{byte(v.id)}})
	}
	defer keyFloat.Store(0)
	if left.pending.Image[0] != 83 || right.pending.Image[0] != 84 {
		t.Fatal("joined frame queues")
	}
	omniFloatKey(83, 1)
	if omniFloatInput(83, 9, 0, 1, 1, 0, 0, 0, 0, nil) != 1 || omniFloatInput(84, 9, 0, 1, 1, 0, 0, 0, 0, nil) != 0 {
		t.Fatal("input crossed to an inactive window")
	}
	omniFloatKey(84, 1)
	omniFloatKey(83, 0) // out-of-order resignation cannot disarm the key view
	if omniFloatInput(83, 9, 6, 0, 0, 36, 0, 0, 0, nil) != 0 || omniFloatInput(84, 9, 6, 0, 0, 36, 0, 0, 0, nil) != 1 {
		t.Fatal("key switch failed")
	}
	left.Present(window.Frame{Status: "paused"})
	if right.pending.Image[0] != 84 || right.revision.Load() != 9 {
		t.Fatal("pause leaked")
	}
	if omniFloatInput(83, 0, 7, 0, 0, 0, 0, 0, 0, nil) != 1 || omniFloatInput(83, 0, 8, 0, 0, 0, 0, 0, 0, nil) != 1 {
		t.Fatal("inactive cleanup blocked")
	}
	if len(a) != 3 || a[0] != "down" || a[1] != "release" || a[2] != "close" || len(b) != 1 || b[0] != "key" {
		t.Fatal(a, b)
	}
	left.Close()
	left.Close()
	omniFloatKey(83, 1)
	omniFloatDrawn(83)
	if floatForToken(83) != nil || omniFloatInput(83, 9, 8, 0, 0, 0, 0, 0, 0, nil) != 0 || omniFloatInput(84, 9, 0, 1, 1, 0, 0, 0, 0, nil) != 1 {
		t.Fatal("stale callback reached another view")
	}
	right.Close()
	if keyFloat.Load() != 0 || floatForToken(84) != nil {
		t.Fatal("stale key window")
	}
}

// Use synthetic NSEvents with the real window handler, including the
// modifier flags translator. No system keyboard events are generated.
func TestGameKeysAppKit(t *testing.T) {
	probe := filepath.Join(t.TempDir(), "keyboard")
	cmd := exec.Command("/usr/bin/clang", "-Wall", "-Werror", "-fblocks", "-mmacosx-version-min=12.0",
		"-framework", "AppKit", "-framework", "Carbon", "-framework", "ApplicationServices", "-framework", "ImageIO",
		"-framework", "QuartzCore", "testdata/window_keys_darwin.m", "input_darwin.m", "-o", probe)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build keyboard test: %v %s", err, out)
	}
	if out, err := exec.Command(probe).CombinedOutput(); err != nil {
		t.Fatalf("event dispatch: %v %s", err, out)
	}
}

func TestGameKeyboardBridge(t *testing.T) {
	var out []window.Input
	v := &floatingView{id: 117, send: func(i window.Input) bool { out = append(out, i); return true }}
	floatViews.Store(v.id, v)
	defer v.Close()
	v.revision.Store(17)
	omniFloatKey(117, 1)
	// FloatGameMouseDown, FloatGameKeyDown and FloatGameKeyUp.
	if omniFloatInput(117, 17, 9, 38, 17, 0, 0, 0, 0, nil) == 0 || !out[0].Game || out[0].Kind != "down" {
		t.Fatal("missing game click")
	}
	if omniFloatInput(117, 17, 10, 0, 0, 126, 0, 0, 0, nil) == 0 ||
		omniFloatInput(117, 17, 10, 0, 0, 0, 0, 0, 0, nil) == 0 ||
		omniFloatInput(117, 17, 11, 0, 0, 126, 0, 0, 0, nil) == 0 ||
		omniFloatInput(117, 17, 11, 0, 0, 0, 0, 0, 0, nil) == 0 || len(out) != 5 {
		t.Fatal("lost game key", out)
	}
	for n, code := range []int{126, 0, 126, 0} {
		kind := "game-key-down"
		if n >= 2 {
			kind = "game-key-up"
		}
		if out[n+1] != (window.Input{Kind: kind, Revision: 17, Code: code}) {
			t.Fatal(out)
		}
	}
	n := len(out)
	omniFloatInput(117, 17, 10, 0, 0, 55, 0, 0, 0, nil)
	omniFloatInput(117, 16, 10, 0, 0, 13, 0, 0, 0, nil)
	omniFloatKey(117, 0)
	omniFloatInput(117, 17, 11, 0, 0, 13, 0, 0, 0, nil)
	if len(out) != n {
		t.Fatal("reserved shortcut, stale revision or inactive input leaked")
	}
}
