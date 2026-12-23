// Package desk coordinates devices. The input path must never wait for disk,
// WebKit, the pasteboard, file transfers, discovery or a socket write.
package desk

import (
	"slices"
	"sync"
	"time"

	"omnikvm/internal/layout"
	"omnikvm/internal/wire"
)

type Settings struct {
	Map   bool `json:"map"`
	Clip  bool `json:"clip"`
	Clamp bool `json:"clamp"`
}

type router struct {
	floating           windowGesture
	mu                 sync.Mutex
	hostID             string
	enabled            bool
	tiles              []layout.Tile
	settings           Settings
	active             string
	focusChanged       chan struct{}
	x, y               int
	homeX, homeY       int
	modifiers, buttons uint64
	blockUntil         time.Time
	send               func(string, wire.Message) bool
	remote             func(bool, int, int)
}

func (r *router) configure(tiles []layout.Tile, enabled bool, options Settings) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !enabled || !slices.Equal(tiles, r.tiles) || options.Map != r.settings.Map {
		r.floating.cancel()
		r.reclaim(false)
	}
	if !enabled || enabled != r.enabled {
		r.modifiers, r.buttons = 0, 0
	}
	r.enabled = enabled
	r.tiles = tiles
	r.settings = options
}
func (r *router) current() string { r.mu.Lock(); defer r.mu.Unlock(); return r.active }

// The panel and layout broadcaster can wait for the next handoff. They create
// the channel, so the input callback only has to wake existing waiters.
func (r *router) watchFocus(previous string) <-chan struct{} {
	r.mu.Lock()
	defer r.mu.Unlock()
	if previous != r.active {
		return nil
	}
	if r.focusChanged == nil {
		r.focusChanged = make(chan struct{})
	}
	return r.focusChanged
}

func (r *router) focus(id string) {
	r.floating.cancel()
	r.active = id
	if r.focusChanged != nil {
		close(r.focusChanged)
		r.focusChanged = nil
	}
}

func (r *router) reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reclaim(true)
	r.modifiers, r.buttons = 0, 0
}
func (r *router) emit(id string, e wire.Event) bool {
	e.Map = r.settings.Map
	return r.send(id, wire.Message{Type: "input", Event: e})
}
func (r *router) reclaim(emergency bool) {
	if r.active != "" {
		r.emit(r.active, wire.Event{Kind: "release"})
		r.focus("")
		r.remote(false, r.homeX, r.homeY)
	}
	if emergency {
		r.floating.cancel()
		r.blockUntil = time.Now().Add(450 * time.Millisecond)
	}
}

func remember(mask *uint64, code int, down bool) {
	if code < 0 || code >= 64 {
		return
	}
	bit := uint64(1) << code
	if down {
		*mask |= bit
	} else {
		*mask &^= bit
	}
}

func (r *router) capture(e wire.Event) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.enabled {
		return false
	}
	if e.Kind == "emergency" {
		wasRemote := r.active != ""
		r.reclaim(true)
		r.buttons, r.modifiers = 0, 0
		return wasRemote
	}
	if e.Kind == "button" {
		remember(&r.buttons, e.Code, e.Down)
	}
	if e.Kind == "key" && e.Code >= 54 && e.Code <= 63 && e.Code != 57 {
		remember(&r.modifiers, e.Code, e.Down)
	}
	if r.active == "" {
		if e.Kind != "move" {
			r.floating.cancel()
		}
		// Do not split a drag or shortcut started in a local app across computers.
		if e.Kind != "move" || r.buttons|r.modifiers != 0 || time.Now().Before(r.blockUntil) {
			return false
		}
		next, x, y, hit := layout.Enter(r.tiles, r.hostID, e, r.settings.Clamp)
		if !hit || next == r.hostID {
			return false
		}
		if !r.emit(next, wire.Event{Kind: "move", X: x, Y: y}) {
			return false
		}
		r.focus(next)
		r.x, r.y = x, y
		r.homeX, r.homeY = r.nearestLocal(e.X, e.Y)
		r.remote(true, e.X, e.Y)
		return true
	}

	if r.floating.peers[r.active] && r.windowGesture(e) {
		return true
	}
	if e.Kind == "move" {
		if e.DX == 0 && e.DY == 0 {
			return true
		}
		// Keep a drag or shortcut on its computer, not on a single monitor.
		step := layout.Step
		if r.buttons|r.modifiers != 0 {
			step = layout.StepWithin
		}
		next, x, y := step(r.tiles, r.active, r.x, r.y, e.DX, e.DY, r.settings.Clamp)
		switch next {
		case "":
			r.reclaim(true)
			return true
		case r.hostID:
			r.homeX, r.homeY = r.returnPoint(x, y, e.DX, e.DY)
			// A fast mouse can already be home by the time the Windows
			// move loop confirms the drop. Do not warp again or stall it.
			waiting := r.floating
			r.reclaim(false)
			if now := time.Now(); waiting.pending != 0 && now.Before(waiting.expires) {
				if deadline := now.Add(350 * time.Millisecond); deadline.Before(waiting.expires) {
					waiting.expires = deadline
				}
				r.floating = waiting
			}
			return true
		case r.active:
			if x == r.x && y == r.y {
				return true
			}
		default:
			r.emit(r.active, wire.Event{Kind: "release"})
			r.focus(next)
		}
		r.x, r.y = x, y
		e.DX, e.DY = 0, 0
	}
	e.X, e.Y = r.x, r.y
	if !r.emit(r.active, e) {
		r.reclaim(true)
		r.buttons, r.modifiers = 0, 0
	}
	return true
}

// A normal return lands just inside the receiving edge. Small reverse
// deltas during native cursor reassociation should not instantly send the
// pointer back. Do not impose a time-based cooldown on ordinary handoffs.
func (r *router) returnPoint(x, y, dx, dy int) (int, int) {
	for _, t := range r.tiles {
		s := t.Screen
		if t.Device != r.hostID || x < s.X || x >= s.X+s.W || y < s.Y || y >= s.Y+s.H {
			continue
		}
		inset := func(v, start, size, delta int) int {
			margin := min(3, (size-1)/2)
			if v == start && delta > 0 {
				return v + margin
			}
			if v == start+size-1 && delta < 0 {
				return v - margin
			}
			return v
		}
		return inset(x, s.X, s.W, dx), inset(y, s.Y, s.H, dy)
	}
	return x, y
}

// Guard native input APIs from malformed frames even after mutual approval.
func validInput(e wire.Event) bool {
	switch e.Kind {
	case "key":
		return e.Code >= 0 && e.Code <= 127
	case "release":
		return true
	case "wheel":
		return e.DX >= -32767 && e.DX <= 32767 && e.DY >= -32767 && e.DY <= 32767
	case "button":
		if e.Code < 0 || e.Code > 31 {
			return false
		}
	case "move":
	default:
		return false
	}
	return e.X >= -1<<22 && e.X <= 1<<22 && e.Y >= -1<<22 && e.Y <= 1<<22
}

// Quartz may report the first unclamped point beyond a desktop edge.
func (r *router) nearestLocal(x, y int) (int, int) {
	ax, ay, best := x, y, int64(1<<62)
	for _, t := range r.tiles {
		if t.Device != r.hostID {
			continue
		}
		s := t.Screen
		px := max(s.X, min(x, s.X+s.W-1))
		py := max(s.Y, min(y, s.Y+s.H-1))
		d := int64((px-x)*(px-x) + (py-y)*(py-y))
		if d < best {
			best, ax, ay = d, px, py
		}
	}
	return ax, ay
}

// Both platforms transmit physical key positions using the same code set.
// Windows injection already maps Command to Ctrl. On a Mac receiving from
// Windows, translate the inverse pair here, including the right-side keys.
func mapInput(e wire.Event, source, target string) wire.Event {
	if !e.Map || source == target {
		e.Map = false
		return e
	}
	if source == "windows" && target == "darwin" {
		e.Map = false
		if e.Kind == "key" {
			switch e.Code {
			case 59:
				e.Code = 55
			case 62:
				e.Code = 54
			case 55:
				e.Code = 59
			case 54:
				e.Code = 62
			}
		}
	}
	return e
}
