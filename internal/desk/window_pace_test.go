package desk

import (
	"bytes"
	"encoding/json"
	"image"
	"image/jpeg"
	"sync/atomic"
	"testing"
	"time"

	"omnikvm/internal/window"
	"omnikvm/internal/wire"
)

func TestWindowMotionRates(t *testing.T) {
	for _, v := range []struct {
		mode         window.Mode
		moving       bool
		active, idle int
	}{
		{"", false, 30, 6}, {window.Auto, true, 60, 6}, {window.Auto, false, 30, 6},
		{window.Smooth, true, 60, 30}, {window.Sharp, false, 30, 6},
	} {
		if capturePeriod(v.mode, v.moving, true) != time.Second/time.Duration(v.active) || capturePeriod(v.mode, v.moving, false) != time.Second/time.Duration(v.idle) {
			t.Fatal(v)
		}
	}
	var b motionBudget
	period := time.Second / 60
	p := b.profile(window.Smooth)
	if p.LongEdge != 1280 {
		t.Fatal(p)
	}
	b.observe(25*time.Millisecond, period)
	b.observe(25*time.Millisecond, period)
	if b.profile(window.Smooth) != p {
		t.Fatal("overreacted to jitter")
	}
	b.observe(25*time.Millisecond, period)
	if b.profile(window.Smooth).LongEdge >= p.LongEdge {
		t.Fatal("did not reduce workload")
	}
	for range 40 {
		b.observe(80*time.Millisecond, period)
	}
	low := b.profile(window.Smooth)
	if low.LongEdge != 640 {
		t.Fatal("minimum resolution", low)
	}
	for range 59 {
		b.observe(6*time.Millisecond, period)
	}
	if b.profile(window.Smooth) != low {
		t.Fatal("recovered too early")
	}
	b.observe(6*time.Millisecond, period)
	if b.profile(window.Smooth).LongEdge <= low.LongEdge {
		t.Fatal("did not recover")
	}
	if b.profile(window.Auto).LongEdge != 1600 {
		t.Fatal("mode switch kept congestion")
	}
}
func TestWindowMotionReceiverCounts(t *testing.T) {
	var r receivedFrames
	base := time.Now()
	for i := range 120 {
		r.add(base.Add(time.Duration(i) * time.Second / 60))
	}
	if n := r.count(base.Add(1999 * time.Millisecond)); n != 60 {
		t.Fatal(n)
	}
	if n := r.count(base.Add(2500 * time.Millisecond)); n != 29 {
		t.Fatal(n)
	}
	if n := r.count(base.Add(3100 * time.Millisecond)); n != 0 {
		t.Fatal(n)
	}
}

func TestWindowMotionNegotiation(t *testing.T) {
	p := newWindowPair(t)
	p.allow(t)
	_, a := p.openTarget(t, 1, 1)
	_, b := p.openTarget(t, 2, 2)
	list := p.h.snapshot().Window.Sessions
	if list[0].Mode != window.Auto || list[0].FPS == nil || *list[0].FPS == 0 || list[1].Mode != window.Auto {
		t.Fatal(list)
	}
	for _, bad := range []action{
		{Action: "window-mode", ID: list[0].ID, Mode: "fake"},
		{Action: "window-mode", ID: "invalid", Mode: "smooth"},
		{Action: "window-mode", Mode: "sharp"},
	} {
		if p.h.act(bad) == nil {
			t.Fatal("bad mode accepted")
		}
	}
	if p.w.act(action{Action: "window-mode", ID: p.w.snapshot().Window.Sessions[0].ID, Mode: "smooth"}) == nil {
		t.Fatal("client accepted host action")
	}
	p.h.must(t, action{Action: "window-mode", ID: list[0].ID, Mode: "smooth"})
	p.h.must(t, action{Action: "window-mode", ID: list[1].ID, Mode: "sharp"})
	waitFor(t, "independent window modes over the paired channel", func() bool {
		p.w.App.mu.Lock()
		defer p.w.App.mu.Unlock()
		a, b := p.w.windows.sessions[1], p.w.windows.sessions[2]
		return a != nil && b != nil && a.mode == window.Smooth && b.mode == window.Sharp
	})
	p.w.receive(p.h.local.ID, wire.Message{Type: "window-mode", Size: 1, Text: "unsupported"})
	p.w.App.mu.Lock()
	mode := p.w.windows.sessions[1].mode
	p.w.App.mu.Unlock()
	if mode != window.Smooth || a.closed.Load() || b.closed.Load() {
		t.Fatal("invalid control changed the session")
	}
	a.send(window.Input{Kind: "close"})
	waitFor(t, "closed", a.closed.Load)
	if p.h.act(action{Action: "window-mode", ID: list[0].ID, Mode: "auto"}) == nil {
		t.Fatal("stale ID")
	}
}
func TestWindowMotionLegacy032(t *testing.T) {
	p := newWindowPair(t)
	p.allow(t)
	for _, m := range []*machine{p.h, p.w} {
		m.App.mu.Lock()
		for id := range m.flags {
			m.flags[id] &^= motionWindowFlag
		}
		m.App.mu.Unlock()
	}
	src, _ := p.openTarget(t, 1, 1)
	it := p.h.snapshot().Window.Sessions[0]
	raw, _ := json.Marshal(it)
	if !src.multi.Load() || !src.lossless.Load() || bytes.Contains(raw, []byte("mode")) || bytes.Contains(raw, []byte("fps")) {
		t.Fatal(string(raw))
	}
	if p.h.act(action{Action: "window-mode", ID: it.ID, Mode: "smooth"}) == nil {
		t.Fatal("control on unsupported peer")
	}
}

// Simulate two changing game frames. The first Mac delivery can be held to
// prove the next capture overlaps it, without more queued frames behind it.
type changingSource struct {
	*fakeSource
	profile atomic.Pointer[window.Profile]
	other   []byte
}

func (s *changingSource) SetStreamProfile(p window.Profile) { s.profile.Store(&p) }
func (s *changingSource) Drop(x, y int) window.Source       { return s }
func (s *changingSource) Capture(lossless bool) (window.Frame, error) {
	f, err := s.fakeSource.Capture(lossless)
	if s.n.Load()%2 == 0 {
		f.Image = s.other
	}
	f.Motion = true
	return f, err
}

type heldView struct {
	*fakeView
	started  chan struct{}
	resume   chan struct{}
	received atomic.Int64
}

func (v *heldView) Present(f window.Frame) {
	if v.received.Add(1) == 1 {
		close(v.started)
		<-v.resume
	}
	v.fakeView.Present(f)
}

func TestWindowMotionBoundedOverlap(t *testing.T) {
	p := newWindowPair(t)
	p.allow(t)
	var buf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 160, 120))
	for i := range img.Pix {
		img.Pix[i] = 255
	}
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	src := &changingSource{fakeSource: p.src, other: buf.Bytes()}
	v := &heldView{fakeView: &fakeView{}, started: make(chan struct{}), resume: make(chan struct{})}
	defer func() {
		select {
		case <-v.resume:
		default:
			close(v.resume)
		}
	}()
	p.w.App.mu.Lock()
	p.w.native.Window.Begin = func(x, y int) window.Drag { return src }
	p.w.App.mu.Unlock()
	p.h.App.mu.Lock()
	p.h.native.Window.Show = func(title string, x, y int, send func(window.Input) bool) window.View { v.send = send; return v }
	p.h.App.mu.Unlock()
	p.enter(t)
	p.drag(t)
	select {
	case <-v.started:
	case <-time.After(2 * time.Second):
		t.Fatal("no video")
	}
	waitFor(t, "overlap video capture", func() bool { return src.n.Load() == 2 })
	time.Sleep(75 * time.Millisecond)
	if src.n.Load() != 2 || v.received.Load() != 1 {
		t.Fatal("unbounded queue", src.n.Load())
	}
	close(v.resume)
	waitFor(t, "fresh frames after stall", func() bool { return v.received.Load() >= 4 && src.profile.Load().LongEdge < 1600 })
	id := p.h.snapshot().Window.Sessions[0].ID
	p.h.must(t, action{Action: "window-mode", ID: id, Mode: "smooth"})
	waitFor(t, "applied profile", func() bool { return src.profile.Load().Mode == window.Smooth })
	v.send(window.Input{Kind: "click", Revision: v.last().Revision})
	p.read(t, "click")
	v.send(window.Input{Kind: "close"})
	waitFor(t, "cleanup during delivery", func() bool { return src.closed.Load() && v.closed.Load() })
}
