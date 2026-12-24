package window

// Mode is scoped to the lifetime of a shared window. An empty mode keeps
// the negotiated legacy image format, including on 0.3.0 JPEG-only Macs.
type Mode string

const (
	Auto   Mode = "auto"
	Smooth Mode = "smooth"
	Sharp  Mode = "sharp"
)

func (m Mode) Valid() bool { return m == Auto || m == Smooth || m == Sharp }

// Profile controls only the transmitted bitmap. Pointer coordinates and
// focus revisions always refer to the original Windows client area.
type Profile struct {
	Game         Game   // valid only when both peers negotiated hardware streaming
	DisableVideo bool   // receiver could not decode this configuration
	Refresh      uint64 // increment to request a fresh IDR
	Mode         Mode
	LongEdge     int
	Quality      int
}
