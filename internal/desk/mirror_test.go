package desk

import (
	"encoding/json"
	"slices"
	"testing"

	"omnikvm/internal/layout"
	"omnikvm/internal/wire"
)

func TestClientsMirrorHostDesk(t *testing.T) {
	h := testMachine(t, "Studio", "darwin",
		wire.Screen{ID: "main", W: 1600, H: 900},
		wire.Screen{ID: "portrait", X: -900, W: 900, H: 1600, Rotation: 90})
	pc := testMachine(t, "PC", "windows", wire.Screen{ID: "main", W: 800, H: 400})
	book := testMachine(t, "Book", "darwin", wire.Screen{ID: "main", W: 1200, H: 800})
	pc.must(t, action{Action: "setting", Key: "map", Value: false})
	h.must(t, action{Action: "start", Role: "host"})
	join(t, h, pc)
	join(t, h, book)

	// Compare the data that determines the visible paths, including which
	// displays are unavailable. Device order does not affect the drawing.
	mirrored := func(reason, active string, clients ...*machine) {
		t.Helper()
		waitFor(t, reason, func() bool {
			want := h.snapshot()
			if want.HostID != h.local.ID || want.Active != active || len(want.Tiles) != 2+len(clients) {
				return false
			}
			for _, client := range clients {
				got := client.snapshot()
				if got.HostID != want.HostID || got.Active != active || got.Settings.Clamp != want.Settings.Clamp ||
					!slices.Equal(got.Tiles, want.Tiles) || len(got.DeskDevices) != 1+len(clients) {
					return false
				}
				for _, m := range append([]*machine{h}, clients...) {
					d := m.snapshot().Local
					if !slices.ContainsFunc(got.DeskDevices, func(item deskDevice) bool {
						return item.ID == d.ID && item.Name == d.Name && item.OS == d.OS &&
							item.Ready == m.ready.Load() && slices.Equal(item.Screens, d.Screens)
					}) {
						return false
					}
				}
			}
			return true
		})
	}
	mirrored("all four displays after approval", "", pc, book)
	h.must(t, action{Action: "place", Device: h.local.ID, Screen: "portrait",
		Placement: layout.Placement{X: -900, Y: 125, Rotation: 90, Scale: 100}})
	mirrored("independent host position", "", pc, book)
	movePC := action{Action: "place", Device: pc.local.ID, Screen: "main",
		Placement: layout.Placement{X: 400, Y: -1000, Rotation: 90, Scale: 125}}
	h.must(t, movePC)
	h.must(t, action{Action: "setting", Key: "clamp", Value: true})
	mirrored("rotated PC above host and strict edges", "", pc, book)
	book.ready.Store(false)
	book.refresh()
	mirrored("unavailable receiver stays visible", "", pc, book)
	book.ready.Store(true)
	book.refresh()
	mirrored("receiver available again", "", pc, book)

	// A screen in the mirrored layout is neither a control connection
	// nor permission for a client to rearrange another machine.
	view := book.snapshot()
	if len(view.Peers) != 1 || view.Peers[0].ID != h.local.ID || book.enabled.Load() ||
		book.node.Send(pc.local.ID, wire.Message{Type: "status"}) || book.act(movePC) == nil || book.act(action{Action: "reset"}) == nil {
		t.Fatal("mirrored peer gained control access")
	}
	changed := book.watchPanel("")
	if !h.Capture(wire.Event{Kind: "move", X: 600, Y: 0, DY: -1}) {
		t.Fatal("missed top edge")
	}
	mirrored("active peer visible on both receivers", pc.local.ID, pc, book)
	select {
	case <-changed:
	default:
		t.Fatal("receiver panel did not wake on focus change")
	}
	if !h.Capture(wire.Event{Kind: "move", DY: 1}) {
		t.Fatal("missed host return")
	}
	mirrored("focus returned to host", "", pc, book)
	h.must(t, action{Action: "reset"})
	mirrored("restored default positions", "", pc, book)
	book.must(t, action{Action: "stop"})
	mirrored("departed receiver removed", "", pc)
	h.must(t, action{Action: "stop"})
	waitFor(t, "disconnect restores receiver's own layout and options", func() bool {
		got := pc.snapshot()
		return got.HostID == "" && got.Active == "" && !got.Settings.Clamp && !got.Settings.Map &&
			slices.Equal(got.Tiles, layout.Build(got.Local, nil, nil))
	})
	p, err := readConfig(pc.dir)
	if err != nil || p.Settings.Clamp || p.Settings.Map || len(p.Positions) > 0 {
		t.Fatal("mirrored preferences leaked to disk", err)
	}
}

func TestRejectInvalidMirrors(t *testing.T) {
	s := wire.Screen{ID: "main", W: 1920, H: 1080}
	h := testMachine(t, "Mac", "darwin", s)
	pc := testMachine(t, "PC", "windows", s)
	h.must(t, action{Action: "start", Role: "host"})
	join(t, h, pc)
	waitFor(t, "initial mirror", func() bool { return pc.snapshot().HostID == h.local.ID })
	source := h.snapshot()
	send := func(from, to *machine, view deskView) {
		data, err := json.Marshal(view)
		if err != nil {
			t.Fatal(err)
		}
		to.receive(from.local.ID, wire.Message{Type: "desk", Text: string(data)})
	}
	v := deskView{source.DeskDevices, slices.Clone(source.Tiles), true, pc.local.ID}
	// Only the host can publish. Even a well-formed message arriving at
	// another role must have no effect on either layout or focus.
	send(pc, h, v)
	if h.mirror != nil || h.snapshot().Active != "" {
		t.Fatal("client controlled the host view")
	}
	v.Tiles[1].W = 0
	send(h, pc, v)
	v.Tiles[1] = v.Tiles[0]
	send(h, pc, v)
	v.Tiles = source.Tiles[:1]
	send(h, pc, v)
	pc.receive(h.local.ID, wire.Message{Type: "focus", ID: "unknown"})
	got := pc.snapshot()
	if got.Active != "" || got.Settings.Clamp || !slices.Equal(got.Tiles, source.Tiles) {
		t.Fatal("invalid mirror replaced the last complete layout")
	}
}
