package desk

import (
	"encoding/hex"
	"encoding/json"
	"slices"

	"omnikvm/internal/layout"
	"omnikvm/internal/wire"
)

// A receiver gets a read-only drawing of the desk. These devices never go
// into the local router, connection list, pairing records or preferences.
type deskDevice struct {
	wire.Device
	Ready bool `json:"ready"`
}

type deskView struct {
	Devices []deskDevice  `json:"devices"` // host first
	Tiles   []layout.Tile `json:"tiles"`
	Clamp   bool          `json:"clamp"`
	Active  string        `json:"active"`
}

func (v *deskView) has(id string) bool {
	return slices.ContainsFunc(v.Devices, func(d deskDevice) bool { return d.ID == id })
}

// Only send display information. In particular, do not forward IP addresses,
// transfer state, settings for other features or placements of offline peers.
func (a *App) hostDevices() []deskDevice {
	devices := make([]deskDevice, 1, len(a.online)+1)
	devices[0] = deskDevice{a.local, a.ready()}
	for id, d := range a.online {
		devices = append(devices, deskDevice{d, a.flags[id]&readyFlag != 0})
	}
	slices.SortFunc(devices[1:], func(a, b deskDevice) int { return compareDevices(a.Device, b.Device) })
	return devices
}

func (a *App) publishDesk() {
	if !a.running || a.prefs.Role != "host" || len(a.online) == 0 {
		return
	}
	view := deskView{a.hostDevices(), a.tiles, a.prefs.Settings.Clamp, a.router.current()}
	data, err := json.Marshal(view)
	if err != nil {
		return
	}
	a.broadcastView(wire.Message{Type: "desk", Text: string(data)})
}

func (a *App) broadcastView(msg wire.Message) {
	for id := range a.online {
		a.node.Send(id, msg)
	}
}

// Focus notifications are snapshots, not input events. Coalesce rapid
// handoffs outside the hook and send only the active device ID.
func (a *App) shareFocus() {
	last := ""
	for {
		if change := a.router.watchFocus(last); change != nil {
			select {
			case <-a.quit:
				return
			case <-change:
			}
		}
		a.mu.Lock()
		last = a.router.current()
		if a.running && a.prefs.Role == "host" {
			a.broadcastView(wire.Message{Type: "focus", ID: last})
		}
		a.mu.Unlock()
	}
}

// Validate even an approved host's display data before the UI uses it for
// coordinates, labels or pairwise path calculations.
func (v *deskView) valid(host, local string) bool {
	if len(v.Devices) < 2 || len(v.Devices) > 25 || v.Devices[0].ID != host || !v.has(local) ||
		len(v.Tiles) > 32*len(v.Devices) || v.Active != "" && !v.has(v.Active) {
		return false
	}
	ids := make(map[string]bool, len(v.Devices))
	screens := make(map[string]wire.Screen, len(v.Tiles))
	for _, d := range v.Devices {
		if len(d.ID) != 64 || ids[d.ID] || len(d.Name) > 256 || len(d.OS) > 32 || len(d.Screens) > 32 {
			return false
		}
		if _, err := hex.DecodeString(d.ID); err != nil {
			return false
		}
		ids[d.ID] = true
		for _, s := range d.Screens {
			if s.ID == "" || len(s.ID) > 256 || len(s.Name) > 256 || s.W < 1 || s.H < 1 || s.W > 65536 || s.H > 65536 {
				return false
			}
			k := d.ID + "/" + s.ID
			if _, dup := screens[k]; dup {
				return false
			}
			screens[k] = s
		}
	}
	for _, t := range v.Tiles {
		k := t.Device + "/" + t.Screen.ID
		if s, ok := screens[k]; !ok || s != t.Screen || !ids[t.Device] || t.W < 1 || t.H < 1 || t.W > 262144 || t.H > 262144 ||
			t.X < -1<<30 || t.X > 1<<30 || t.Y < -1<<30 || t.Y > 1<<30 || t.Rotation < 0 || t.Rotation > 270 ||
			t.Rotation%90 != 0 || t.Scale < 25 || t.Scale > 400 {
			return false
		}
		delete(screens, k)
	}
	return len(screens) == 0
}

func (a *App) acceptView(host string, m wire.Message) {
	if a.prefs.Role != "client" {
		return
	}
	if m.Type == "focus" {
		if a.mirror == nil || m.ID != "" && !a.mirror.has(m.ID) {
			return
		}
		a.mirror.Active = m.ID
		a.wakePanel()
		return
	}
	var view deskView
	if json.Unmarshal([]byte(m.Text), &view) != nil || !view.valid(host, a.local.ID) {
		return
	}
	a.mirror = &view
	a.wakePanel()
}

// Caller holds a.mu. A mirrored focus must never set router.active because
// doing so would cause the receiver to take control of local input.
func (a *App) wakePanel() {
	if a.viewChanged != nil {
		close(a.viewChanged)
		a.viewChanged = nil
	}
}
func (a *App) watchPanel(previous string) <-chan struct{} {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.prefs.Role != "client" {
		return a.router.watchFocus(previous)
	}
	if a.mirror == nil && previous != "" || a.mirror != nil && previous != a.mirror.Active {
		return nil
	}
	if a.viewChanged == nil {
		a.viewChanged = make(chan struct{})
	}
	return a.viewChanged
}
