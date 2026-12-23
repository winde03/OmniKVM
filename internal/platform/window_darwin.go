package platform

/*
#cgo LDFLAGS: -framework ImageIO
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
	pending  *window.Frame
}

func ShowWindow(title string, x, y int, send func(window.Input) bool) window.View {
	v := &floatingView{id: floatSerial.Add(1), send: send}
	floatViews.Store(v.id, v)
	s := C.CString(window.Caption(title))
	defer C.free(unsafe.Pointer(s))
	C.omniFloatOpen(C.ulonglong(v.id), s, C.int(x), C.int(y))
	return v
}

// One frame can be decoding or waiting on AppKit. While the main thread
// resizes the window, replace the pending frame instead of queuing UI work.
func (v *floatingView) Present(f window.Frame) {
	if floatForToken(v.id) != v {
		return
	}
	// A true pause always drops the picture and rejects old input. A hint
	// belongs to a live picture and does not change its clickability.
	if f.Status != "" || len(f.Image) == 0 || f.Revision == 0 {
		f.Image, f.Revision = nil, 0
	}
	v.revision.Store(f.Revision)
	// ReadFrame owns a fresh immutable slice. ImageIO takes its own copy
	// when the worker consumes the frame. Dropped frames need no extra copy.
	v.mu.Lock()
	if v.busy {
		v.pending = &f
	} else {
		v.busy = true
		go v.draw(f)
	}
	v.mu.Unlock()
}

func (v *floatingView) draw(f window.Frame) {
	if floatForToken(v.id) != v {
		return
	}
	message := f.Status
	if len(f.Image) != 0 {
		message = f.Hint
	}
	s := C.CString(message)
	defer C.free(unsafe.Pointer(s))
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

func (v *floatingView) Raise() {
	if floatForToken(v.id) == v {
		C.omniFloatRaise(C.ulonglong(v.id))
	}
}

func (v *floatingView) Close() {
	if floatViews.CompareAndDelete(v.id, v) {
		keyFloat.CompareAndSwap(v.id, 0)
		C.omniFloatClose(C.ulonglong(v.id))
	}
}

var floatKinds = [...]string{
	C.FloatDown: "down", C.FloatDrag: "drag", C.FloatUp: "up", C.FloatHover: "hover", C.FloatWheel: "wheel",
	C.FloatText: "text", C.FloatKey: "key", C.FloatRelease: "release", C.FloatClose: "close",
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
	if kind == C.FloatText {
		e.Text = C.GoString(text)
	}
	if e.Valid() && v.send != nil && v.send(e) {
		return 1
	}
	return 0
}
