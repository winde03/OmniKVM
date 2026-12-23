package layout_test

import (
	"testing"

	"omnikvm/internal/layout"
	"omnikvm/internal/wire"
)

// The user has moved a secondary monitor away from its native position and
// placed a different computer in the resulting gap. Only the uncovered ends
// of the edge can hand control to that computer.
func TestNativeSeamBeforeRemoteTile(t *testing.T) {
	for _, tc := range []struct {
		side, hostOS, peerOS string
		dx, dy               int
	}{
		{"right", "darwin", "windows", 1, 0},
		{"left", "windows", "darwin", -1, 0},
		{"below", "darwin", "windows", 0, 1},
		{"above", "windows", "darwin", 0, -1},
	} {
		t.Run(tc.side, func(t *testing.T) {
			host := display("host", tc.hostOS, 200, 200)
			aux := wire.Screen{ID: "aux", X: 200 * tc.dx, Y: 200 * tc.dy, W: 200, H: 200}
			if tc.dx != 0 {
				aux.Y, aux.H = 40, 120
			} else {
				aux.X, aux.W = 40, 120
			}
			host.Screens = append(host.Screens, aux)
			tiles := layout.Build(host, []wire.Device{display("peer", tc.peerOS, 200, 200)}, map[string]layout.Placement{
				"host/aux":  {X: aux.X + 200*tc.dx, Y: aux.Y + 200*tc.dy},
				"peer/main": {X: 200 * tc.dx, Y: 200 * tc.dy},
			})
			for _, clamp := range []bool{false, true} {
				for _, along := range []int{39, 40, 159, 160} {
					x, y := along, along
					if tc.dx != 0 {
						x = max(0, 199*tc.dx)
					} else {
						y = max(0, 199*tc.dy)
					}
					e := wire.Event{Kind: "move", X: x, Y: y, DX: tc.dx, DY: tc.dy}
					id, _, _, hit := layout.Enter(tiles, "host", e, clamp)
					if along < 40 || along >= 160 {
						if !hit || id != "peer" {
							t.Errorf("lost exposed edge at %+v, clamp=%t", e, clamp)
						}
						continue
					}
					if hit {
						t.Errorf("intercepted native edge at %+v, clamp=%t", e, clamp)
					}
					// The OS may already have advanced several pixels onto
					// the next monitor when the event is observed.
					for _, dir := range []int{-1, 1} {
						e.X, e.Y = x+dir*3*tc.dx, y+dir*3*tc.dy
						e.DX, e.DY = dir*8*tc.dx, dir*8*tc.dy
						if id, _, _, ok := layout.Enter(tiles, "host", e, clamp); ok {
							t.Errorf("redirected native crossing %+v to %s, clamp=%t", e, id, clamp)
						}
					}
				}
			}
		})
	}
}

// While driving a receiver, absolute positions must still use its physical
// desktop. The host tile can't split two neighboring monitors on that desktop.
func TestNativeReceiverSeam(t *testing.T) {
	pc := display("pc", "windows", 100, 100)
	pc.Screens = append(pc.Screens, wire.Screen{ID: "right", X: 100, Y: 20, W: 100, H: 80})
	tiles := layout.Build(display("mac", "darwin", 100, 100), []wire.Device{pc}, map[string]layout.Placement{
		"pc/main": {X: -100}, "pc/right": {X: 100, Y: 60},
	})
	for _, clamp := range []bool{true, false} {
		// A covered receiver edge cannot offer a reversible crossing.
		if _, _, _, ok := layout.Enter(tiles, "mac", wire.Event{X: 0, Y: 20, DX: -1}, clamp); ok {
			t.Errorf("entered the receiver on its native seam, clamp=%t", clamp)
		}
		if id, x, y, ok := layout.Enter(tiles, "mac", wire.Event{X: 0, Y: 19, DX: -1}, clamp); !ok || id != "pc" || x != 99 || y != 19 {
			t.Errorf("could not enter on exposed receiver edge: %s (%d,%d), clamp=%t", id, x, y, clamp)
		}
		for _, tc := range []struct {
			x, y, dx int
			device   string
			wantX    int
		}{
			{99, 20, 1, "pc", 100},
			{100, 20, -1, "pc", 99},
			{99, 19, 1, "mac", 0},
		} {
			id, x, y := layout.Step(tiles, "pc", tc.x, tc.y, tc.dx, 0, clamp)
			if id != tc.device || x != tc.wantX || y != tc.y {
				t.Errorf("from %+v, clamp=%t, got %s (%d,%d)", tc, clamp, id, x, y)
			}
		}
	}
}

// A fast diagonal can cross the native seam and then end above the shorter
// monitor. The native crossing is still the first boundary along the motion.
func TestNativeDiagonalSeam(t *testing.T) {
	host := display("host", "darwin", 200, 200)
	host.Screens = append(host.Screens, wire.Screen{ID: "aux", X: 200, Y: 40, W: 200, H: 120})
	tiles := layout.Build(host, []wire.Device{display("pc", "windows", 200, 200)}, map[string]layout.Placement{
		"host/aux": {X: 400, Y: 40}, "pc/main": {X: 200},
	})
	// From (195, 51) this reaches x=199 at y=43, and x=200 at y=41.
	e := wire.Event{Kind: "move", X: 205, Y: 31, DX: 10, DY: -20}
	if _, _, _, ok := layout.Enter(tiles, "host", e, true); ok {
		t.Fatal("intercepted a diagonal native crossing based on the endpoint")
	}
}

// A 90° clockwise rotation maps the right edge to the bottom. At 200%
// scale the covered y=20 and exposed y=19 project to x=119 and x=121.
func TestNativeSeamOnRotatedScaledReceiver(t *testing.T) {
	pc := display("pc", "windows", 100, 80)
	pc.Screens = append(pc.Screens, wire.Screen{ID: "aux", X: 100, Y: 20, W: 100, H: 60})
	tiles := layout.Build(display("mac", "darwin", 160, 100), []wire.Device{pc}, map[string]layout.Placement{
		"pc/main": {Y: -200, Rotation: 90, Scale: 200},
		"pc/aux":  {X: 300},
	})
	if _, _, _, ok := layout.Enter(tiles, "mac", wire.Event{X: 119, DY: -1}, true); ok {
		t.Fatal("entered the receiver on a rotated internal seam")
	}
	if id, x, y, ok := layout.Enter(tiles, "mac", wire.Event{X: 121, DY: -1}, true); !ok || id != "pc" || x != 99 || y != 19 {
		t.Fatalf("lost the exposed edge of the rotated receiver: %s (%d,%d)", id, x, y)
	}
	if id, x, y := layout.Step(tiles, "pc", 99, 20, 0, 2, true); id != "pc" || x != 100 || y != 20 {
		t.Fatalf("failed to follow the receiver's native right edge: %s (%d,%d)", id, x, y)
	}
}
