package desk

import (
	"testing"

	"omnikvm/internal/layout"
	"omnikvm/internal/wire"
)

// A Windows display above three Mac displays. The visible offsets have
// changed since pairing. Only moves leaving the Mac may change focus.
func TestStudioNativeMotionAndWindowsHandoff(t *testing.T) {
	studio := wire.Device{ID: "studio", OS: "darwin", Screens: []wire.Screen{
		{ID: "main", W: 2560, H: 1440},
		{ID: "left", X: -1692, Y: -500, W: 1692, H: 3008, Rotation: 90},
		{ID: "right", X: 2560, W: 2560, H: 1440},
	}}
	pc := wire.Device{ID: "pc", OS: "windows", Screens: []wire.Screen{{ID: "top", W: 3840, H: 2160}}}
	tiles := layout.Build(studio, []wire.Device{pc}, map[string]layout.Placement{
		"studio/left":  {X: -1692, Y: 130},
		"studio/right": {X: 2560, Y: 45},
		"pc/top":       {X: -640, Y: -2160},
	})
	var sent []wire.Event
	var focus []bool
	var backX, backY int
	r := router{hostID: studio.ID, send: func(id string, m wire.Message) bool {
		if id != pc.ID || m.Type != "input" {
			t.Fatalf("unexpected destination %q for %+v", id, m)
		}
		sent = append(sent, m.Event)
		return true
	}, remote: func(on bool, x, y int) {
		focus = append(focus, on)
		if !on {
			backX, backY = x, y
		}
	}}
	r.configure(tiles, true, Settings{})
	for _, e := range []wire.Event{
		{Kind: "move", X: 0, Y: 400, DX: -1},
		{Kind: "move", X: -6, Y: 400, DX: -9},
		{Kind: "move", X: 2, Y: 400, DX: 8},
		{Kind: "move", X: 2563, Y: 100, DX: 9},
		{Kind: "move", X: 2557, Y: 100, DX: -9},
		{Kind: "key", Code: 12, Down: true},
		{Kind: "key", Code: 12},
		{Kind: "wheel", DY: 1},
		{Kind: "button", Down: true},
		{Kind: "move", X: 600, Y: 0, DY: -4},
		{Kind: "button"},
	} {
		if r.capture(e) || r.current() != "" || len(sent) != 0 || len(focus) != 0 {
			t.Fatalf("local event intercepted or relayed: %+v", e)
		}
	}
	for _, p := range []struct{ x, top int }{{-480, -500}, {1152, 0}, {2816, 0}} {
		sent, focus = nil, nil
		if !r.capture(wire.Event{Kind: "move", X: p.x, Y: p.top, DY: -2}) ||
			r.current() != pc.ID || len(focus) != 1 || !focus[0] || len(sent) != 1 ||
			sent[0].Kind != "move" || sent[0].X != p.x+640 || sent[0].Y != 2159 {
			t.Fatalf("did not enter Windows from %+v: focus=%v, sent=%+v", p, focus, sent)
		}
		if !r.capture(wire.Event{Kind: "move", DY: 1}) || r.current() != "" ||
			len(focus) != 2 || focus[1] || len(sent) != 2 || sent[1].Kind != "release" ||
			backX != p.x || backY < p.top || backY > p.top+8 {
			t.Fatalf("return to %+v: landed at (%d,%d), focus=%v, sent=%+v", p, backX, backY, focus, sent)
		}
	}
}

// Two Windows monitors are adjacent in Windows but separated on the shared
// desk. A drag may travel between them while staying on that computer.
func TestNativeReceiverDragStaysOnDevice(t *testing.T) {
	host := wire.Device{ID: "host", OS: "darwin", Screens: []wire.Screen{{ID: "main", W: 400, H: 100}}}
	pc := wire.Device{ID: "pc", OS: "windows", Screens: []wire.Screen{
		{ID: "left", W: 100, H: 100}, {ID: "right", X: 100, W: 100, H: 100},
	}}
	tiles := layout.Build(host, []wire.Device{pc}, map[string]layout.Placement{
		"pc/left": {X: 0, Y: -100}, "pc/right": {X: 240, Y: -100},
	})
	var last wire.Event
	var releases int
	r := router{hostID: host.ID, remote: func(bool, int, int) {}, send: func(id string, m wire.Message) bool {
		if m.Event.Kind == "release" {
			releases++
		}
		last = m.Event
		return id == pc.ID
	}}
	r.configure(tiles, true, Settings{Clamp: true})
	r.capture(wire.Event{Kind: "move", X: 98, Y: 0, DY: -1})
	r.capture(wire.Event{Kind: "button", Down: true})
	r.capture(wire.Event{Kind: "move", DX: 4})
	if r.current() != pc.ID || last.Kind != "move" || last.X < 100 || last.X >= 200 || last.Y != 99 || releases != 0 {
		t.Fatalf("drag did not reach the second Windows screen: %+v, releases=%d", last, releases)
	}
	r.capture(wire.Event{Kind: "move", DY: 1})
	if r.current() != pc.ID || releases != 0 {
		t.Fatal("drag left the receiver while the mouse button was held")
	}
	r.capture(wire.Event{Kind: "button"})
	r.capture(wire.Event{Kind: "move", DY: 1})
	if r.current() != "" || releases != 1 {
		t.Fatal("could not return to the host after releasing the mouse button")
	}
}
