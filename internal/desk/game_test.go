package desk

import (
	"sync/atomic"
	"testing"

	"omnikvm/internal/window"
)

type gameTestSource struct {
	*fakeSource
	profile  atomic.Pointer[window.Profile]
	directed atomic.Bool
	prior    window.Profile
}

func (s *gameTestSource) SetDirected(enabled bool)          { s.directed.Store(enabled) }
func (s *gameTestSource) SetStreamProfile(p window.Profile) { s.profile.Store(&p) }
func (s *gameTestSource) Drop(x, y int) window.Source       { return s }
func (s *gameTestSource) Capture(lossless bool) (window.Frame, error) {
	f, err := s.fakeSource.Capture(lossless)
	p := *s.profile.Load()
	key := p != s.prior
	s.prior = p
	if err != nil || f.Status != "" || !p.Game.Valid() {
		return f, err
	}
	if p.DisableVideo {
		f.Fallback = "Mac 硬件解码不可用"
		return f, nil
	}
	codec := p.Game.Codec
	if codec == "auto" {
		codec = "h264"
	}
	f.Image = []byte{0, 0, 0, 1, 0x41, byte(s.n.Load())}
	if key {
		f.Image[4] = 0x65
	}
	f.StreamInfo = window.StreamInfo{Codec: codec, EncWidth: 160, EncHeight: 120, Capture: "WGC", Keyframe: key}
	f.Motion = true
	return f, nil
}

type gameTestView struct {
	*fakeView
	reject  atomic.Bool
	decoded atomic.Int64
	keys    atomic.Int32
}

func (v *gameTestView) SetGameKeys(on bool) {
	if on {
		v.keys.Store(1)
	} else {
		v.keys.Store(-1)
	}
}
func (v *gameTestView) PresentVideo(f window.Frame) bool {
	if v.reject.Load() {
		return false
	}
	v.decoded.Add(1)
	v.Present(f)
	return true
}
func TestGameEndToEnd(t *testing.T) {
	p := newWindowPair(t)
	cfg := window.DefaultGame()
	set := action{Action: "window-game", Game: cfg, Value: true}
	if p.h.act(set) == nil {
		t.Fatal("game enabled before grant")
	}
	p.allow(t)
	p.h.must(t, set)
	if saved, err := readConfig(p.h.dir); err != nil || !saved.GameStart || saved.Game != cfg {
		t.Fatal("game preferences not saved", err)
	}
	src := &gameTestSource{fakeSource: p.src}
	v := &gameTestView{fakeView: &fakeView{}}
	p.w.App.mu.Lock()
	p.w.native.Window.Begin = func(int, int) window.Drag { return src }
	p.w.App.mu.Unlock()
	p.h.App.mu.Lock()
	p.h.native.Window.Show = func(_ string, _, _ int, send func(window.Input) bool) window.View { v.send = send; return v }
	p.h.App.mu.Unlock()
	p.enter(t)
	p.drag(t)
	waitFor(t, "video frames", func() bool { return v.decoded.Load() > 5 })
	if !src.directed.Load() || v.keys.Load() != 1 || !p.h.snapshot().Window.GameKeys {
		t.Fatal("missing input negotiation")
	}
	session := func() windowEntry {
		st := p.h.snapshot().Window
		if st == nil || len(st.Sessions) != 1 {
			t.Fatal("no stream")
		}
		row := st.Sessions[0]
		if row.Stats == nil {
			row.Stats = &gameStats{}
		}
		return row
	}
	entry := session()
	if entry.Mode != window.Smooth || entry.Stats.Codec != "h264" || entry.Stats.Width != 160 || entry.Stats.Height != 120 || v.last().Width != 320 {
		t.Fatalf("unexpected profile %+v", entry)
	}
	set.ID = entry.ID
	set.Game = window.Game{Codec: "hevc", Edge: 2560, FPS: 120, Mbps: 65}
	p.h.must(t, set)
	waitFor(t, "live reconfiguration", func() bool { return session().Stats.Codec == "hevc" && src.profile.Load().Game == set.Game })
	v.reject.Store(true)
	waitFor(t, "decoder failure switches to JPEG", func() bool {
		stats := session().Stats
		return src.profile.Load().DisableVideo && stats.Codec == "jpeg" && stats.Fallback != "" && stats.Transport == "TLS"
	})
	if v.keys.Load() != 1 {
		t.Fatal("image fallback disabled game keys")
	}
	v.reject.Store(false)
	p.h.must(t, set)
	waitFor(t, "user retry after fallback", func() bool { return session().Stats.Codec == "hevc" && !src.profile.Load().DisableVideo })
	set.ID = "expired"
	if p.h.act(set) == nil {
		t.Fatal("expired session updated")
	}
	if err := p.h.setWindowMode(entry.ID, string(window.Auto)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "office mode", func() bool { return session().Stats.Codec == "jpeg" && !src.profile.Load().Game.Valid() })
	if v.keys.Load() != -1 {
		t.Fatal("office mode kept game input")
	}
	set.ID = entry.ID
	p.h.must(t, set)
	if v.keys.Load() != 1 {
		t.Fatal("live game mode did not re-enable keyboard")
	}
}
func TestGameLegacyAndLimits(t *testing.T) {
	p := newWindowPair(t)
	p.allow(t)
	for _, m := range []*machine{p.h, p.w} {
		m.App.mu.Lock()
		for id := range m.flags {
			m.flags[id] &^= gameWindowFlag
		}
		m.App.mu.Unlock()
	}
	if p.h.snapshot().Window.Game != nil || p.h.act(action{Action: "window-game", Game: window.DefaultGame()}) == nil {
		t.Fatal("accepted legacy game settings")
	}
	p.enter(t)
	p.moving.Store(true)
	p.drag(t)
	p.started(t)
	if s := p.h.snapshot().Window.Sessions[0]; s.Game != nil || s.Stats != nil {
		t.Fatal("legacy video enabled")
	}
	if _, ok := readGame(gameOffer(window.Game{Codec: "hevc", Edge: 3840, FPS: 240, Mbps: 150})); ok {
		t.Fatal("accepted invalid profile")
	}
}

func TestGameKeysAcrossWindowStreams(t *testing.T) {
	p := newWindowPair(t)
	p.allow(t)
	a, va := p.openTarget(t, 1, 1)
	old := va.last().Revision
	b, vb := p.openTarget(t, 2, 2)
	a.expect(t, "release")
	waitFor(t, "current input revision", func() bool { return va.last().Revision > old })
	rev := va.last().Revision
	// Only the explicit local click grants a game input owner.
	va.send(window.Input{Kind: "game-key-down", Code: 13, Revision: rev})
	va.send(window.Input{Kind: "game-key-down", Code: 126, Revision: old})
	for _, in := range []window.Input{
		{Kind: "down", Game: true, X: 70, Y: 95}, {Kind: "up", X: 70, Y: 95},
		{Kind: "game-key-down", Code: 56}, {Kind: "game-key-down", Code: 13},
		{Kind: "game-key-down", Code: 126}, {Kind: "game-key-down", Code: 49},
		{Kind: "game-key-up", Code: 49}, {Kind: "down", Game: true, Code: 1, X: 71, Y: 97},
		{Kind: "up", Code: 1, X: 71, Y: 97}, {Kind: "game-key-up", Code: 126},
	} {
		in.Revision = rev
		if !va.send(in) {
			t.Fatal("game event dropped", in)
		}
		in.Revision = 7
		if got := a.expect(t, in.Kind); got != in {
			t.Fatal(got, in)
		}
	}
	// B takes focus while Shift+W is still down in A. A late key-up
	// must not reach B or cancel its text entry.
	vb.send(window.Input{Kind: "click", X: 21, Y: 19, Revision: vb.last().Revision})
	a.expect(t, "release")
	b.expect(t, "click")
	va.send(window.Input{Kind: "game-key-up", Code: 13, Revision: rev})
	vb.send(window.Input{Kind: "text", Text: "你好", Revision: vb.last().Revision})
	if got := b.expect(t, "text"); got.Text != "你好" {
		t.Fatal(got)
	}
	va.send(window.Input{Kind: "down", Game: true, X: 72, Y: 12, Revision: rev})
	b.expect(t, "release")
	a.expect(t, "down")
	va.send(window.Input{Kind: "game-key-down", Code: 0, Revision: rev})
	a.expect(t, "game-key-down")
	va.send(window.Input{Kind: "release"})
	a.expect(t, "release")
}

func TestGameKeysLegacy040(t *testing.T) {
	p := newWindowPair(t)
	p.allow(t)
	for _, m := range []*machine{p.h, p.w} {
		m.App.mu.Lock()
		for id := range m.flags {
			m.flags[id] &^= gameKeysFlag
		}
		m.App.mu.Unlock()
	}
	src, v := p.openTarget(t, 1, 1)
	w := p.h.snapshot().Window
	if w.GameKeys || w.Game == nil {
		t.Fatal("wrong 0.4.0 capabilities")
	}
	r := v.last().Revision
	if v.send(window.Input{Kind: "down", Game: true, Revision: r}) || v.send(window.Input{Kind: "game-key-down", Code: 126, Revision: r}) {
		t.Fatal("extended key sent to legacy stream")
	}
	v.send(window.Input{Kind: "click", Revision: r})
	v.send(window.Input{Kind: "key", Code: 126, Revision: r})
	src.expect(t, "click")
	src.expect(t, "key")
}
