package platform

/*
#cgo LDFLAGS: -framework AppKit -framework Carbon -framework WebKit -framework ApplicationServices -framework CoreGraphics -framework Foundation
#include "native_darwin.h"
*/
import "C"

import (
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"unsafe"

	"omnikvm/internal/wire"
)

type callbacks struct {
	capture Capture
	started func()
	quit    func()
	once    sync.Once
}

var macCallbacks atomic.Pointer[callbacks]

func SecondInstance() bool { return bool(C.omniSecondInstance()) }

func QuitForUpdate() { C.omniQuitForUpdate() }

func ShowError(message string) {
	s := C.CString(message)
	defer C.free(unsafe.Pointer(s))
	C.omniShowError(s)
}

func Run(url string, capture Capture, started, quit func()) {
	cb := &callbacks{capture: capture, started: started, quit: quit}
	macCallbacks.Store(cb)
	defer macCallbacks.Store(nil)
	s := C.CString(url)
	defer C.free(unsafe.Pointer(s))
	C.omniRun(s)
	omniQuit()
}

//export omniStarted
func omniStarted() {
	if cb := macCallbacks.Load(); cb != nil && cb.started != nil {
		cb.started()
	}
}

//export omniQuit
func omniQuit() {
	if cb := macCallbacks.Load(); cb != nil && cb.quit != nil {
		cb.once.Do(cb.quit)
	}
}

//export omniCaptured
func omniCaptured(kind, x, y, dx, dy, code, down, repeat C.int) C.int {
	cb := macCallbacks.Load()
	if cb == nil || cb.capture == nil {
		return 0
	}
	var e wire.Event
	switch kind {
	case C.OmniMove:
		e.Kind = "move"
	case C.OmniButton:
		e.Kind = "button"
	case C.OmniKey:
		e.Kind = "key"
	case C.OmniWheel:
		e.Kind = "wheel"
	case C.OmniEmergency:
		e.Kind = "emergency"
	default:
		return 0
	}
	e.X, e.Y, e.DX, e.DY = int(x), int(y), int(dx), int(dy)
	e.Code, e.Down, e.Repeat = int(code), down != 0, repeat != 0
	if cb.capture(e) {
		return 1
	}
	return 0
}

// Keep session state, system authorization and the actual tap separate.
// In particular, a locked desktop is never evidence of missing permission.
func InputStatus(host bool) wire.InputStatus {
	if !bool(C.omniUnlocked()) {
		return wire.InputSession
	}
	if !bool(C.omniControlAllowed()) {
		return wire.InputAccessibility
	}
	if host && bool(C.omniCaptureFailed()) {
		return wire.InputCapture
	}
	return wire.InputReady
}

func RequestAccess(reveal bool) { C.omniRequestAccess(C.bool(reveal)) }
func Enable(on bool)            { C.omniEnable(C.bool(on)) }
func Remote(on bool, x, y int)  { C.omniRemote(C.bool(on), C.int(x), C.int(y)) }
func IdleCursor(idle bool)      { C.omniIdleCursor(C.bool(idle)) }

func Inject(e wire.Event) {
	var k C.int
	switch e.Kind {
	case "move":
		k = C.OmniMove
	case "wheel":
		k = C.OmniWheel
	case "button":
		k = C.OmniButton
	case "key":
		k = C.OmniKey
	case "release":
		k = C.OmniRelease
	default:
		return
	}
	C.omniInject(k, C.int(e.X), C.int(e.Y), C.int(e.DX), C.int(e.DY), C.int(e.Code), C.bool(e.Down), C.bool(e.Repeat))
}

func Screens() []wire.Screen {
	var raw [32]C.OmniDisplay
	n := int(C.omniDisplays(&raw[0], C.int(len(raw))))
	screens := make([]wire.Screen, 0, n)
	for i := range raw[:n] {
		v := &raw[i]
		name := fmt.Sprintf("Mac Display %d", i+1)
		if v.builtIn != 0 {
			name = "Built-in Display"
		}
		screens = append(screens, wire.Screen{ID: C.GoString(&v.id[0]), Name: name, X: int(v.x), Y: int(v.y), W: int(v.w), H: int(v.h), Rotation: int(v.rotation)})
	}
	return screens
}

func ClipboardVersion() uint64 { return uint64(C.omniClipboardVersion()) }

func ReadText() (string, bool) {
	s := C.omniReadText()
	if s == nil {
		return "", false
	}
	defer C.free(unsafe.Pointer(s))
	t := C.GoString(s)
	return t, t != ""
}

func WriteText(text string) bool {
	if text == "" || len(text) > 1<<20 || strings.ContainsRune(text, 0) {
		return false
	}
	s := C.CString(text)
	defer C.free(unsafe.Pointer(s))
	return bool(C.omniWriteText(s))
}

func OpenDir(path string) error {
	s := C.CString(path)
	defer C.free(unsafe.Pointer(s))
	if !bool(C.omniOpenDir(s)) {
		return fmt.Errorf("访达未能打开文件夹")
	}
	return nil
}
