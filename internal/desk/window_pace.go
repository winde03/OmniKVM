package desk

import (
	"errors"
	"net"
	"sync"
	"time"

	"omnikvm/internal/window"
	"omnikvm/internal/wire"
)

// Count actual image deliveries over the last second on the viewing Mac.
// A static window may receive just one keepalive. This is not a game FPS counter.
type receivedFrames struct {
	mu    sync.Mutex
	next  int
	times [160]time.Time
}

func (f *receivedFrames) add(now time.Time) {
	f.mu.Lock()
	f.times[f.next] = now
	f.next = (f.next + 1) % len(f.times)
	f.mu.Unlock()
}
func (f *receivedFrames) count(now time.Time) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, t := range f.times {
		if !t.IsZero() && now.Sub(t) < time.Second {
			n++
		}
	}
	return n
}

func (a *App) setWindowMode(id, name string) error {
	mode := window.Mode(name)
	if !mode.Valid() {
		return errors.New("未知的窗口画质选项")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, s := range a.windows.sessions {
		if id == "" || id != s.panelID || s.view == nil || !s.mode.Valid() {
			continue
		}
		if !a.ready() || a.prefs.Role != "host" || a.flags[s.peer]&(allowWindowFlag|motionWindowFlag) != allowWindowFlag|motionWindowFlag ||
			!a.node.Send(s.peer, wire.Message{Type: "window-mode", Size: s.serial, Text: name}) {
			return errors.New("窗口连接已断开")
		}
		s.changeMode(mode)
		return nil
	}
	return errors.New("请检查浮窗是否已关闭，或更新两端到 0.3.3")
}

func capturePeriod(mode window.Mode, motion, foreground bool) time.Duration {
	if !foreground && mode != window.Smooth {
		return time.Second / 6
	}
	if foreground && (mode == window.Smooth || mode == window.Auto && motion) {
		return time.Second / 60
	}
	return time.Second / 30
}

// The two expensive stages overlap: measure the slower one, not their sum.
// Step down promptly on congestion, but require sustained spare capacity to
// raise the resolution. A still PNG never influences the motion rate.
type motionBudget struct {
	mode             window.Mode
	tier, slow, fast int
}

var motionTiers = [...]struct{ edge, quality int }{
	{1920, 85}, {1600, 83}, {1280, 80}, {1024, 76}, {864, 71}, {720, 66}, {640, 60},
}

func (b *motionBudget) profile(mode window.Mode) window.Profile {
	if mode != b.mode {
		*b = motionBudget{mode: mode, tier: 1}
		if mode == window.Smooth {
			b.tier = 2
		}
	}
	v := motionTiers[b.tier]
	return window.Profile{Mode: mode, LongEdge: v.edge, Quality: v.quality}
}
func (b *motionBudget) observe(cost, period time.Duration) {
	if b.mode != window.Auto && b.mode != window.Smooth {
		return
	}
	switch {
	case cost > period+period/8:
		b.slow++
		b.fast = 0
		if b.slow >= 3 || cost > period*2 {
			b.tier = min(b.tier+1, len(motionTiers)-1)
			b.slow = 0
		}
	case cost < period*3/5:
		b.fast++
		b.slow = 0
		if b.fast >= 60 {
			b.tier = max(0, b.tier-1)
			b.fast = 0
		}
	default:
		b.fast = 0
		b.slow = 0
	}
}

type flight struct {
	duration time.Duration
	err      error
}

var errFrameAck = errors.New("Mac 接收画面超时，浮窗已关闭。")

// A single in-flight picture bounds buffering on the LAN, even on slow Wi-Fi.
// Its sender can run concurrently with the next capture, never another write.
func deliverFrame(c net.Conn, frame window.Frame, ack, done <-chan struct{}, finished chan<- flight) {
	start := time.Now()
	c.SetWriteDeadline(start.Add(3 * time.Second))
	err := window.WriteFrame(c, frame)
	if err == nil {
		select {
		case <-ack:
		case <-done:
			err = net.ErrClosed
		case <-time.After(3 * time.Second):
			err = errFrameAck
		}
	}
	finished <- flight{duration: time.Since(start), err: err}
}
