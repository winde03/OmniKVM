package desk

import (
	"encoding/hex"
	"encoding/json"
	"sort"

	"omnikvm/internal/wire"
)

// File-only recipients never participate in input routing or pairing.
// This roster is independent of the read-only screen layout.
type filePeer struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	OS   string `json:"os"`
	Via  string `json:"via,omitempty"`
}

func (a *App) isHost() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.running && a.prefs.Role == "host"
}
func (a *App) fileRoute(id string) (string, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.running || id == a.local.ID {
		return "", false
	}
	if _, ok := a.online[id]; ok {
		return id, true
	}
	if a.prefs.Role == "client" {
		p, ok := a.relayed[id]
		if _, live := a.online[p.Via]; ok && live {
			return p.Via, true
		}
	}
	return "", false
}
func (a *App) recipients() []filePeer {
	out := make([]filePeer, 0, len(a.online)+len(a.relayed))
	for _, p := range a.online {
		out = append(out, filePeer{ID: p.ID, Name: p.Name, OS: p.OS})
	}
	for _, p := range a.relayed {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Via != out[j].Via {
			return out[i].Via == ""
		}
		if out[i].Name == out[j].Name {
			return out[i].ID < out[j].ID
		}
		return out[i].Name < out[j].Name
	})
	return out
}
func (a *App) publishRoster() {
	if !a.running || a.prefs.Role != "host" {
		return
	}
	data, err := json.Marshal(a.recipients())
	if err != nil {
		return
	}
	m := wire.Message{Type: "roster", Text: string(data)}
	for id := range a.online {
		a.node.Send(id, m)
	}
}
func (a *App) acceptRoster(hostID, data string) {
	if a.prefs.Role != "client" || len(data) > 64<<10 {
		return
	}
	var list []filePeer
	if json.Unmarshal([]byte(data), &list) != nil || len(list) > 24 {
		return
	}
	next := make(map[string]filePeer)
	for _, p := range list {
		if p.ID == hostID || p.ID == a.local.ID {
			continue
		}
		if len(p.ID) != 64 || len(p.Name) > 256 || len(p.OS) > 32 {
			return
		}
		if _, err := hex.DecodeString(p.ID); err != nil {
			return
		}
		p.Via = hostID
		next[p.ID] = p
	}
	a.relayed = next
}
