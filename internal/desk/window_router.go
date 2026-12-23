package desk

import (
	"time"

	"omnikvm/internal/layout"
	"omnikvm/internal/wire"
)

// This state belongs to the router, not the viewer. A new session needs a
// fresh gesture even if the Windows source was already allowed to share.
type windowGesture struct {
	peers        map[string]bool
	dragged      bool
	waitingFor   string
	x, y         int
	seq, pending int64
	expires      time.Time
	hotkey       bool
}

func (r *router) allowWindow(id string, allowed bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if allowed {
		if r.floating.peers == nil {
			r.floating.peers = make(map[string]bool)
		}
		r.floating.peers[id] = true
	} else {
		delete(r.floating.peers, id)
		if id == r.active || id == r.floating.waitingFor {
			r.floating.cancel()
		}
	}
}
func (g *windowGesture) cancel() {
	g.dragged = false
	g.pending = 0
	g.waitingFor = ""
	g.hotkey = false
}

// Called with r.mu held. No round trip, native window query or encoding
// runs in the input tap. The regular button-up is still delivered in order.
func (r *router) requestWindow(kind string) {
	g := &r.floating
	g.seq++
	g.pending = g.seq
	g.waitingFor = r.active
	g.expires = time.Now().Add(2 * time.Second)
	if !r.send(r.active, wire.Message{Type: kind, Size: g.seq, Event: wire.Event{X: r.x, Y: r.y}}) {
		g.pending = 0
	}
}
func (r *router) windowGesture(e wire.Event) bool {
	g := &r.floating
	if e.Kind == "key" && e.Code == 13 && g.hotkey {
		g.hotkey = e.Down
		return true
	}
	if e.Kind == "key" && e.Code == 13 && e.Down && !e.Repeat && r.buttons == 0 &&
		r.modifiers&(1<<59|1<<62) != 0 && r.modifiers&(1<<58|1<<61) != 0 &&
		r.modifiers&^(1<<59|1<<62|1<<58|1<<61) == 0 {
		g.hotkey = true
		g.x, g.y = r.homeX, r.homeY
		r.requestWindow("window-pick")
		return true
	}
	if e.Kind == "move" && (e.DX != 0 || e.DY != 0) {
		g.dragged = r.buttons == 1 && r.modifiers == 0
	}
	if e.Kind == "button" || e.Kind == "key" && e.Down {
		g.pending = 0
		if e.Kind == "button" && e.Code == 0 && !e.Down && g.dragged && r.buttons|r.modifiers == 0 {
			if landing, ok := layout.DropTo(r.tiles, r.active, r.hostID, r.x, r.y, r.settings.Clamp); ok {
				g.x, g.y = r.returnPoint(landing.X, landing.Y, landing.DX, landing.DY)
				r.requestWindow("window-drop")
			}
		}
		g.dragged = false
	}
	return false
}

func (r *router) takeWindow(id string, seq int64) (x, y int, ok bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	g := &r.floating
	if !r.enabled || g.waitingFor != id || (r.active != "" && r.active != id) || !g.peers[id] || seq <= 0 || seq != g.pending ||
		time.Now().After(g.expires) || r.buttons != 0 {
		return 0, 0, false
	}
	x, y = g.x, g.y
	g.cancel()
	if r.active == "" {
		return x, y, true
	}
	r.homeX, r.homeY = x, y
	// Windows receives a release. Wait for the physical modifier
	// key-ups on Mac before accepting a new device handoff.
	r.reclaim(false)
	return x, y, true
}
