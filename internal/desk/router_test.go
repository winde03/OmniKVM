package desk

import (
	"omnikvm/internal/layout"
	"omnikvm/internal/wire"
	"testing"
)

func TestRouterInputRecovery(t *testing.T) {
	h := wire.Device{ID: "h", Screens: []wire.Screen{{ID: "m", X: -1000, Y: -100, W: 1000, H: 1000}}}
	pc := wire.Device{ID: "w", OS: "windows", Screens: []wire.Screen{{ID: "pc", W: 1000, H: 1000}}}
	connected, hidden := true, false
	var x, y int
	r := router{hostID: "h", remote: func(on bool, a, b int) { hidden, x, y = on, a, b }, send: func(_ string, _ wire.Message) bool { return connected }}
	r.configure(layout.Build(h, []wire.Device{pc}, nil), true, Settings{})
	edge := wire.Event{Kind: "move", X: 1, Y: 40, DX: 4}
	r.capture(wire.Event{Kind: "button", Down: true})
	if r.capture(edge) {
		t.Fatal("stole local drag")
	}
	r.capture(wire.Event{Kind: "button"})
	if !r.capture(edge) || !hidden {
		t.Fatal("missing transition")
	}
	r.capture(wire.Event{Kind: "button", Down: true})
	r.capture(wire.Event{Kind: "move", DX: -1})
	if !hidden {
		t.Fatal("split remote drag")
	}
	r.capture(wire.Event{Kind: "button"})
	connected = false
	r.capture(wire.Event{Kind: "key", Code: 0, Down: true})
	if hidden || x != -1 || y != 40 || r.current() != "" {
		t.Fatalf("failed restoration %v %d %d", hidden, x, y)
	}
	if r.capture(edge) {
		t.Fatal("immediate bounce")
	}
}

func TestValidation(t *testing.T) {
	for _, e := range []wire.Event{{Kind: "key", Code: 128}, {Kind: "move", Y: 1 << 27}, {Kind: "wheel", DX: 1 << 20}, {Kind: "button", Code: -1}, {Kind: "unknown"}} {
		if validInput(e) {
			t.Fatalf("invalid event %+v", e)
		}
	}
	for _, s := range []string{"", "x\x00", "\xff"} {
		if validText(s) {
			t.Fatalf("invalid text %q", s)
		}
	}
}

func TestHandoffDoesNotWaitOrBounce(t *testing.T) {
	host := wire.Device{ID: "host", Screens: []wire.Screen{{ID: "main", W: 100, H: 100}}}
	pc := wire.Device{ID: "pc", Screens: []wire.Screen{{ID: "p", W: 100, H: 100}}}
	for _, tc := range []struct {
		side                 string
		px, py, x, y, dx, dy int
	}{
		{"above", 0, -100, 50, 0, 0, -1}, {"below", 0, 100, 50, 99, 0, 1},
		{"left", -100, 0, 0, 50, -1, 0}, {"right", 100, 0, 99, 50, 1, 0},
	} {
		t.Run(tc.side, func(t *testing.T) {
			var hidden bool
			var x, y, releases int
			r := router{hostID: host.ID, remote: func(on bool, a, b int) { hidden, x, y = on, a, b },
				send: func(id string, m wire.Message) bool {
					if m.Event.Kind == "release" {
						releases++
					}
					return id == pc.ID
				}}
			r.configure(layout.Build(host, []wire.Device{pc}, map[string]layout.Placement{
				"pc/p": {X: tc.px, Y: tc.py},
			}), true, Settings{Clamp: true})
			for n := 1; n <= 20; n++ {
				if !r.capture(wire.Event{Kind: "move", X: tc.x, Y: tc.y, DX: tc.dx * 3, DY: tc.dy * 3}) || !hidden {
					t.Fatal("immediate intentional re-entry failed")
				}
				if !r.capture(wire.Event{Kind: "move", DX: -tc.dx, DY: -tc.dy}) || hidden || releases != n ||
					r.current() != "" || !r.blockUntil.IsZero() || x != tc.x-3*tc.dx || y != tc.y-3*tc.dy {
					t.Fatalf("return %d at (%d,%d), hidden=%t, releases=%d", n, x, y, hidden, releases)
				}
				if r.capture(wire.Event{Kind: "move", X: x + tc.dx, Y: y + tc.dy, DX: tc.dx, DY: tc.dy}) ||
					r.capture(wire.Event{Kind: "key", Code: 8, Down: true}) {
					t.Fatal("stole local input just after return")
				}
			}
		})
	}
}
