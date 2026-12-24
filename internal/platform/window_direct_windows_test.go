package platform

import (
	"testing"

	"omnikvm/internal/window"
)

// No live HWND or user input is used in this test.
func TestDirectedSession(t *testing.T) {
	s := &sharedWindow{revision: 4, bounds: rect{0, 0, 100, 100}, picture: picture{data: []byte{1}}}
	down := window.Input{Kind: "down", Revision: 4}
	s.SetMulti(true)
	if s.directed || !s.validClickLocked(down) {
		t.Fatal("legacy session opted into directed input")
	}
	s.SetDirected(true)
	s.posted = &postedControl{button: 1}
	if s.validClickLocked(down) || !s.usePosted(window.Input{Kind: "up"}) {
		t.Fatal("mixed gesture routes")
	}
	s.posted.button = 0
	s.armed = true
	s.Apply(window.Input{Kind: "release"})
	if s.posted != nil || s.armed || !s.directed {
		t.Fatal("release failed to reset the binding")
	}
	s.posted = &postedControl{}
	s.armed = true
	s.SetDirected(false)
	if s.posted != nil || s.armed || s.directed {
		t.Fatal("revoked binding persisted")
	}
	s.SetDirected(true)
	s.posted = &postedControl{}
	s.SetMulti(false)
	if s.posted != nil || s.directed || s.validClickLocked(down) {
		t.Fatal("legacy mode retained directed input")
	}
	s.SetMulti(true)
	s.SetDirected(true)
	s.posted = &postedControl{}
	s.updateLocked(rect{}, "paused")
	if s.posted != nil || s.validClickLocked(down) {
		t.Fatal("paused binding persisted")
	}
	s.Close()
	if s.validClickLocked(down) {
		t.Fatal("closed window was clickable")
	}
}
