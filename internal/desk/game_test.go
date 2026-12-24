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
	if !src.directed.Load() {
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
