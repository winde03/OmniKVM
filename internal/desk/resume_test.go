package desk

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"omnikvm/internal/layout"
	"omnikvm/internal/wire"
)

// Recreate the entire app from disk, including a new node and router. Reuse
// only the fake native platform and the directories of the closed instance.
func reopenDesk(t *testing.T, old *App) *App {
	t.Helper()
	device := wire.Device{Name: old.local.Name, OS: old.local.OS}
	app, err := newApp(old.dir, old.folder, device, old.native, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	if app.node.Addr() != "" || app.snapshot().Running {
		t.Fatal("sharing started before native callbacks were ready")
	}
	app.Resume()
	return app
}

func TestResumeHostSettingsAndExplicitStop(t *testing.T) {
	h := testMachine(t, "Studio", "darwin",
		wire.Screen{ID: "main", W: 1600, H: 900},
		wire.Screen{ID: "left", X: -900, W: 900, H: 1600, Rotation: 90})
	h.Resume()
	if h.snapshot().Running || h.node.Addr() != "" || h.enabled.Load() {
		t.Fatal("first launch must wait for a role")
	}
	h.must(t, action{Action: "start", Role: "host"})
	h.must(t, action{Action: "setting", Key: "map", Value: false})
	h.must(t, action{Action: "setting", Key: "clamp", Value: true})
	h.must(t, action{Action: "place", Device: h.local.ID, Screen: "left",
		Placement: layout.Placement{X: -900, Y: 130, Rotation: 90, Scale: 100}})
	before := h.snapshot()
	h.Close()

	host := reopenDesk(t, h.App)
	waitFor(t, "host automatically listening", func() bool {
		return host.snapshot().Running && host.node.Addr() != ""
	})
	got := host.snapshot()
	if got.Role != "host" || got.Local.ID != before.Local.ID || got.Settings != before.Settings ||
		!slices.Equal(got.Tiles, before.Tiles) || got.Active != "" || h.enabled.Load() {
		t.Fatalf("host did not restore its saved desk or captured input without a peer: %+v", got)
	}
	if err := host.act(action{Action: "stop"}); err != nil {
		t.Fatal(err)
	}
	host.Close()
	stopped := reopenDesk(t, host)
	if s := stopped.snapshot(); s.Running || stopped.node.Addr() != "" || s.Settings != before.Settings {
		t.Fatal("explicit stop must survive restart and retain settings")
	}
	if err := stopped.act(action{Action: "start", Role: "host"}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(stopped.snapshot().Tiles, before.Tiles) {
		t.Fatal("explicit stop discarded the layout")
	}
}

func TestResumeClientReconnectsWithoutReapproval(t *testing.T) {
	screen := wire.Screen{ID: "main", W: 1600, H: 900}
	h := testMachine(t, "Studio", "darwin", screen)
	pc := testMachine(t, "PC", "windows", screen)
	h.must(t, action{Action: "start", Role: "host"})
	join(t, h, pc)
	pc.must(t, action{Action: "setting", Key: "clip", Value: true})
	h.must(t, action{Action: "place", Device: pc.local.ID, Screen: "main",
		Placement: layout.Placement{X: 120, Y: -900, Scale: 100}})
	want := h.snapshot().Tiles
	edge := wire.Event{Kind: "move", X: 800, Y: 0, DY: -1}
	if !h.Capture(edge) {
		t.Fatal("could not enter client")
	}
	waitFor(t, "initial remote focus", func() bool { return pc.last("move") })
	pc.Close()
	waitFor(t, "host reclaimed disconnected peer", func() bool {
		return !h.enabled.Load() && !h.remote.Load() && pc.last("release")
	})

	// Keep the host listening on the original ephemeral loopback port.
	client := reopenDesk(t, pc.App)
	waitFor(t, "automatic paired session and mirrored layout", func() bool {
		s := client.snapshot()
		return s.Running && s.HostID == h.local.ID && len(s.Peers) == 1 &&
			s.Peers[0].Status == "online" && s.Peers[0].Ready && h.enabled.Load() &&
			pc.idle.Load() && slices.Equal(s.Tiles, want)
	})
	s := client.snapshot()
	if s.Role != "client" || s.Local.ID != pc.local.ID || !s.Settings.Clip ||
		s.Active != "" || h.snapshot().Active != "" || h.remote.Load() || !pc.last("release") {
		t.Fatal("reconnect lost preferences or replayed previous remote focus")
	}
	if !h.Capture(edge) {
		t.Fatal("restored session cannot route input")
	}
	waitFor(t, "input on reconnected client", func() bool { return pc.last("move") })
	if err := client.act(action{Action: "stop"}); err != nil {
		t.Fatal(err)
	}
	client.Close()
	stopped := reopenDesk(t, client)
	if s := stopped.snapshot(); s.Running || stopped.node.Addr() != "" || !s.Settings.Clip {
		t.Fatal("stopped receiver reconnected or lost preferences")
	}

	// Pausing leaves the pin intact. Selecting the same role is enough
	// to reconnect, without supplying an address or another pairing code.
	waitFor(t, "host observed pause", func() bool { return !h.enabled.Load() })
	if err := stopped.act(action{Action: "start", Role: "client"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "trusted host after restarting the same role", func() bool {
		return h.enabled.Load() && stopped.snapshot().HostID == h.local.ID
	})
	if err := stopped.act(action{Action: "forget", ID: h.local.ID}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "host removed from the receiver", func() bool {
		return !h.enabled.Load() && len(stopped.snapshot().Peers) == 0
	})
	stopped.Close()
	unpaired := reopenDesk(t, stopped)
	// The loopback transport has no discovery. Any retained pin would
	// immediately appear in Peers even before a dial completes.
	if s := unpaired.snapshot(); !s.Running || s.Role != "client" || len(s.Peers) != 0 ||
		s.HostID != "" || pc.idle.Load() || h.enabled.Load() {
		t.Fatal("forgotten host reappeared after restarting the client")
	}
}

func TestResumeLegacySettings(t *testing.T) {
	h := testMachine(t, "Studio", "darwin", wire.Screen{ID: "main", W: 1600, H: 900})
	h.Close()
	// 0.2.1 has no paused field.
	config := []byte(`{"role":"host","settings":{"map":false,"clip":true,"clamp":true},"positions":{}}`)
	if err := os.WriteFile(filepath.Join(h.dir, "options.json"), config, 0600); err != nil {
		t.Fatal(err)
	}
	a := reopenDesk(t, h.App)
	addr := a.node.Addr()
	a.Resume()
	if s := a.snapshot(); !s.Running || s.Role != "host" || s.Settings.Map || !s.Settings.Clip ||
		!s.Settings.Clamp || addr == "" || a.node.Addr() != addr || s.Notice != "" {
		t.Fatalf("legacy settings were not restored: %+v", s)
	}
}

func TestResumeInvalidRoleCanBeCorrected(t *testing.T) {
	h := testMachine(t, "Studio", "darwin", wire.Screen{ID: "main", W: 1600, H: 900})
	h.Close()
	if err := os.WriteFile(filepath.Join(h.dir, "options.json"), []byte(`{"role":"unknown"}`), 0600); err != nil {
		t.Fatal(err)
	}
	a := reopenDesk(t, h.App)
	if s := a.snapshot(); s.Running || a.node.Addr() != "" || s.Notice == "" {
		t.Fatal("invalid role should leave the role chooser available with an explanation")
	}
	if err := a.act(action{Action: "start", Role: "client"}); err != nil {
		t.Fatal(err)
	}
	if s := a.snapshot(); !s.Running || s.Role != "client" || s.Notice != "" {
		t.Fatal("manual selection did not clear the startup error")
	}
}

func TestStartCannotSaveRole(t *testing.T) {
	h := testMachine(t, "Studio", "darwin", wire.Screen{ID: "main", W: 1600, H: 900})
	// An existing directory at the destination makes the atomic rename fail.
	if err := os.Mkdir(filepath.Join(h.dir, "options.json"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := h.act(action{Action: "start", Role: "host"}); err == nil {
		t.Fatal("startup did not report a configuration write failure")
	}
	if s := h.snapshot(); s.Running || s.Role != "" || h.node.Addr() != "" || h.enabled.Load() {
		t.Fatal("failed role change left sharing running")
	}
}
