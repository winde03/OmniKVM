package platform

/*
#cgo LDFLAGS: -framework ImageIO -framework AVFoundation -framework VideoToolbox -framework CoreMedia -framework CoreVideo -framework QuartzCore
#include "video_darwin.h"
#include "window_darwin.h"
*/
import "C"

import (
	"sync"
	"sync/atomic"
	"unsafe"

	"omnikvm/internal/window"
)

// The native view only knows a monotonically increasing token. Keyboard
// events or closing notifications from a replaced view cannot reach its
// successor, even when both views refer to the same Windows application.
var floatSerial atomic.Uint64
var floatViews sync.Map // uint64 -> *floatingView, one independent queue per token
var keyFloat atomic.Uint64

func floatForToken(id uint64) *floatingView {
	value, _ := floatViews.Load(id)
	v, _ := value.(*floatingView)
	return v
}

// Key-window changes arrive on AppKit's main thread. A delayed resignation
// for one window must not disarm another, even at the same frame revision.
//
//export omniFloatKey
func omniFloatKey(token C.ulonglong, active C.int) {
	id := uint64(token)
	if active == 0 {
		keyFloat.CompareAndSwap(id, 0)
	} else if floatForToken(id) != nil {
		keyFloat.Store(id)
	}
}

type floatingView struct {
	id       uint64
	send     func(window.Input) bool
	revision atomic.Uint64
	mu       sync.Mutex
	busy     bool
	pending  *displayFrame
	decode   sync.Mutex
	decoder  *C.OmniDecoder
}

func ShowWindow(title string, x, y int, send func(window.Input) bool) window.View {
	v := &floatingView{id: floatSerial.Add(1), send: send}
	floatViews.Store(v.id, v)
	s := C.CString(window.Caption(title))
	defer C.free(unsafe.Pointer(s))
	C.omniFloatOpen(C.ulonglong(v.id), s, C.int(x), C.int(y))
	return v
}

type displayFrame struct {
	window.Frame
	sample unsafe.Pointer // retained native image buffer, consumed by draw
}

func (f *displayFrame) release() {
	if f != nil && f.sample != nil {
		C.omniReleaseSample(f.sample)
		f.sample = nil
	}
}

func (v *floatingView) resetDecoder() {
	if v.decoder != nil {
		C.omniDecoderDestroy(v.decoder)
		v.decoder = nil
	}
}

// H.264/HEVC pictures can reference previous pictures. Decode every received
// access unit in order on the stream worker. Only decoded images can be
// superseded by a newer one while waiting on the main thread.
func (v *floatingView) PresentVideo(f window.Frame) bool {
	v.decode.Lock()
	defer v.decode.Unlock()
	if floatForToken(v.id) != v {
		return false
	}
	if f.Status != "" || f.Revision == 0 || f.Width < 1 || f.Width > 16384 || f.Height < 1 || f.Height > 16384 ||
		f.EncWidth < 2 || f.EncWidth > min(f.Width, 4096) || f.EncHeight < 2 || f.EncHeight > min(f.Height, 4096) ||
		len(f.Image) == 0 || len(f.Image) > window.MaxFrame || (f.Codec != "h264" && f.Codec != "hevc") {
		v.failVideo()
		return false
	}
	if v.decoder == nil {
		v.decoder = C.omniDecoderCreate()
	}
	sample := C.omniDecodeFrame(v.decoder, C.bool(f.Codec == "hevc"), C.bool(f.Keyframe), C.int(f.EncWidth), C.int(f.EncHeight),
		unsafe.Pointer(unsafe.SliceData(f.Image)), C.size_t(len(f.Image)))
	if sample == nil {
		v.failVideo()
		return false
	}
	f.Image = nil
	v.enqueue(displayFrame{Frame: f, sample: sample})
	return true
}

func (v *floatingView) failVideo() {
	v.resetDecoder()
	// The desk sends the pause message and requests a fallback. Invalidate
	// the old click target before returning, even if that message is delayed.
	v.revision.Store(0)
}

// A pause or a return to independent JPEG/PNG pictures ends the prediction
// chain. A later video session has to start with a complete keyframe.
func (v *floatingView) Present(f window.Frame) {
	v.decode.Lock()
	defer v.decode.Unlock()
	v.resetDecoder()
	if floatForToken(v.id) != v {
		return
	}
	// A true pause always drops the picture and rejects old input. A hint
	// belongs to a live picture and does not change its clickability.
	if f.Status != "" || len(f.Image) == 0 || f.Revision == 0 {
		f.Image, f.Revision = nil, 0
	}
	v.enqueue(displayFrame{Frame: f})
}

func (v *floatingView) enqueue(f displayFrame) {
	v.mu.Lock()
	if floatForToken(v.id) != v {
		v.mu.Unlock()
		f.release()
		return
	}
	v.revision.Store(f.Revision)
	if v.busy {
		v.pending.release()
		v.pending = &f
	} else {
		v.busy = true
		go v.draw(f)
	}
	v.mu.Unlock()
}

func (v *floatingView) draw(f displayFrame) {
	if floatForToken(v.id) != v {
		f.release()
		return
	}
	message := f.Status
	if len(f.Image) != 0 || f.sample != nil {
		message = f.Hint
	}
	s := C.CString(message)
	defer C.free(unsafe.Pointer(s))
	if f.sample != nil {
		C.omniPresentSample(C.ulonglong(v.id), C.ulonglong(f.Revision), C.int(f.Width), C.int(f.Height), f.sample, s)
		return
	}
	C.omniFloatPresent(C.ulonglong(v.id), C.ulonglong(f.Revision), C.int(f.Width), C.int(f.Height),
		unsafe.Pointer(unsafe.SliceData(f.Image)), C.size_t(len(f.Image)), s)
}

//export omniFloatDrawn
func omniFloatDrawn(token C.ulonglong) {
	v := floatForToken(uint64(token))
	if v == nil {
		return
	}
	v.mu.Lock()
	if f := v.pending; f != nil {
		v.pending = nil
		go v.draw(*f)
	} else {
		v.busy = false
	}
	v.mu.Unlock()
}

func (v *floatingView) SetGameKeys(on bool) {
	if floatForToken(v.id) == v {
		C.omniFloatGameKeys(C.ulonglong(v.id), C.bool(on))
	}
}

func (v *floatingView) Raise() {
	if floatForToken(v.id) == v {
		C.omniFloatRaise(C.ulonglong(v.id))
	}
}

func (v *floatingView) Close() {
	if floatViews.CompareAndDelete(v.id, v) {
		keyFloat.CompareAndSwap(v.id, 0)
		v.mu.Lock()
		v.pending.release()
		v.pending = nil
		v.mu.Unlock()
		// Close can be called under the desk lock. Never wait for VideoToolbox
		// to finish an outstanding picture on that thread.
		go func() {
			v.decode.Lock()
			v.resetDecoder()
			v.decode.Unlock()
		}()
		C.omniFloatClose(C.ulonglong(v.id))
	}
}

var floatKinds = [...]string{
	C.FloatDown: "down", C.FloatDrag: "drag", C.FloatUp: "up", C.FloatHover: "hover", C.FloatWheel: "wheel",
	C.FloatText: "text", C.FloatKey: "key", C.FloatRelease: "release", C.FloatClose: "close",
	C.FloatGameMouseDown: "down", C.FloatGameKeyDown: "game-key-down", C.FloatGameKeyUp: "game-key-up",
}

//export omniFloatInput
func omniFloatInput(token, rev C.ulonglong, kind, x, y, code, mods, dx, dy C.int, text *C.char) C.int {
	v := floatForToken(uint64(token))
	if v == nil || kind < 0 || int(kind) >= len(floatKinds) {
		return 0
	}
	if kind != C.FloatClose && kind != C.FloatRelease && (keyFloat.Load() != v.id || rev == 0 || uint64(rev) != v.revision.Load()) {
		return 0
	}
	e := window.Input{Kind: floatKinds[kind], X: int(x), Y: int(y), DX: int(dx), DY: int(dy), Code: int(code), Mods: int(mods), Revision: uint64(rev)}
	e.Game = kind == C.FloatGameMouseDown
	if e.IsGameKey() && !window.GameKey(e.Code) {
		// Unsupported media, Fn and OS keys must not drop other held keys.
		return 1
	}
	if kind == C.FloatText {
		e.Text = C.GoString(text)
	}
	if e.Valid() && v.send != nil && v.send(e) {
		return 1
	}
	return 0
}
