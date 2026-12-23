// Package wire contains the shared, OS-independent protocol types.
package wire

// InputStatus describes this desktop to its own control panel. Peers
// receive only the ready bit, never another user's privacy settings.
type InputStatus string

const (
	InputReady         InputStatus = "ready"
	InputSession       InputStatus = "session"
	InputAccessibility InputStatus = "accessibility"
	InputCapture       InputStatus = "capture"
	InputUnavailable   InputStatus = "unavailable"
)

type Screen struct {
	ID       string `json:"id"` // stable within this computer
	Name     string `json:"name"`
	X        int    `json:"x"` // native virtual desktop coordinates
	Y        int    `json:"y"`
	W        int    `json:"w"`
	H        int    `json:"h"`
	Rotation int    `json:"rotation"` // actual rotation already reflected in w/h
}

// Event uses macOS physical keycodes, button 0=left, 1=right, 2=middle,
// wheel deltas in pixels (positive up/left). Mouse coordinates are absolute
// in the receiving machine's native virtual desktop.
type Event struct {
	Kind   string `json:"kind"` // move, button, key, wheel, release, emergency
	X      int    `json:"x,omitempty"`
	Y      int    `json:"y,omitempty"`
	DX     int    `json:"dx,omitempty"`
	DY     int    `json:"dy,omitempty"`
	Code   int    `json:"code,omitempty"`
	Down   bool   `json:"down,omitempty"`
	Repeat bool   `json:"repeat,omitempty"`
	Map    bool   `json:"map,omitempty"` // swap Cmd/Ctrl across macOS and Windows
}

type Device struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	OS      string   `json:"os"` // darwin or windows
	Screens []Screen `json:"screens"`
}

type Message struct {
	Type  string `json:"type"`
	Event Event  `json:"event,omitzero"`
	Text  string `json:"text,omitempty"`
	From  string `json:"from,omitempty"`
	To    string `json:"to,omitempty"`
	ID    string `json:"id,omitempty"`
	Name  string `json:"name,omitempty"`
	Size  int64  `json:"size,omitempty"`
}
