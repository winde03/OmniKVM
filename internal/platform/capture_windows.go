// Windows host. Only an explicitly enabled host with an approved, ready peer
// needs the mouse hook. The keyboard hook exists only during a remote handoff.
// Nothing here stores text or watches ordinary typing on the local desktop.
package platform

import (
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"omnikvm/internal/window"
	"omnikvm/internal/wire"
)

const (
	syncHost     = reopenEvent + 1
	returnHotKey = 4910
	guardTimer   = 4911
)

type cursorRequest struct {
	remote bool
	x, y   int
}

var (
	wantHost         atomic.Bool
	requested        atomic.Pointer[cursorRequest]
	idlePoint        atomic.Pointer[point]
	retryAt          atomic.Int64
	setHook          = user32.NewProc("SetWindowsHookExW")
	unhook           = user32.NewProc("UnhookWindowsHookEx")
	nextHook         = user32.NewProc("CallNextHookEx")
	keyState         = user32.NewProc("GetAsyncKeyState")
	getPointer       = user32.NewProc("GetCursorPos")
	setPointer       = user32.NewProc("SetCursorPos")
	setCursor        = user32.NewProc("SetCursor")
	setWindowPos     = user32.NewProc("SetWindowPos")
	showWindow       = user32.NewProc("ShowWindow")
	registerRawInput = user32.NewProc("RegisterRawInputDevices")
)

func CaptureReady() bool {
	return Ready() && (retryAt.Load() == 0 || time.Now().UnixMilli() >= retryAt.Load())
}

// Only post work to the UI thread. Both functions can be called under the
// router lock by a network goroutine, or reentrantly from a hook callback.
func wakeHost() {
	if h := owner.Load(); h != 0 {
		postMessage.Call(h, syncHost, 0, 0)
	}
}
func Enable(on bool) {
	wantHost.Store(on)
	wakeHost()
}
func Remote(on bool, x, y int) {
	requested.Store(&cursorRequest{on, x, y})
	wakeHost()
}

// IdleCursor never waits for the window thread. One request per idle period
// lets a physical mouse take over until the next handoff, even after a refresh.
func IdleCursor(idle bool) {
	if !idle {
		if idlePoint.Swap(nil) != nil {
			wakeHost()
		}
		return
	}
	if idlePoint.Load() == nil && Ready() && !wantHost.Load() {
		if p, ok := pointerPosition(); ok && idlePoint.CompareAndSwap(nil, &p) {
			wakeHost()
		}
	}
}

type mouseRecord struct {
	pt                point
	data, flags, time uint32
	extra             uintptr
}
type keyRecord struct {
	vk, scan, flags, time uint32
	extra                 uintptr
}

// All fields are owned by the message pump's OS thread. A permanently
// allocated callback trampoline does not imply an installed hook.
type hostInput struct {
	capture                 Capture
	setPosition             func(point) bool
	hwnd, instance          uintptr
	mouse, key              uintptr
	mouseProc, keyProc      uintptr
	previous, anchor, home  point
	monitors                []wire.Screen
	pressed                 [128]bool // remote repeat/shortcut state only, cleared on return
	suspended, away, hotkey bool
	restored, parked        bool
	idleSeen                *point
}

func (h *hostInput) init(hwnd, instance uintptr, c Capture) {
	h.hwnd, h.instance, h.capture = hwnd, instance, c
	h.setPosition = func(p point) bool {
		ok, _, _ := setPointer.Call(uintptr(p.x), uintptr(p.y))
		return ok != 0
	}
	h.mouseProc = syscall.NewCallback(h.onMouse)
	h.keyProc = syscall.NewCallback(h.onKey)
	user32.NewProc("SetLayeredWindowAttributes").Call(h.hwnd, 0, 1, 2)
}

func (h *hostInput) enabled() bool {
	return h.capture != nil && wantHost.Load() && !h.suspended && CaptureReady()
}

func (h *hostInput) isRemote() bool {
	req := requested.Load()
	return req != nil && req.remote
}

func pointerPosition() (point, bool) {
	var p point
	ok, _, _ := getPointer.Call(uintptr(unsafe.Pointer(&p)))
	return p, ok != 0
}

// A receiving PC never hooks the local mouse. Subscribe just while idle to
// the first hardware mouse notification, without reading any input data,
// suppressing legacy input, or registering for keyboard notifications.
func watchIdleMouse(hwnd uintptr) bool {
	type device struct {
		page, usage uint16
		flags       uint32
		target      uintptr
	}
	d := device{1, 2, 0x100, hwnd} // generic desktop mouse, RIDEV_INPUTSINK
	if hwnd == 0 {
		d.flags = 1 // RIDEV_REMOVE
	}
	ok, _, _ := registerRawInput.Call(uintptr(unsafe.Pointer(&d)), 1, unsafe.Sizeof(d))
	return ok != 0
}

func (h *hostInput) unpark() {
	if h.parked {
		h.parked = false
		showWindow.Call(h.hwnd, 0)
		watchIdleMouse(0)
	}
}

// Only the single pixel under the inactive receiver's cursor belongs to
// OmniKVM. Moving one pixel already gives the cursor to the underlying app.
// Do not hide again if the pointer moved while our notification was queued.
func (h *hostInput) syncIdle() {
	req := idlePoint.Load()
	if req == h.idleSeen {
		return
	}
	h.unpark()
	h.idleSeen = req
	if req == nil || h.suspended || !Ready() || wantHost.Load() {
		return
	}
	p, ok := pointerPosition()
	if !ok || p != *req || mouseButtonDown() || !watchIdleMouse(h.hwnd) {
		return
	}
	h.parked = true
	shown, _, _ := setWindowPos.Call(h.hwnd, ^uintptr(0), uintptr(p.x), uintptr(p.y), 1, 1, 0x50)
	if shown == 0 || idlePoint.Load() != req || !h.parked {
		h.unpark()
		return
	}
	setCursor.Call(0)
}

// Use only our own tiny non-activating window for a hidden local pointer.
// Never replace the system cursor, confine it globally or steal keyboard focus.
func (h *hostInput) arrive(req *cursorRequest) bool {
	h.home = point{int32(req.x), int32(req.y)}
	h.anchor = point{int32(h.monitors[0].X + h.monitors[0].W/2), int32(h.monitors[0].Y + h.monitors[0].H/2)}
	for _, s := range h.monitors {
		if req.x >= s.X && req.x < s.X+s.W && req.y >= s.Y && req.y < s.Y+s.H {
			h.anchor = point{int32(s.X + s.W/2), int32(s.Y + s.H/2)}
			break
		}
	}
	h.key, _, _ = setHook.Call(13, h.keyProc, h.instance, 0) // WH_KEYBOARD_LL
	if h.key == 0 {
		return false
	}
	h.away = true
	// This fallback remains available if Windows times out a hook.
	ok, _, _ := user32.NewProc("RegisterHotKey").Call(h.hwnd, returnHotKey, 3, 0x1b)
	h.hotkey = ok != 0
	setWindowPos.Call(h.hwnd, ^uintptr(0), uintptr(h.anchor.x-4), uintptr(h.anchor.y-4), 9, 9, 0x50)
	if !h.setPosition(h.anchor) {
		return false
	}
	setCursor.Call(0)
	user32.NewProc("SetTimer").Call(h.hwnd, guardTimer, 250, 0)
	return true
}

func (h *hostInput) restorePointer() {
	if h.restored {
		return
	}
	h.restored = true
	if req := requested.Load(); req != nil && !req.remote {
		h.home = point{int32(req.x), int32(req.y)}
	}
	// Seed the delta origin before the return so a same-position callback
	// cannot trigger another handoff. Local motion never repositions the cursor.
	h.previous = h.home
	if !h.setPosition(h.home) {
		if actual, valid := pointerPosition(); valid {
			h.previous = actual
		}
	}
}

func (h *hostInput) leave() {
	if !h.away {
		return
	}
	h.restorePointer()
	h.away, h.restored = false, false
	showWindow.Call(h.hwnd, 0)
	unhook.Call(h.key)
	h.key = 0
	clear(h.pressed[:])
	if h.hotkey {
		user32.NewProc("UnregisterHotKey").Call(h.hwnd, returnHotKey)
		h.hotkey = false
	}
	user32.NewProc("KillTimer").Call(h.hwnd, guardTimer)
}

func (h *hostInput) cancel() {
	if h.isRemote() && h.capture != nil {
		h.capture(wire.Event{Kind: "emergency"})
	}
	h.leave()
}

func (h *hostInput) stop() {
	h.unpark()
	h.idleSeen = idlePoint.Load()
	h.stopHost()
}

func (h *hostInput) stopHost() {
	h.cancel()
	if h.mouse != 0 {
		unhook.Call(h.mouse)
		h.mouse = 0
	}
}

func (h *hostInput) fail() {
	// Tell the readiness loop to withdraw this host before trying again.
	retryAt.Store(time.Now().Add(4 * time.Second).UnixMilli())
	h.stop()
}

func (h *hostInput) sync() {
	if !h.enabled() {
		h.stopHost()
		h.syncIdle()
		return
	}
	h.unpark()
	if h.mouse == 0 {
		h.monitors = Screens()
		p, ok := pointerPosition()
		if !ok || len(h.monitors) == 0 {
			h.fail()
			return
		}
		h.previous = p
		h.mouse, _, _ = setHook.Call(14, h.mouseProc, h.instance, 0) // WH_MOUSE_LL
		if h.mouse == 0 {
			h.fail()
			return
		}
		retryAt.Store(0)
	}
	if req := requested.Load(); req != nil && req.remote {
		if !h.away && !h.arrive(req) {
			h.fail()
		}
	} else {
		h.leave()
	}
}

func (h *hostInput) guard() {
	if !h.away {
		return
	}
	p, ok := pointerPosition()
	// A cursor that escaped the parking point can indicate an OS hook
	// timeout or a switch to another desktop. Release immediately.
	if !ok || p != h.anchor || !h.enabled() || !h.isRemote() {
		h.cancel()
	}
}

// Local motion stays entirely local except at an outgoing edge. Do not split
// a chord or drag started locally. No ordinary key is queried.
func atBoundary(screens []wire.Screen, e wire.Event) bool {
	x, y := e.X-e.DX, e.Y-e.DY
	start, end := -1, -1
	for i, s := range screens {
		if x >= s.X && x < s.X+s.W && y >= s.Y && y < s.Y+s.H {
			start = i
		}
		if e.X >= s.X && e.X < s.X+s.W && e.Y >= s.Y && e.Y < s.Y+s.H {
			end = i
		}
		if start >= 0 && end >= 0 {
			// Windows already placed the pointer on a different local
			// monitor. Pass that event through without asking the router.
			if start != end {
				return false
			}
			break
		}
	}
	if start < 0 {
		start = end
	}
	if start < 0 {
		return false
	}
	s := screens[start]
	return e.DX < 0 && e.X <= s.X || e.DX > 0 && e.X >= s.X+s.W-1 ||
		e.DY < 0 && e.Y <= s.Y || e.DY > 0 && e.Y >= s.Y+s.H-1
}

func mouseButtonDown() bool {
	for _, vk := range [...]uintptr{1, 2, 4, 5, 6} {
		if v, _, _ := keyState.Call(vk); v&0x8000 != 0 {
			return true
		}
	}
	return false
}

func localChord() bool {
	if mouseButtonDown() {
		return true
	}
	for _, vk := range [...]uintptr{0x10, 0x11, 0x12, 0x5b, 0x5c} {
		if v, _, _ := keyState.Call(vk); v&0x8000 != 0 {
			return true
		}
	}
	return false
}

func mouseEvent(msg uintptr, record mouseRecord, base point) (wire.Event, bool) {
	e := wire.Event{X: int(record.pt.x), Y: int(record.pt.y)}
	switch msg {
	case 0x200:
		e.Kind = "move"
		e.DX, e.DY = e.X-int(base.x), e.Y-int(base.y)
		return e, e.DX != 0 || e.DY != 0
	case 0x201, 0x202, 0x204, 0x205, 0x207, 0x208:
		e.Kind = "button"
		e.Code = int(msg-0x201) / 3
		e.Down = (msg-0x201)%3 == 0
	case 0x20b, 0x20c:
		e.Kind = "button"
		e.Code = 2 + int(record.data>>16)
		e.Down = msg == 0x20b
		if e.Code < 3 || e.Code > 4 {
			return wire.Event{}, false
		}
	case 0x20a, 0x20e:
		e.Kind = "wheel"
		z := int(int16(record.data >> 16))
		if z == 0 {
			return wire.Event{}, false
		}
		step := z / 3
		if step == 0 {
			step = z
		}
		if msg == 0x20a {
			e.DY = step
		} else {
			e.DX = -step
		}
	default:
		return wire.Event{}, false
	}
	return e, true
}

// Complete the handoff on the hook thread, as soon as the router unlocks.
// The posted message can clean up the remote keyboard hook and hotkey later.
func (h *hostInput) routeMouse(e wire.Event) bool {
	if !h.capture(e) {
		return false
	}
	if !h.away {
		return h.isRemote()
	}
	if !h.isRemote() {
		h.restorePointer()
	}
	return true
}

func (h *hostInput) onMouse(n, msg uintptr, r *mouseRecord) uintptr {
	if n == 0 && r != nil && r.flags&1 == 0 && h.enabled() {
		if h.isRemote() {
			if h.away {
				e, ok := mouseEvent(msg, *r, h.anchor)
				if !ok || h.routeMouse(e) {
					return 1
				}
			} else {
				// Entry is posted to the same OS thread. Do not deliver a
				// click to the last local window during that transition.
				return 1
			}
		} else if msg == 0x200 {
			e, moved := mouseEvent(msg, *r, h.previous)
			h.previous = r.pt
			if !h.away && moved && atBoundary(h.monitors, e) && !localChord() && h.routeMouse(e) {
				return 1
			}
		}
	}
	v, _, _ := nextHook.Call(0, n, msg, uintptr(unsafe.Pointer(r)))
	return v
}

// Reverse the physical scan-code table without applying Cmd/Ctrl mapping.
// The router decides how to map the modifiers for each destination.
func macPhysical(k keyRecord) int {
	if k.vk == 0x13 || k.scan == 0 || k.scan > 0xff {
		return -1
	} // Pause / no physical key
	scan := uint16(k.scan)
	if k.flags&1 != 0 && k.vk != 0x90 {
		scan |= ext
	}
	for code := range 128 {
		if window.WindowsScan(code) == scan {
			return code
		}
	}
	return -1
}

func (h *hostInput) keyEvent(k keyRecord) (wire.Event, bool) {
	code := macPhysical(k)
	if code < 0 {
		return wire.Event{}, false
	}
	down := k.flags&0x80 == 0
	if down && code == 53 && (h.pressed[59] || h.pressed[62]) && (h.pressed[58] || h.pressed[61]) {
		return wire.Event{Kind: "emergency"}, true
	}
	e := wire.Event{Kind: "key", Code: code, Down: down, Repeat: down && h.pressed[code]}
	h.pressed[code] = down
	return e, true
}

func (h *hostInput) routeKey(r keyRecord) bool {
	if r.flags&0x10 != 0 || !h.away || !h.enabled() || !h.isRemote() {
		return false
	}
	e, ok := h.keyEvent(r)
	return ok && h.capture(e)
}

func (h *hostInput) onKey(n, msg uintptr, r *keyRecord) uintptr {
	if n == 0 && r != nil && h.routeKey(*r) {
		return 1
	}
	v, _, _ := nextHook.Call(0, n, msg, uintptr(unsafe.Pointer(r)))
	return v
}
