package platform

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"

	"omnikvm/internal/wire"
)

func systemLibrary(name string) *syscall.LazyDLL {
	var path [32768]uint16
	n, _, _ := kernel32.NewProc("GetSystemDirectoryW").Call(uintptr(unsafe.Pointer(&path[0])), uintptr(len(path)))
	if n == 0 || n >= uintptr(len(path)) {
		panic("Windows system directory unavailable")
	}
	return syscall.NewLazyDLL(syscall.UTF16ToString(path[:n]) + "\\" + name)
}

var (
	user32              = systemLibrary("user32.dll")
	kernel32            = syscall.NewLazyDLL("kernel32.dll")
	shell32             = syscall.NewLazyDLL("shell32.dll")
	sendInput           = user32.NewProc("SendInput")
	enumMonitors        = user32.NewProc("EnumDisplayMonitors")
	getMonitorInfo      = user32.NewProc("GetMonitorInfoW")
	enumDisplaySettings = user32.NewProc("EnumDisplaySettingsW")
	sysMetrics          = user32.NewProc("GetSystemMetrics")
)

func init() {
	// Per-monitor aware v2. Windows scales positions for DPI-unaware processes.
	aware := user32.NewProc("SetProcessDpiAwarenessContext")
	if aware.Find() == nil {
		if ok, _, _ := aware.Call(^uintptr(3)); ok != 0 {
			return
		}
	}
	user32.NewProc("SetProcessDPIAware").Call()
}

func Ready() bool { return !sessionUnavailable.Load() }

// Windows does not use the macOS privacy pane or its Finder action.
func RequestAccess(reveal bool) {}

func InputStatus(host bool) wire.InputStatus {
	if !Ready() {
		return wire.InputSession
	}
	if host && !CaptureReady() {
		return wire.InputUnavailable
	}
	return wire.InputReady
}

type rect struct{ left, top, right, bottom int32 }
type monitorInfo struct {
	size         uint32
	bounds, work rect
	flags        uint32
	device       [32]uint16
}
type devMode struct {
	name                      [32]uint16
	spec, driver, size, extra uint16
	fields                    uint32
	x, y                      int32
	orientation               uint32
	rest                      [132]byte
}

type desktop struct{ x, y, w, h int }

var virtual atomic.Pointer[desktop]

func readDesktop() *desktop {
	metric := func(i uintptr) int {
		v, _, _ := sysMetrics.Call(i)
		return int(int32(v))
	}
	d := &desktop{metric(76), metric(77), metric(78), metric(79)}
	virtual.Store(d)
	return d
}

// NewCallback allocates a permanent trampoline. Keep one callback and serialize
// the synchronous enumeration, even if several UI requests ask for screens.
var (
	screenLock      sync.Mutex
	foundScreens    []wire.Screen
	monitorCallback = syscall.NewCallback(func(h, _, _, _ uintptr) uintptr {
		var m monitorInfo
		m.size = uint32(unsafe.Sizeof(m))
		if ok, _, _ := getMonitorInfo.Call(h, uintptr(unsafe.Pointer(&m))); ok == 0 {
			return 1
		}
		r := m.bounds
		if r.right <= r.left || r.bottom <= r.top {
			return 1
		}
		id := strings.TrimPrefix(syscall.UTF16ToString(m.device[:]), "\\\\.\\")
		var dm devMode
		dm.size = uint16(unsafe.Sizeof(dm))
		rotation := 0
		if ok, _, _ := enumDisplaySettings.Call(uintptr(unsafe.Pointer(&m.device[0])), 0xffffffff, uintptr(unsafe.Pointer(&dm))); ok != 0 {
			rotation = int(dm.orientation%4) * 90
		}
		foundScreens = append(foundScreens, wire.Screen{
			ID: id, Name: fmt.Sprintf("Windows %s", strings.TrimPrefix(id, "DISPLAY")),
			X: int(r.left), Y: int(r.top), W: int(r.right - r.left), H: int(r.bottom - r.top),
			Rotation: rotation,
		})
		return 1
	})
)

func Screens() []wire.Screen {
	screenLock.Lock()
	defer screenLock.Unlock()
	d := readDesktop()
	foundScreens = nil
	enumMonitors.Call(0, 0, monitorCallback, 0)
	if len(foundScreens) == 0 && d.w > 0 && d.h > 0 {
		return []wire.Screen{{ID: "DISPLAY1", Name: "Windows 1", X: d.x, Y: d.y, W: d.w, H: d.h}}
	}
	sort.Slice(foundScreens, func(i, j int) bool { return foundScreens[i].ID < foundScreens[j].ID })
	return foundScreens
}

// SendInput's union is pointer-aligned, 32 bytes long on amd64 and arm64.
type mouseInput struct {
	x, y              int32
	data, flags, time uint32
	extra             uintptr
}
type keyInput struct {
	vk, scan    uint16
	flags, time uint32
	extra       uintptr
}
type input struct {
	kind  uint32
	mouse mouseInput
}

func send(in input) bool {
	n, _, _ := sendInput.Call(1, uintptr(unsafe.Pointer(&in)), unsafe.Sizeof(in))
	return n == 1
}

// Windows maps [0,65536) to the entire virtual desktop. Aim at pixel centers,
// so the far edges remain reachable on mixed-DPI and negative-origin desktops.
func absolute(p, origin, span int) int32 {
	if span <= 1 {
		return 0
	}
	return int32((2*min(max(p-origin, 0), span-1) + 1) * 32768 / span)
}

func move(x, y int) {
	d := virtual.Load()
	if d == nil {
		d = readDesktop()
	}
	send(input{mouse: mouseInput{
		x: absolute(x, d.x, d.w), y: absolute(y, d.y, d.h),
		flags: 0x8000 | 0x4000 | 0x0001, // ABSOLUTE | VIRTUALDESK | MOVE
	}})
}

func button(code int, down bool) bool {
	var m mouseInput
	switch code {
	case 0:
		m.flags = 2
	case 1:
		m.flags = 8
	case 2:
		m.flags = 32
	case 3, 4:
		m.flags = 128
		m.data = uint32(code - 2)
	default:
		return false
	}
	if !down {
		m.flags <<= 1
	}
	return send(input{mouse: m})
}

// Scan-code translation preserves the active Windows keyboard layout. Bit 8
// indicates an E0-prefixed scan code. Unmapped media/Fn keys are ignored.
const ext = 0x100

var macScan = [128]uint16{
	// ANSI alphanumerics, ISO extra key and punctuation
	0: 0x1e, 1: 0x1f, 2: 0x20, 3: 0x21, 4: 0x23, 5: 0x22, 6: 0x2c, 7: 0x2d,
	8: 0x2e, 9: 0x2f, 10: 0x56, 11: 0x30, 12: 0x10, 13: 0x11, 14: 0x12, 15: 0x13,
	16: 0x15, 17: 0x14, 18: 0x02, 19: 0x03, 20: 0x04, 21: 0x05, 22: 0x07, 23: 0x06,
	24: 0x0d, 25: 0x0a, 26: 0x08, 27: 0x0c, 28: 0x09, 29: 0x0b, 30: 0x1b, 31: 0x18,
	32: 0x16, 33: 0x1a, 34: 0x17, 35: 0x19, 36: 0x1c, 37: 0x26, 38: 0x24, 39: 0x28,
	40: 0x25, 41: 0x27, 42: 0x2b, 43: 0x33, 44: 0x35, 45: 0x31, 46: 0x32, 47: 0x34,
	48: 0x0f, 49: 0x39, 50: 0x29, 51: 0x0e, 53: 0x01,
	// Right/left Cmd, Shift, Caps Lock, Option, Ctrl, right Shift/Option/Ctrl
	54: ext | 0x5c, 55: ext | 0x5b, 56: 0x2a, 57: 0x3a, 58: 0x38, 59: 0x1d,
	60: 0x36, 61: ext | 0x38, 62: ext | 0x1d,
	// Numeric keypad
	65: 0x53, 67: 0x37, 69: 0x4e, 71: 0x45, 75: ext | 0x35, 76: ext | 0x1c, 78: 0x4a,
	81: 0x59, 82: 0x52, 83: 0x4f, 84: 0x50, 85: 0x51, 86: 0x4b, 87: 0x4c,
	88: 0x4d, 89: 0x47, 91: 0x48, 92: 0x49,
	// F1–F20
	122: 0x3b, 120: 0x3c, 99: 0x3d, 118: 0x3e, 96: 0x3f, 97: 0x40, 98: 0x41,
	100: 0x42, 101: 0x43, 109: 0x44, 103: 0x57, 111: 0x58, 105: 0x64, 107: 0x65,
	113: 0x66, 106: 0x67, 64: 0x68, 79: 0x69, 80: 0x6a, 90: 0x6b,
	// Help/Insert, Home, PageUp, Delete, End, PageDown, arrows
	114: ext | 0x52, 115: ext | 0x47, 116: ext | 0x49, 117: ext | 0x53, 119: ext | 0x4f,
	121: ext | 0x51, 123: ext | 0x4b, 124: ext | 0x4d, 125: ext | 0x50, 126: ext | 0x48,
}

func scanCode(code int, swap bool) uint16 {
	if code < 0 || code >= len(macScan) {
		return 0
	}
	if swap {
		switch code {
		case 54:
			code = 62
		case 55:
			code = 59
		case 59:
			code = 55
		case 62:
			code = 54
		}
	}
	return macScan[code]
}

func key(scan uint16, down bool) bool {
	in := input{kind: 1}
	k := (*keyInput)(unsafe.Pointer(&in.mouse))
	k.scan = scan & 255
	k.flags = 8 // KEYEVENTF_SCANCODE
	if scan&ext != 0 {
		k.flags |= 1
	}
	if !down {
		k.flags |= 2
	}
	return send(in)
}

var held struct {
	sync.Mutex
	keys    [128]uint16
	buttons [5]bool
}

func Inject(e wire.Event) {
	held.Lock()
	defer held.Unlock()
	if !Ready() && e.Kind != "release" && e.Kind != "emergency" {
		return
	}
	switch e.Kind {
	case "move":
		move(e.X, e.Y)
	case "wheel":
		// 40 pixels per detent. High-resolution wheels can send partial ticks.
		if e.DY != 0 {
			send(input{mouse: mouseInput{data: uint32(3 * e.DY), flags: 0x0800}})
		}
		if e.DX != 0 {
			send(input{mouse: mouseInput{data: uint32(-3 * e.DX), flags: 0x1000}})
		}
	case "button":
		if e.Code >= 0 && e.Code < len(held.buttons) && held.buttons[e.Code] != e.Down && button(e.Code, e.Down) {
			held.buttons[e.Code] = e.Down
		}
	case "key":
		if e.Code < 0 || e.Code >= len(held.keys) {
			return
		}
		// Always release the exact scan code used by the original press,
		// even when the user toggles Cmd/Ctrl mapping mid-chord.
		scan := held.keys[e.Code]
		if scan == 0 {
			if !e.Down {
				return
			}
			scan = scanCode(e.Code, e.Map)
		}
		if scan != 0 && key(scan, e.Down) {
			if e.Down {
				held.keys[e.Code] = scan
			} else {
				held.keys[e.Code] = 0
			}
		}
	case "release", "emergency":
		for code, down := range held.buttons {
			if down && button(code, false) {
				held.buttons[code] = false
			}
		}
		for code, scan := range held.keys {
			if scan != 0 && key(scan, false) {
				held.keys[code] = 0
			}
		}
	}
}
