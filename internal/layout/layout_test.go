package layout_test

import (
	"testing"

	"omnikvm/internal/layout"
	"omnikvm/internal/wire"
)

func display(device, os string, w, h int) wire.Device {
	return wire.Device{ID: device, OS: os, Screens: []wire.Screen{{ID: "main", W: w, H: h}}}
}

func reference() []layout.Tile {
	mac := wire.Device{ID: "studio", OS: "darwin", Screens: []wire.Screen{
		{ID: "primary", W: 2560, H: 1440},
		{ID: "left", X: -1440, Y: -560, W: 1440, H: 2560, Rotation: 90},
		{ID: "right", X: 2560, W: 2560, H: 1440},
	}}
	return layout.Build(mac, []wire.Device{display("pc", "windows", 1920, 1080), display("book", "darwin", 1512, 982)}, nil)
}

func TestFiveScreens(t *testing.T) {
	tiles := reference()
	if len(tiles) != 5 || tiles[1].W != 1440 || tiles[1].Rotation != 90 ||
		tiles[3].X != 5120 || tiles[3].Y != 180 || tiles[4].Y != 1440 || tiles[4].X != 524 {
		t.Fatalf("unexpected desk %+v", tiles)
	}
	for _, tc := range []struct {
		event wire.Event
		want  string
		x, y  int
	}{
		{wire.Event{X: 5119, Y: 200, DX: 1}, "pc", 0, 20},
		{wire.Event{X: 5122, Y: 200, DX: 5}, "pc", 0, 20}, // unclipped movement
		{wire.Event{X: 1240, Y: 1439, DY: 1}, "book", 716, 0},
		{wire.Event{X: 2559, Y: 200, DX: 2}, "", 0, 0}, // native seam
		{wire.Event{X: 0, Y: 200, DX: -1}, "", 0, 0},
		{wire.Event{X: 5118, Y: 200, DX: 1}, "", 0, 0}, // premature
		{wire.Event{X: 5119, Y: 179, DX: 1}, "", 0, 0}, // above overlap
		{wire.Event{X: 5119, Y: 1260, DX: 1}, "", 0, 0},
		{wire.Event{X: 5119, Y: 200, DX: -1}, "", 0, 0}, // inward
		{wire.Event{X: 5119, Y: 200, DY: 1}, "", 0, 0},  // tangential
		{wire.Event{Kind: "wheel", X: 5119, Y: 200, DX: 1}, "", 0, 0},
	} {
		id, x, y, ok := layout.Enter(tiles, "studio", tc.event, true)
		if ok != (tc.want != "") || id != tc.want || x != tc.x || y != tc.y {
			t.Errorf("enter %+v: got %s %d %d %t", tc.event, id, x, y, ok)
		}
	}
	for _, tc := range []struct {
		src          string
		x, y, dx, dy int
		want         string
		wx, wy       int
	}{
		{"pc", 0, 20, 0, 0, "pc", 0, 20},
		{"pc", 0, 20, 0, 1, "pc", 0, 21},
		{"pc", 0, 20, -1, 0, "studio", 5119, 200},
		{"pc", 1919, 25, 10, 8, "pc", 1919, 33},
		{"book", 716, 1, 0, -1, "studio", 1240, 1439},
		{"gone", 0, 0, 1, 1, "", 0, 0},
	} {
		id, x, y := layout.Step(tiles, tc.src, tc.x, tc.y, tc.dx, tc.dy, true)
		if id != tc.want || x != tc.wx || y != tc.wy {
			t.Errorf("step %+v: got %s %d %d", tc, id, x, y)
		}
	}
}

func TestTranslatedLocalGroupAndPeerHandoff(t *testing.T) {
	host := display("host", "darwin", 100, 50)
	host.Screens = append(host.Screens, wire.Screen{ID: "aux", X: -100, W: 100, H: 50})
	tiles := layout.Build(host, []wire.Device{display("pc", "windows", 100, 50), display("book", "darwin", 100, 50)}, map[string]layout.Placement{
		"host/main": {X: -100, Y: 123},
		"host/aux":  {X: -200, Y: 123, Rotation: 90, Scale: 125},
		"pc/main":   {X: -300, Y: 123},
		"book/main": {X: -300, Y: 73},
	})
	if tiles[0].X != -100 || tiles[0].Y != 123 || tiles[1].W != 100 || tiles[1].Rotation != 0 || tiles[1].Scale != 100 {
		t.Fatalf("local group was distorted: %+v", tiles)
	}
	id, x, y, ok := layout.Enter(tiles, "host", wire.Event{X: -100, Y: 5, DX: -3}, true)
	if !ok || id != "pc" || x != 99 || y != 5 {
		t.Fatalf("left %s %d %d", id, x, y)
	}
	id, x, y = layout.Step(tiles, id, x, y, 0, -5, true)
	if id != "book" || x != 99 || y != 49 {
		t.Fatalf("above %s %d %d", id, x, y)
	}
	id, x, y = layout.Step(tiles, id, x, y, 0, 4, true)
	id, x, y = layout.Step(tiles, id, x, y, 1, 0, true)
	if id != "host" || x != -100 || y != 0 {
		t.Fatalf("local %s %d %d", id, x, y)
	}
}

func TestRotationAndScale(t *testing.T) {
	pc := display("pc", "windows", 8, 4)
	pc.Screens[0].X, pc.Screens[0].Y = -100, -9
	for _, actual := range []int{0, 90, 180, 270} {
		pc.Screens[0].Rotation = actual
		for _, tc := range []struct{ turn, w, h, x, y, nextX, nextY int }{
			{0, 8, 4, -100, -6, -99, -6},
			{90, 4, 8, -97, -6, -97, -7},
			{180, 8, 4, -93, -9, -94, -9},
			{270, 4, 8, -96, -9, -96, -8},
		} {
			tiles := layout.Build(display("host", "darwin", 10, 20), []wire.Device{pc}, map[string]layout.Placement{
				"pc/main": {X: 10, Rotation: (actual + tc.turn) % 360, Scale: 200},
			})
			if tiles[1].W != 2*tc.w || tiles[1].H != 2*tc.h {
				t.Fatalf("rotation %d: %+v", tc.turn, tiles[1])
			}
			id, x, y, ok := layout.Enter(tiles, "host", wire.Event{X: 9, Y: 7, DX: 1}, true)
			if !ok || id != "pc" || x != tc.x || y != tc.y {
				t.Errorf("entry %d: %s %d %d", tc.turn, id, x, y)
			}
			id, x, y = layout.Step(tiles, id, x, y, 1, 0, true)
			if id != "pc" || x != tc.nextX || y != tc.nextY {
				t.Errorf("one pixel %d: %s %d %d", tc.turn, id, x, y)
			}
			id, x, y = layout.Step(tiles, id, x, y, -2, 0, true)
			if id != "host" || x != 9 || absDiff(y, 7) > 1 {
				t.Errorf("return %d: %s %d %d", tc.turn, id, x, y)
			}
		}
	}
}

func absDiff(a, b int) int { return max(a-b, b-a) }

func TestGapsAndSplitEdges(t *testing.T) {
	host := display("host", "darwin", 100, 100)
	tiles := layout.Build(host, []wire.Device{display("far", "windows", 100, 50), display("near", "windows", 100, 50), display("lower", "windows", 100, 50)}, map[string]layout.Placement{
		"far/main": {X: 220}, "near/main": {X: 110}, "lower/main": {X: 100, Y: 50},
	})
	e := wire.Event{X: 99, Y: 49, DX: 2}
	if _, _, _, ok := layout.Enter(tiles, "host", e, true); ok {
		t.Error("strict mode crossed gap")
	}
	if id, _, _, ok := layout.Enter(tiles, "host", e, false); !ok || id != "near" {
		t.Error("loose mode missed nearest display")
	}
	e.Y++
	if id, _, y, ok := layout.Enter(tiles, "host", e, true); !ok || id != "lower" || y != 0 {
		t.Error("split boundary")
	}
	id, x, y := layout.Step(tiles, "near", 0, 12, -5, 0, true)
	if id != "near" || x != 0 || y != 12 {
		t.Error("strict return crossed gap")
	}
	id, x, y = layout.Step(tiles, id, x, y, -1, 0, false)
	if id != "host" || x != 99 || y != 12 {
		t.Error("loose return missed")
	}
}

func TestFastDiagonal(t *testing.T) {
	tiles := layout.Build(display("host", "darwin", 100, 100), []wire.Device{display("pc", "windows", 100, 100), display("top", "windows", 100, 50), display("bottom", "windows", 100, 50)}, map[string]layout.Placement{
		"pc/main": {X: 100}, "top/main": {X: 200}, "bottom/main": {X: 200, Y: 50},
	})
	// The motion crosses the right edge at y=45, before reaching y=65.
	id, x, y := layout.Step(tiles, "pc", 94, 40, 25, 25, true)
	if id != "top" || x != 0 || y != 45 {
		t.Fatalf("got %s %d %d", id, x, y)
	}
}

func BenchmarkFiveScreenHandoff(b *testing.B) {
	tiles := reference()
	b.ReportAllocs()
	for b.Loop() {
		id, x, y, _ := layout.Enter(tiles, "studio", wire.Event{X: 5119, Y: 200, DX: 1}, true)
		layout.Step(tiles, id, x, y, -1, 0, true)
	}
}

func TestAutoPlacementBesidePortrait(t *testing.T) {
	host := display("host", "darwin", 1600, 900)
	host.Screens = append(host.Screens, wire.Screen{ID: "portrait", X: -1080, W: 1080, H: 1920, Rotation: 90}, wire.Screen{ID: "right", X: 1600, W: 1600, H: 900})
	pc, book := display("pc", "windows", 1920, 1080), display("book", "darwin", 1728, 1117)
	for _, peers := range [][]wire.Device{{pc, book}, {book, pc}} {
		tiles := layout.Build(host, peers, nil)
		// The book is slightly wider than the middle screen. It should
		// slide right instead of overlapping the taller left monitor.
		for _, tile := range tiles {
			if tile.Device == "book" && (tile.X != 0 || tile.Y != 900) ||
				tile.Device == "pc" && tile.X != 3200 {
				t.Fatalf("unexpected placement %+v", tile)
			}
		}
	}
}

// Three native screens below a PC. The portrait display is lower on the
// physical desk than in the OS configuration.
func TestIndependentHostDisplays(t *testing.T) {
	host := wire.Device{ID: "mac", Screens: []wire.Screen{
		{ID: "main", W: 1600, H: 900},
		{ID: "right", X: 1600, W: 1600, H: 900},
		{ID: "left", X: -900, Y: -200, W: 900, H: 1600, Rotation: 90},
	}}
	tiles := layout.Build(host, []wire.Device{display("pc", "windows", 2500, 1080)}, map[string]layout.Placement{
		"mac/left": {X: -900, Y: 160, Rotation: 270, Scale: 200},
		"pc/main":  {X: -400, Y: -1080},
	})
	if tiles[0].Y != 0 || tiles[1].X != 1600 || tiles[2].Y != 160 || tiles[2].Screen.Y != -200 ||
		tiles[2].Rotation != 90 || tiles[2].Scale != 100 || tiles[2].W != 900 {
		t.Fatalf("misplaced screens %+v", tiles)
	}
	for _, tc := range []struct {
		name string
		e    wire.Event
		want string
		x, y int
	}{
		{"native seam", wire.Event{X: 1606, Y: 330, DX: 8}, "", 0, 0},
		{"adjusted seam", wire.Event{X: 0, Y: 400, DX: -1}, "", 0, 0},
		{"past original seam", wire.Event{X: -6, Y: 400, DX: -8}, "", 0, 0},
		{"reverse", wire.Event{X: 6, Y: 40, DX: 8}, "", 0, 0},
		{"blocked part of old seam", wire.Event{X: -5, Y: 159, DX: -8}, "", 0, 0},
		{"first shared pixel", wire.Event{X: 0, Y: 160, DX: -1}, "", 0, 0},
		{"no strict connection", wire.Event{X: -20, Y: -200, DY: -1}, "", 0, 0},
		{"above main", wire.Event{X: 100, Y: 0, DY: -2}, "pc", 500, 1079},
		{"above right", wire.Event{X: 2088, Y: 0, DY: -2}, "pc", 2488, 1079},
	} {
		id, x, y, ok := layout.Enter(tiles, "mac", tc.e, true)
		if ok != (tc.want != "") || id != tc.want || x != tc.x || y != tc.y {
			t.Errorf("%s: got %q (%d,%d) %v", tc.name, id, x, y, ok)
		}
	}
	id, x, y, ok := layout.Enter(tiles, "mac", wire.Event{X: -20, Y: -200, DY: -1}, false)
	if !ok || id != "pc" || x != 380 || y != 1079 {
		t.Fatalf("gap above portrait: %s (%d,%d)", id, x, y)
	}
	id, x, y = layout.Step(tiles, id, x, y, 0, 1, false)
	if id != "mac" || x != -20 || y != -200 {
		t.Fatalf("return to portrait: %s (%d,%d)", id, x, y)
	}
}
