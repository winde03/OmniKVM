package desk

import (
	"bytes"
	"errors"
	"image"
	"image/jpeg"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"omnikvm/internal/layout"
	"omnikvm/internal/window"
	"omnikvm/internal/wire"
)

type fakeSource struct {
	jpeg                             []byte
	closed, paused, reject, lossless atomic.Bool
	rev                              atomic.Uint64
	n                                atomic.Int64
	inputs                           chan window.Input
}

func (s *fakeSource) Title() string { return "Windows 聊天" }
func (s *fakeSource) Capture(lossless bool) (window.Frame, error) {
	if s.closed.Load() {
		return window.Frame{}, net.ErrClosed
	}
	s.n.Add(1)
	s.lossless.Store(lossless)
	if s.paused.Load() {
		return window.Frame{Status: "请切回聊天窗口"}, nil
	}
	return window.Frame{Image: s.jpeg, Width: 320, Height: 240, Revision: s.rev.Load()}, nil
}
func (s *fakeSource) Apply(i window.Input) error {
	if s.closed.Load() || i.Kind != "release" && (s.paused.Load() || i.Revision != s.rev.Load()) {
		return net.ErrClosed
	}
	if i.Kind == "text" && s.reject.Load() {
		return errors.New("请重新点击输入框")
	}
	s.inputs <- i
	return nil
}
func (s *fakeSource) Close() { s.closed.Store(true) }

type stubDrag struct {
	src    *fakeSource
	moving *atomic.Bool
}

func (d stubDrag) Drop(x, y int) window.Source {
	if x == 0 && y == 54 && d.moving.Load() {
		return d.src
	}
	return nil
}

type fakeView struct {
	mu     sync.Mutex
	frame  window.Frame
	closed atomic.Bool
	blank  atomic.Bool
	raised atomic.Int32
	send   func(window.Input) bool
	x, y   int
	title  string
}

func (v *fakeView) Present(f window.Frame) {
	if len(f.Image) == 0 {
		v.blank.Store(true)
	}
	v.mu.Lock()
	v.frame = f
	v.mu.Unlock()
}
func (v *fakeView) last() window.Frame { v.mu.Lock(); defer v.mu.Unlock(); return v.frame }
func (v *fakeView) Raise()             { v.raised.Add(1) }
func (v *fakeView) Close()             { v.closed.Store(true) }

type windowPair struct {
	h, w         *machine
	src          *fakeSource
	moving, live atomic.Bool
	view         atomic.Pointer[fakeView]
}

func newWindowPair(t *testing.T) *windowPair {
	t.Helper()
	screen := wire.Screen{ID: "main", W: 640, H: 480}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 160, 120)), nil); err != nil {
		t.Fatal(err)
	}
	p := &windowPair{h: testMachine(t, "Mac", "darwin", screen), w: testMachine(t, "PC", "windows", screen), src: &fakeSource{jpeg: buf.Bytes(), inputs: make(chan window.Input, 64)}}
	p.src.rev.Store(7)
	p.h.App.mu.Lock()
	p.h.native.Window.Show = func(title string, x, y int, send func(window.Input) bool) window.View {
		v := &fakeView{send: send, x: x, y: y, title: title}
		p.view.Store(v)
		return v
	}
	p.h.App.mu.Unlock()
	p.w.App.mu.Lock()
	p.w.native.Window = WindowNative{
		Begin: func(x, y int) window.Drag {
			if x != 80 || y != 54 {
				return nil
			}
			return stubDrag{p.src, &p.moving}
		},
		At: func(x, y int) window.Source {
			if x == 80 && y == 54 {
				return p.src
			}
			return nil
		},
		Signal: func(active bool, stop func()) { p.live.Store(active) },
	}
	p.w.App.mu.Unlock()
	p.h.must(t, action{Action: "start", Role: "host"})
	join(t, p.h, p.w)
	waitFor(t, "capability", func() bool {
		h, w := p.h.snapshot().Window, p.w.snapshot().Window
		return h != nil && h.Supported && w != nil && w.Supported
	})
	return p
}
func (p *windowPair) allow(t *testing.T) {
	t.Helper()
	if p.w.act(action{Action: "window-allow", Value: true, ID: p.h.local.ID, Code: "old"}) == nil {
		t.Fatal("stale permission granted")
	}
	p.w.must(t, action{Action: "window-allow", Value: true, ID: p.h.local.ID, Code: p.w.snapshot().Window.Grant})
	waitFor(t, "receiver opt-in", func() bool { return p.h.snapshot().Window.Allowed })
}
func (p *windowPair) enter(t *testing.T) {
	t.Helper()
	if !p.h.Capture(wire.Event{Kind: "move", X: 639, Y: 54, DX: 1}) {
		t.Fatal("no handoff")
	}
	p.h.Capture(wire.Event{Kind: "move", DX: 80})
}
func (p *windowPair) drag(t *testing.T) {
	t.Helper()
	for _, e := range []wire.Event{{Kind: "button", Down: true}, {Kind: "move", DX: -85}, {Kind: "button"}} {
		if !p.h.Capture(e) {
			t.Fatalf("KVM leaked input: %+v", e)
		}
	}
}
func (p *windowPair) started(t *testing.T) *fakeView {
	t.Helper()
	waitFor(t, "first JPEG over paired stream", func() bool {
		v := p.view.Load()
		return v != nil && v.last().Revision != 0
	})
	v := p.view.Load()
	if v.title != "Windows 聊天" || v.y != 54 || v.x < 630 || v.x >= 640 ||
		!bytes.Equal(v.last().Image, p.src.jpeg) || v.last().Width != 320 || p.h.remote.Load() || !p.live.Load() || !p.w.last("release") {
		t.Fatal("invalid window handoff")
	}
	return v
}
func (p *windowPair) read(t *testing.T, kind string) window.Input {
	t.Helper()
	select {
	case i := <-p.src.inputs:
		if i.Kind != kind {
			t.Fatalf("want %s, got %+v", kind, i)
		}
		return i
	case <-time.After(3 * time.Second):
		t.Fatalf("no %s", kind)
	}
	return window.Input{}
}

func TestWindowTransferAndBack(t *testing.T) {
	p := newWindowPair(t)
	p.allow(t)
	p.enter(t)
	p.moving.Store(true)
	p.drag(t)
	v := p.started(t)
	rev := v.last().Revision
	for _, i := range []window.Input{
		{Kind: "down", X: 110, Y: 80}, {Kind: "drag", X: 155, Y: 86}, {Kind: "up", X: 160, Y: 86},
		{Kind: "wheel", DY: -30, X: 25, Y: 25}, {Kind: "text", Text: "你好吗？🙂"},
		{Kind: "key", Code: 36}, {Kind: "key", Code: 8, Mods: 2},
	} {
		i.Revision = rev
		if !v.send(i) {
			t.Fatalf("send failed: %+v", i)
		}
		got := p.read(t, i.Kind)
		i.Revision = 7
		if i != got {
			t.Fatalf("input changed: got %+v want %+v", got, i)
		}
	}
	if p.h.Capture(wire.Event{Kind: "key", Code: 0, Down: true}) {
		t.Fatal("stole local keyboard")
	}
	p.enter(t)
	p.read(t, "release")
	waitFor(t, "preview while driving Windows", func() bool { f := v.last(); return f.Status == "" && len(f.Image) > 0 && f.Revision > rev })
	p.h.Capture(wire.Event{Kind: "move", DX: -85})
	waitFor(t, "return to mac", func() bool { return v.last().Revision > rev && v.last().Status == "" })
	if !v.send(window.Input{Kind: "text", Text: "stale", Revision: rev}) ||
		!v.send(window.Input{Kind: "click", Revision: v.last().Revision}) {
		t.Fatal("send after pause")
	}
	p.read(t, "click")
	p.src.paused.Store(true)
	waitFor(t, "loss of focus", func() bool { return v.last().Status == "请切回聊天窗口" })
	p.read(t, "release")
	p.src.rev.Add(1)
	p.src.paused.Store(false)
	waitFor(t, "focus restored", func() bool { return v.last().Status == "" })
	v.send(window.Input{Kind: "close"})
	waitFor(t, "stop on native close", func() bool { return v.closed.Load() && p.src.closed.Load() && !p.live.Load() })
	if !p.h.snapshot().Window.Allowed || !p.w.snapshot().Ready {
		t.Fatal("closing a view changed pairing")
	}
}

func TestWindowConsentAndHotkey(t *testing.T) {
	p := newWindowPair(t)
	if p.h.act(action{Action: "window-allow", Value: true}) == nil {
		t.Fatal("host granted itself consent")
	}
	p.moving.Store(true)
	p.enter(t)
	p.drag(t)
	p.h.Capture(wire.Event{Kind: "move", DX: 80})
	waitFor(t, "ordinary movement", func() bool {
		p.w.App.mu.Lock()
		defer p.w.App.mu.Unlock()
		return p.w.pointerX == 80
	})
	if p.view.Load() != nil || p.src.n.Load() != 0 || !p.h.remote.Load() {
		t.Fatal("capture without permission")
	}
	p.allow(t)
	p.moving.Store(false)
	p.drag(t)
	p.h.Capture(wire.Event{Kind: "move", DX: 80})
	for _, code := range []int{59, 58, 13} {
		p.h.Capture(wire.Event{Kind: "key", Code: code, Down: true})
	}
	v := p.started(t)
	p.w.mu.Lock()
	for _, e := range p.w.events {
		if e.Kind == "key" && e.Code == 13 {
			p.w.mu.Unlock()
			t.Fatal("hotkey W leaked to PC")
		}
	}
	p.w.mu.Unlock()
	p.w.must(t, action{Action: "window-allow", Value: false})
	waitFor(t, "revoke on receiver", func() bool { return v.closed.Load() && p.src.closed.Load() && !p.h.snapshot().Window.Allowed })
}
func TestWindowClosesWithPeer(t *testing.T) {
	p := newWindowPair(t)
	p.allow(t)
	p.enter(t)
	p.moving.Store(true)
	p.drag(t)
	v := p.started(t)
	p.h.must(t, action{Action: "stop"})
	// Closing the picture stream can precede the independent control
	// connection's offline callback. Only that callback revokes consent.
	waitFor(t, "disconnect", func() bool {
		return v.closed.Load() && p.src.closed.Load() && !p.live.Load() && p.w.snapshot().Window == nil
	})
	p.w.App.mu.Lock()
	defer p.w.App.mu.Unlock()
	if p.w.windows.allowed != "" {
		t.Fatal("permission survived connection")
	}
}

// The next movement can arrive on the Mac before the Windows move loop has
// acknowledged the drop. That race must not warp the pointer a second time.
func TestLateWindowConfirmation(t *testing.T) {
	for _, interrupt := range []bool{false, true} {
		var serial int64
		var transitions int
		r := router{hostID: "mac", remote: func(on bool, x, y int) { transitions++ }, send: func(_ string, m wire.Message) bool {
			if m.Type == "window-drop" {
				serial = m.Size
			}
			return true
		}}
		mac := wire.Device{ID: "mac", OS: "darwin", Screens: []wire.Screen{{ID: "m", W: 2560, H: 1440}, {ID: "r", X: 2560, W: 2560, H: 1440}, {ID: "l", X: -1692, Y: -875, W: 1692, H: 3008, Rotation: 90}}}
		win := wire.Device{ID: "win", OS: "windows", Screens: []wire.Screen{{ID: "w", W: 3840, H: 2160}}}
		r.configure(layout.Build(mac, []wire.Device{win}, map[string]layout.Placement{"win/w": {X: -16, Y: -1404, Scale: 65}}), true, Settings{})
		r.allowWindow("win", true)
		for _, e := range []wire.Event{{Kind: "move", X: 340, Y: 0, DY: -1}, {Kind: "move", DY: -400}, {Kind: "button", Down: true}, {Kind: "move", DY: 502}, {Kind: "button"}, {Kind: "move", DY: 2}} {
			if !r.capture(e) {
				t.Fatal("missed handoff")
			}
		}
		if serial == 0 || r.current() != "" {
			t.Fatal("did not return to mac")
		}
		if interrupt {
			r.capture(wire.Event{Kind: "button", Down: true})
			r.capture(wire.Event{Kind: "button"})
		}
		x, y, ok := r.takeWindow("win", serial)
		if ok == interrupt || transitions != 2 || ok && (x != 340 || y != 3) {
			t.Fatalf("stale accept or cursor jump, %v %d %d %d", ok, x, y, transitions)
		}
		if _, _, ok := r.takeWindow("win", serial); ok {
			t.Fatal("replayed request")
		}
	}
}

// An edge drop keeps working after a sideways adjustment. Pulling back
// before releasing, or crossing a native seam, must keep the window on PC.
func TestWindowSlideAlongEdge(t *testing.T) {
	for _, tc := range []struct {
		name   string
		dx     int
		native bool
		want   bool
	}{
		{"slide", 0, false, true}, {"back", 1, false, false}, {"native", 0, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var serial int64
			r := router{hostID: "mac", remote: func(bool, int, int) {}, send: func(_ string, m wire.Message) bool {
				if m.Type == "window-drop" {
					serial = m.Size
				}
				return true
			}}
			mac := wire.Device{ID: "mac", Screens: []wire.Screen{{ID: "m", W: 640, H: 480}}}
			pc := wire.Device{ID: "pc", Screens: []wire.Screen{{ID: "w", W: 640, H: 480}}}
			if tc.native {
				pc.Screens = append(pc.Screens, wire.Screen{ID: "left", X: -640, W: 640, H: 480})
			}
			r.configure(layout.Build(mac, []wire.Device{pc}, map[string]layout.Placement{"pc/w": {X: 640}, "pc/left": {X: 1280}}), true, Settings{})
			r.allowWindow("pc", true)
			r.focus("pc")
			r.x, r.y = 80, 54
			for _, e := range []wire.Event{{Kind: "button", Down: true}, {Kind: "move", DX: -80}, {Kind: "move", DX: tc.dx, DY: 32}, {Kind: "button"}} {
				if !r.capture(e) {
					t.Fatal("missed remote drag")
				}
			}
			if (serial != 0) != tc.want {
				t.Fatalf("unexpected drop serial %d", serial)
			}
			if tc.want {
				if x, y, ok := r.takeWindow("pc", serial); !ok || x != 636 || y != 86 {
					t.Fatalf("landing at %v,%v (%v)", x, y, ok)
				}
			}
		})
	}
}

func TestWindowInputRejectionPreservesPreview(t *testing.T) {
	p := newWindowPair(t)
	p.allow(t)
	p.enter(t)
	p.moving.Store(true)
	p.drag(t)
	v := p.started(t)
	if !p.src.lossless.Load() {
		t.Fatal("new receiver did not negotiate lossless images")
	}
	rev := v.last().Revision
	for _, kind := range []string{"down", "up"} {
		if !v.send(window.Input{Kind: kind, X: 41, Y: 89, Revision: rev}) {
			t.Fatal("click failed")
		}
		p.read(t, kind)
	}
	p.src.reject.Store(true)
	if !v.send(window.Input{Kind: "text", Text: "中", Revision: rev}) {
		t.Fatal("text send failed")
	}
	p.read(t, "release")
	waitFor(t, "live input hint", func() bool {
		f := v.last()
		return f.Hint == "请重新点击输入框" && f.Revision > rev && len(f.Image) > 0 && f.Status == ""
	})
	if v.blank.Load() {
		t.Fatal("input rejection blanked a live window")
	}
	p.src.reject.Store(false)
	v.send(window.Input{Kind: "key", Code: 36, Revision: rev})
	next := v.last().Revision
	v.send(window.Input{Kind: "click", X: 41, Y: 89, Revision: next})
	p.read(t, "click") // stale Return must never be replayed
	v.send(window.Input{Kind: "text", Text: "继续输入", Revision: next})
	if p.read(t, "text").Text != "继续输入" {
		t.Fatal("re-click could not resume input")
	}
	waitFor(t, "hint cleared", func() bool { return v.last().Hint == "" })
	if v.blank.Load() {
		t.Fatal("recovery flashed a blank frame")
	}
	p.src.paused.Store(true)
	waitFor(t, "real loss of foreground hides frame", func() bool { return v.blank.Load() && v.last().Status != "" })
}
