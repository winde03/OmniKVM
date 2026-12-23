package desk

import (
	"bytes"
	"errors"
	"net"
	"sync/atomic"
	"time"

	"omnikvm/internal/window"
)

// Images never use the queue that carries KVM input. A slow renderer
// or a slow connection is allowed to hold at most one outgoing frame.
func (a *App) streamWindow(s *windowSession) {
	c, err := a.node.DialWindow(s.peer)
	if err != nil {
		a.finishWindow(s, "未能打开窗口通道，请重新拖动。")
		return
	}
	defer c.Close()
	title := window.Caption(s.source.Title())
	a.mu.Lock()
	if !a.windows.live(s) {
		a.mu.Unlock()
		return
	}
	first := !a.windows.streaming()
	s.conn = c
	s.title = title
	a.syncCursor()
	if signal := a.native.Window.Signal; signal != nil && first {
		grant := a.windows.grant
		signal(true, func() {
			a.mu.Lock()
			defer a.mu.Unlock()
			if a.windows.grant == grant {
				a.endWindows("")
			}
		})
	}
	a.mu.Unlock()
	defer a.finishWindow(s, "")
	c.SetWriteDeadline(time.Now().Add(4 * time.Second))
	if window.WriteHello(c, window.Hello{Serial: s.serial, Title: title}) != nil {
		return
	}
	ack := make(chan struct{}, 1)
	go a.receiveWindowInputs(s, c, ack)
	tick := time.NewTimer(time.Hour)
	tick.Stop()
	defer tick.Stop()
	probe, _ := s.source.(interface{ Closed() bool })
	priority, _ := s.source.(interface{ Foreground() bool })
	config, _ := s.source.(interface{ SetStreamProfile(window.Profile) })
	var prev window.Frame
	var sent time.Time
	var budget motionBudget
	var captureCost, period time.Duration
	finished := make(chan flight, 1)
	pending := false
	// A finished send always has a slot for its result, including if this
	// session closes mid-capture. No input or frame locks are held here.
	finish := func() bool {
		if !pending {
			return true
		}
		select {
		case <-s.done:
			return false
		case result := <-finished:
			pending = false
			if result.err != nil {
				if errors.Is(result.err, errFrameAck) {
					a.finishWindow(s, result.err.Error())
				}
				return false
			}
			if prev.Motion {
				budget.observe(max(captureCost, result.duration), period)
			}
			return true
		}
	}
	for {
		if probe != nil && probe.Closed() {
			return
		}
		// Keep the original synchronous behavior for text and older peers.
		// For games, consume a completed ACK now if available, otherwise
		// prepare one more image while the prior frame is on the wire.
		if pending && (!prev.Motion || len(finished) > 0) && !finish() {
			return
		}
		a.mu.Lock()
		mode, live := s.mode, a.windows.live(s)
		a.mu.Unlock()
		if !live {
			return
		}
		foreground := !s.multi || priority == nil || priority.Foreground()
		if config != nil {
			config.SetStreamProfile(budget.profile(mode))
		}
		started := time.Now()
		f, err := a.nextFrame(s)
		captured := time.Now()
		if !finish() {
			return
		}
		if err != nil {
			f = window.Frame{Status: window.Caption(err.Error())}
			c.SetWriteDeadline(time.Now().Add(time.Second))
			_ = window.WriteFrame(c, f)
			a.finishWindow(s, f.Status)
			return
		}
		a.mu.Lock()
		current := a.windows.live(s) && s.mode == mode && (f.Revision == 0 || f.Revision == s.revision)
		a.mu.Unlock()
		// Discard stale work after congestion or a mid-capture mode change.
		// A status/blank must still be sent promptly.
		if !current || f.Motion && time.Since(captured) > 50*time.Millisecond {
			continue
		}
		changed := f.Revision != prev.Revision || f.Status != prev.Status || f.Hint != prev.Hint || !bytes.Equal(f.Image, prev.Image)
		wait := capturePeriod(mode, f.Motion, foreground)
		if (f.Status != "" || len(f.Image) > 0) && (changed || time.Since(sent) > time.Second) {
			prev = f
			captureCost = captured.Sub(started)
			period = wait
			sent = time.Now()
			pending = true
			go deliverFrame(c, f, ack, s.done, finished)
		}
		if left := wait - time.Since(started); left > 0 {
			tick.Reset(left)
			select {
			case <-s.done:
				return
			case <-tick.C:
			}
		}
	}
}

// The native window owns its geometry revision. A second, monotonically
// increasing revision covers pauses caused by normal KVM handoffs.
func (a *App) nextFrame(s *windowSession) (window.Frame, error) {
	const away = "键鼠正在控制 Windows，回到 Mac 后可继续"
	a.mu.Lock()
	if !a.windows.live(s) {
		a.mu.Unlock()
		return window.Frame{}, net.ErrClosed
	}
	if a.inputOpen && !s.multi {
		a.mu.Unlock()
		return window.Frame{Status: away}, nil
	}
	rev := s.revision
	a.mu.Unlock()

	f, err := s.source.Capture(s.lossless)
	if err != nil {
		return window.Frame{}, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.windows.live(s) {
		return window.Frame{}, net.ErrClosed
	}
	if a.inputOpen && !s.multi {
		return window.Frame{Status: away}, nil
	}
	if f.Status != "" {
		s.feedback = ""
		if !s.blocked {
			a.pauseWindow(s)
		}
		return window.Frame{Status: f.Status}, nil
	}
	if s.revision != rev || len(f.Image) == 0 {
		return window.Frame{}, nil
	}
	if s.blocked || f.Revision != s.nativeRevision || f.Width != s.w || f.Height != s.h {
		s.revision++
		s.blocked = false
		s.nativeRevision = f.Revision
		s.w, s.h = f.Width, f.Height
	}
	f.Revision = s.revision
	if s.feedback != "" {
		f.Hint = s.feedback
	}
	s.lastFrame = time.Now()
	return f, nil
}

func (a *App) receiveWindowInputs(s *windowSession, c net.Conn, ack chan<- struct{}) {
	defer a.finishWindow(s, "")
	for {
		in, err := window.ReadInput(c)
		if err != nil || in.Kind == "close" {
			return
		}
		if in.Kind == "ack" {
			select {
			case ack <- struct{}{}:
			default:
				return
			}
			continue
		}
		a.applyWindowInput(s, in)
	}
}

// Only a click can change the input owner. Each picture stream is
// independently ordered, so the newest click on AppKit's single main thread
// takes precedence over late events on the other connections.
func (a *App) applyWindowInput(s *windowSession, in window.Input) {
	w := &a.windows
	a.mu.Lock()
	defer a.mu.Unlock()
	valid := func() bool {
		return w.live(s) && a.ready() && w.allowed == s.peer && !a.inputOpen
	}
	click := in.Kind == "click" || in.Kind == "down"
	// A click on the new live preview can beat the release on the separate
	// KVM connection. Wait only on this stream, never in the mouse hook.
	// Old frames, keyboard events and gestures from before the handoff are
	// ineligible. A new handoff changes the revision before we can proceed.
	if a.inputOpen && s.multi && click && w.live(s) && w.allowed == s.peer &&
		!s.blocked && in.Revision != 0 && in.Revision == s.revision && in.Order > w.lastClick {
		if w.returned == nil {
			w.returned = make(chan struct{})
		}
		returned := w.returned
		a.mu.Unlock()
		select {
		case <-returned:
		case <-s.done:
			a.mu.Lock()
			return
		case <-time.After(120 * time.Millisecond):
			a.mu.Lock()
			return
		}
		a.mu.Lock()
	}
	if !valid() {
		return
	}
	if in.Kind == "release" {
		if !s.multi || w.input == s {
			w.input = nil
			s.source.Apply(in)
		}
		return
	}
	if s.blocked || in.Revision == 0 || in.Revision != s.revision {
		return
	}
	order := in.Order
	in.Order = 0
	rev := in.Revision
	in.Revision = s.nativeRevision
	var err error
	if s.multi {
		if click {
			if order == 0 || order <= w.lastClick {
				return
			}
			w.lastClick = order
			if old := w.input; old != nil && old != s {
				old.source.Apply(window.Input{Kind: "release"})
			}
			w.input = s
			if prep, ok := s.source.(interface{ PrepareClick(window.Input) error }); ok {
				// A slow OS foreground request cannot hold the app lock,
				// block KVM return or outlive a revocation as an input.
				current := func() bool {
					return valid() && w.input == s && order == w.lastClick && !s.blocked &&
						s.revision == rev && s.nativeRevision == in.Revision
				}
				a.mu.Unlock()
				w.activate.Lock()
				a.mu.Lock()
				if !current() {
					w.activate.Unlock()
					return
				}
				if time.Since(s.lastFrame) <= 1500*time.Millisecond {
					a.mu.Unlock()
					err = prep.PrepareClick(in)
					a.mu.Lock()
				}
				w.activate.Unlock()
				if !current() {
					return
				}
			}
		} else if w.input != s {
			return
		}
	}
	if err == nil {
		if time.Since(s.lastFrame) > 1500*time.Millisecond {
			err = errors.New("画面更新较慢，请核对内容后重新点击")
		} else {
			err = s.source.Apply(in)
		}
	}
	if err != nil {
		a.pauseWindow(s)
		s.feedback = window.Caption(err.Error())
	} else if click {
		s.feedback = ""
	}
}

// Register the viewer before reading frames. A peer cannot open an
// unsolicited window, even if it has a valid paired TLS connection.
func (a *App) acceptWindow(id string, c net.Conn) {
	defer c.Close()
	c.SetReadDeadline(time.Now().Add(4 * time.Second))
	h, err := window.ReadHello(c)
	if err != nil {
		return
	}
	a.mu.Lock()
	s := a.windows.find(id, h.Serial)
	if !a.ready() || a.prefs.Role != "host" || !a.canWindow(id) || a.flags[id]&allowWindowFlag == 0 ||
		s == nil || s.peer != id || s.serial != h.Serial || s.conn != nil || s.source != nil {
		a.mu.Unlock()
		return
	}
	s.title = h.Title
	s.conn = c
	queue := make(chan window.Input, 96)
	var closing atomic.Bool
	send := func(i window.Input) bool {
		if closing.Load() || !i.Valid() {
			return false
		}
		select {
		case <-s.done:
			return false
		default:
		}
		if s.multi && (i.Kind == "down" || i.Kind == "click") {
			i.Order = a.windows.nextClick.Add(1)
		}
		if i.Kind == "close" {
			if closing.CompareAndSwap(false, true) {
				go a.finishWindow(s, "")
			}
			return true
		}
		// Never block AppKit. A dropped motion is recoverable, a dropped
		// up, text commit or release is not. Close instead of sticking.
		if len(queue) >= 64 && (i.Kind == "hover" || i.Kind == "drag") {
			return true
		}
		select {
		case <-s.done:
			return false
		case queue <- i:
			return true
		default:
			if closing.CompareAndSwap(false, true) {
				go a.finishWindow(s, "窗口连接过慢，控制已停止。")
			}
			return false
		}
	}
	s.view = a.native.Window.Show(h.Title, s.x, s.y, send)
	a.mu.Unlock()
	defer a.finishWindow(s, "")
	if s.view == nil {
		return
	}
	go func() {
		for {
			select {
			case <-s.done:
				return
			case in := <-queue:
				if in.Kind != "ack" && in.Kind != "release" && a.router.current() != "" {
					continue
				}
				c.SetWriteDeadline(time.Now().Add(1500 * time.Millisecond))
				if window.WriteInput(c, in) != nil {
					a.finishWindow(s, "")
					return
				}
			}
		}
	}()
	lastStatus := ""
	for {
		c.SetReadDeadline(time.Now().Add(5 * time.Second))
		f, err := window.ReadFrame(c)
		if err != nil {
			a.finishWindow(s, lastStatus)
			return
		}
		lastStatus = f.Status
		if len(f.Image) > 0 {
			s.frames.add(time.Now())
		}
		s.view.Present(f)
		if !send(window.Input{Kind: "ack"}) {
			return
		}
	}
}
