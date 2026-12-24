// Package window carries a single explicitly shared Windows client area.
// Only the Windows process owns the HWND. Neither side exposes a desktop
// capture, window enumeration, or an API for remotely choosing a handle.
package window

type Drag interface {
	// Drop is called before sending the matching button-up to Windows.
	// Only a genuine window move can become a source.
	Drop(x, y int) Source
}

type Source interface {
	Title() string
	Capture(lossless bool) (Frame, error)
	Apply(Input) error
	Close()
}

type View interface {
	Present(Frame)
	Close()
}

// Width and Height are the original Windows client area in pixels. Revision
// identifies an input target (geometry and focus), not an individual frame.
type Frame struct {
	StreamInfo
	Motion        bool   // local scheduling hint, never serialized
	Image         []byte // PNG, JPEG or an Annex B video access unit, bounded by MaxFrame
	Width, Height int
	Revision      uint64
	Status        string // a real pause; never accompanied by pixels
	Hint          string // an input warning on an otherwise live frame
}

// Office input sends committed text. Game input sends physical edges.
// Codes use the same physical key positions as
// the KVM router. Mods are Shift, Control and Alt in bits 0, 1, 2.
type Input struct {
	Kind     string `json:"kind"`
	Game     bool   `json:"game,omitempty"`  // bind game keys to this pointer down only
	Order    uint64 `json:"order,omitempty"` // multi-window click sequence, assigned before per-view queues
	X        int    `json:"x,omitempty"`
	Y        int    `json:"y,omitempty"`
	Code     int    `json:"code,omitempty"`
	DX       int    `json:"dx,omitempty"`
	DY       int    `json:"dy,omitempty"`
	Text     string `json:"text,omitempty"`
	Revision uint64 `json:"revision,omitempty"`
	Mods     int    `json:"mods,omitempty"`
}
