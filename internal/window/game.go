package window

import (
	"slices"
	"strings"
)

// Game selects the ceilings of a single game stream. The Windows window is
// never resized. The source dimensions always remain the target for input.
type Game struct {
	Codec string `json:"codec"`
	Edge  int    `json:"edge"`
	FPS   int    `json:"fps"`
	Mbps  int    `json:"mbps"`
}

func DefaultGame() Game { return Game{"auto", 1920, 60, 35} }
func (g Game) Valid() bool {
	return (g.Codec == "auto" || g.Codec == "h264" || g.Codec == "hevc") &&
		slices.Contains([]int{0, 1280, 1920, 2560, 3840}, g.Edge) &&
		slices.Contains([]int{30, 60, 90, 120}, g.FPS) && g.Mbps >= 10 && g.Mbps <= 150
}
func (g Game) Dimensions(w, h int) (int, int) {
	// Never upscale the client, including ultrawide and portrait windows.
	cap := g.Edge
	if cap == 0 {
		cap = 4096
	}
	if m := max(w, h); m > cap {
		w, h = w*cap/m, h*cap/m
	}
	if m := min(w, h); m > 2160 {
		w, h = w*2160/m, h*2160/m
	}
	return w &^ 1, h &^ 1
}

// StreamInfo is telemetry, not an input coordinate system.
type StreamInfo struct {
	Codec     string `json:"codec,omitempty"`
	Keyframe  bool   `json:"key,omitempty"`
	EncWidth  int    `json:"encWidth,omitempty"`
	EncHeight int    `json:"encHeight,omitempty"`
	Capture   string `json:"capture,omitempty"`
	EncodeUS  int    `json:"encodeUs,omitempty"`
	Fallback  string `json:"fallback,omitempty"`
	// When nonzero the payload is in the authenticated media channel, with
	// one timestamp per access unit. Keyframes always travel over TLS.
	Stamp uint32 `json:"stamp,omitempty"`
}

func (v StreamInfo) valid(w, h int) bool {
	if len(v.Fallback) > 192 || strings.ContainsAny(v.Fallback, "\x00\r\n") || v.EncodeUS < 0 || v.EncodeUS > 10_000_000 || (v.Capture != "" && v.Capture != "WGC" && v.Capture != "PrintWindow") {
		return false
	}
	if v.Codec == "" {
		return !v.Keyframe && v.Stamp == 0 && v.EncWidth == 0 && v.EncHeight == 0
	}
	return (v.Codec == "h264" || v.Codec == "hevc") && (!v.Keyframe || v.Stamp == 0) &&
		v.EncWidth >= 2 && v.EncWidth <= min(w, 4096) && v.EncHeight >= 2 && v.EncHeight <= min(h, 4096) &&
		v.EncWidth%2 == 0 && v.EncHeight%2 == 0 && v.EncWidth*v.EncHeight <= 4096*2160
}
