package desk

import (
	"sync/atomic"
	"testing"
	"time"

	"omnikvm/internal/window"
	"omnikvm/internal/wire"
)

// Each drag creates a new wrapper, even if it targets the same native window.
// Closing the source ends capture. Only the simulated Windows user sets gone.
type multiSource struct {
	*fakeSource
	key                   int
	gone, multi, restored atomic.Bool
}

func (s *multiSource) Closed() bool { return s.gone.Load() }
func (s *multiSource) SameWindow(other window.Source) bool {
	t, ok := other.(*multiSource)
	return ok && s.key == t.key
}
func (s *multiSource) SetMulti(v bool)                 { s.multi.Store(v) }
func (s *multiSource) Foreground() bool                { return s.key == 2 }
func (s *multiSource) RestoreDrop()                    { s.restored.Store(true) }
func (s *multiSource) PrepareClick(window.Input) error { return nil }
func (s *multiSource) Drop(x, y int) window.Source     { return s }

func (p *windowPair) dropTarget(t *testing.T, key int) *multiSource {
	t.Helper()
	src := &multiSource{fakeSource: &fakeSource{jpeg: p.src.jpeg, inputs: make(chan window.Input, 64)}, key: key}
	src.rev.Store(7)
	p.w.App.mu.Lock()
	p.w.native.Window.Begin = func(x, y int) window.Drag { return src }
	p.w.App.mu.Unlock()
	p.enter(t)
	p.drag(t)
	return src
}
func (p *windowPair) openTarget(t *testing.T, key, count int) (*multiSource, *fakeView) {
	t.Helper()
	prev := p.view.Load()
	src := p.dropTarget(t, key)
	waitFor(t, "independent preview", func() bool {
		v := p.view.Load()
		return v != nil && v != prev && v.last().Revision != 0 && !p.h.remote.Load() && len(p.h.snapshot().Window.Sessions) == count
	})
	return src, p.view.Load()
}

func (s *multiSource) expect(t *testing.T, kind string) window.Input {
	t.Helper()
	select {
	case in := <-s.inputs:
		if in.Kind != kind || in.Order != 0 {
			t.Fatalf("source %d got %+v, want %s", s.key, in, kind)
		}
		return in
	case <-time.After(3 * time.Second):
		t.Fatalf("source %d did not receive %s", s.key, kind)
		return window.Input{}
	}
}
func TestMultiWindowInputAndIndependentClose(t *testing.T) {
	p := newWindowPair(t)
	p.allow(t)
	a, va := p.openTarget(t, 1, 1)
	old := va.last().Revision
	b, vb := p.openTarget(t, 2, 2)
	a.expect(t, "release") // ordinary KVM handoff before dragging B
	waitFor(t, "original preview still updating", func() bool { return va.last().Revision > old && len(va.last().Image) > 0 })
	if !a.multi.Load() || !b.multi.Load() || va.title != vb.title || !p.live.Load() {
		t.Fatal("missing same-title previews")
	}
	va.send(window.Input{Kind: "click", X: 20, Y: 30, Revision: va.last().Revision})
	va.send(window.Input{Kind: "text", Text: "第一个窗口", Revision: va.last().Revision})
	a.expect(t, "click")
	if a.expect(t, "text").Text != "第一个窗口" {
		t.Fatal("wrong A input")
	}
	vb.send(window.Input{Kind: "click", X: 20, Y: 30, Revision: vb.last().Revision})
	a.expect(t, "release")
	b.expect(t, "click")
	// A delayed click and text on A's stream cannot reactivate it after B.
	p.w.App.mu.Lock()
	var prev *windowSession
	for _, s := range p.w.windows.sessions {
		if s.source == a {
			prev = s
		}
	}
	p.w.App.mu.Unlock()
	if prev == nil {
		t.Fatal("lost A")
	}
	p.w.applyWindowInput(prev, window.Input{Kind: "click", Revision: va.last().Revision, Order: 1})
	p.w.applyWindowInput(prev, window.Input{Kind: "text", Text: "迟到的输入", Revision: va.last().Revision})
	if len(a.inputs) != 0 {
		t.Fatal("stale input reached A")
	}

	if !va.send(window.Input{Kind: "close"}) {
		t.Fatal("Mac close failed")
	}
	waitFor(t, "only A disposed", func() bool { return va.closed.Load() && a.closed.Load() && len(p.w.snapshot().Window.Sessions) == 1 })
	if a.gone.Load() || len(a.inputs) != 0 || vb.closed.Load() || b.closed.Load() || !p.live.Load() || va.send(window.Input{Kind: "close"}) {
		t.Fatal("local close affected remote or sibling")
	}
	vb.send(window.Input{Kind: "text", Text: "继续", Revision: vb.last().Revision})
	if b.expect(t, "text").Text != "继续" {
		t.Fatal("input did not survive sibling close")
	}
	b.gone.Store(true)
	waitFor(t, "original destroyed closes viewer", func() bool {
		return vb.closed.Load() && b.closed.Load() && !p.live.Load() && !p.h.snapshot().Window.Active
	})
	if !p.h.snapshot().Window.Allowed {
		t.Fatal("closing a window revoked connection permission")
	}
}

func TestMultiWindowLimitAndDuplicate(t *testing.T) {
	p := newWindowPair(t)
	p.allow(t)
	var views []*fakeView
	var sources []*multiSource
	for i := 1; i <= maxSharedWindows; i++ {
		src, v := p.openTarget(t, i, i)
		views = append(views, v)
		sources = append(sources, src)
	}
	st := p.h.snapshot().Window
	if !st.Multi || st.Limit != 4 || len(st.Sessions) != 4 {
		t.Fatalf("bad limit: %+v", st)
	}
	dup := p.dropTarget(t, 1)
	waitFor(t, "raise duplicate even when full", func() bool { return dup.closed.Load() && dup.restored.Load() && views[0].raised.Load() == 1 })
	over := p.dropTarget(t, 5)
	waitFor(t, "refuse fifth", func() bool { return over.closed.Load() && over.restored.Load() && p.h.snapshot().Window.Notice != "" })
	if p.view.Load() != views[3] || len(p.h.snapshot().Window.Sessions) != 4 {
		t.Fatal("a duplicate or fifth view was created")
	}
	for i, v := range views {
		if v.closed.Load() || sources[i].closed.Load() {
			t.Fatal("unexpected replacement")
		}
	}
	p.h.must(t, action{Action: "window-raise", ID: st.Sessions[1].ID})
	if views[1].raised.Load() != 1 {
		t.Fatal("raised wrong view")
	}
	sources[0].gone.Store(true)
	waitFor(t, "Windows close disposes only the matching view", func() bool { return views[0].closed.Load() && len(p.h.snapshot().Window.Sessions) == 3 })
	if p.h.act(action{Action: "window-stop", ID: st.Sessions[0].ID}) == nil || p.h.act(action{Action: "window-raise", ID: st.Sessions[0].ID}) == nil {
		t.Fatal("accepted stale session")
	}
	p.h.must(t, action{Action: "window-stop", ID: st.Sessions[2].ID})
	waitFor(t, "panel closes third window", func() bool {
		return views[2].closed.Load() && sources[2].closed.Load() && len(p.w.snapshot().Window.Sessions) == 2
	})
	if views[1].closed.Load() || views[3].closed.Load() || !p.live.Load() {
		t.Fatal("incorrect sibling close")
	}
	p.w.must(t, action{Action: "window-stop"})
	waitFor(t, "stop all from Windows", func() bool { return views[1].closed.Load() && views[3].closed.Load() && !p.live.Load() })
}

func TestMultiWindowLegacyPeer(t *testing.T) {
	p := newWindowPair(t)
	p.allow(t)
	for _, m := range []*machine{p.h, p.w} {
		m.App.mu.Lock()
		for id := range m.flags {
			m.flags[id] &^= multiWindowFlag
		}
		m.App.mu.Unlock()
	}
	a, va := p.openTarget(t, 1, 1)
	b, vb := p.openTarget(t, 2, 1)
	waitFor(t, "single-window replacement", func() bool { return va.closed.Load() && a.closed.Load() })
	if a.multi.Load() || b.multi.Load() || vb.closed.Load() || p.h.snapshot().Window.Limit != 1 {
		t.Fatal("legacy peer got multi mode")
	}
	vb.send(window.Input{Kind: "click", Revision: vb.last().Revision})
	b.expect(t, "click")
}

// The keyboard/mouse and preview use independent connections. Deliberately
// deliver the release on the former after the latter has received a click.
func TestMultiWindowClickBeforeReturn(t *testing.T) {
	for _, closeFirst := range []bool{false, true} {
		name := "return"
		if closeFirst {
			name = "close"
		}
		t.Run(name, func(t *testing.T) {
			p := newWindowPair(t)
			p.allow(t)
			src, v := p.openTarget(t, 2, 1)
			old := v.last().Revision
			input := func(kind string) {
				p.w.receive(p.h.local.ID, wire.Message{Type: "input", Event: wire.Event{Kind: kind, X: 10, Y: 10}})
			}
			input("move")
			src.expect(t, "release")
			waitFor(t, "new preview during KVM", func() bool { return v.last().Revision > old })
			v.send(window.Input{Kind: "click", Revision: v.last().Revision})
			waitFor(t, "click pending KVM release", func() bool {
				p.w.App.mu.Lock()
				defer p.w.App.mu.Unlock()
				return p.w.windows.returned != nil
			})
			if len(src.inputs) > 0 {
				t.Fatal("click before release")
			}
			if closeFirst {
				if !v.send(window.Input{Kind: "close"}) {
					t.Fatal("Mac close rejected")
				}
				waitFor(t, "Mac detach cancels pending click", src.closed.Load)
			}
			input("release")
			if closeFirst {
				waitFor(t, "view closed", v.closed.Load)
				if len(src.inputs) > 0 {
					t.Fatal("replayed click after close")
				}
			} else {
				src.expect(t, "click")
			}
		})
	}
}
