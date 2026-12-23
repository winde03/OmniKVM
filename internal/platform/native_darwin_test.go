package platform

import (
	"testing"

	"omnikvm/internal/wire"
)

// Exercise only the callback bridge. No event tap, synthetic input, clipboard
// access, application windows or permission dialogs are involved.
func TestCaptureBridge(t *testing.T) {
	var event wire.Event
	var started, quit int
	saved := macCallbacks.Swap(&callbacks{
		capture: func(e wire.Event) bool { event = e; return e.Kind == "move" },
		started: func() { started++ },
		quit:    func() { quit++ },
	})
	defer macCallbacks.Store(saved)
	omniStarted()
	if started != 1 {
		t.Fatal("startup callback not delivered")
	}
	if omniCaptured(0, -5, 11, -9, 17, 0, 0, 0) != 1 || event != (wire.Event{Kind: "move", X: -5, Y: 11, DX: -9, DY: 17}) {
		t.Fatalf("capture %+v", event)
	}
	if omniCaptured(2, 0, 0, 0, 0, 60, 1, 1) != 0 || event != (wire.Event{Kind: "key", Code: 60, Down: true, Repeat: true}) {
		t.Fatalf("key %+v", event)
	}
	omniQuit()
	omniQuit()
	if quit != 1 {
		t.Fatal("quit called more than once")
	}
}

func TestNativeScreenGeometry(t *testing.T) {
	screens := Screens()
	if len(screens) == 0 {
		t.Skip("no active displays in current session")
	}
	ids := map[string]bool{}
	for _, s := range screens {
		if s.ID == "" || ids[s.ID] || s.W <= 0 || s.H <= 0 || s.Rotation%90 != 0 {
			t.Fatal("invalid or duplicate screen")
		}
		ids[s.ID] = true
		t.Logf("%s: %dx%d (%d,%d), %d°", s.Name, s.W, s.H, s.X, s.Y, s.Rotation)
	}
}
