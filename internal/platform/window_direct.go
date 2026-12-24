package platform

import (
	"unicode/utf16"

	"omnikvm/internal/window"
)

// A down event chooses its route only once. Later movement or focus
// changes never turn a posted drag/key into a global one, or vice versa.
func directedRoute(kind string, posted, exposed bool) bool {
	switch kind {
	case "click", "down":
		return !exposed
	case "hover", "wheel":
		return posted || !exposed
	default:
		return posted
	}
}

type directedFocus struct {
	front         bool
	active, focus uintptr
}

func (d *directedFocus) matches(now directedFocus, root, hit uintptr) bool {
	if d.front != now.front || root == 0 || hit == 0 {
		return false
	}
	// A posted down can focus the clicked control asynchronously. This
	// is the only focus change allowed without a new explicit click.
	if now.active == root && now.focus == hit {
		*d = now
	}
	return *d == now
}

// Only fixed, local message IDs and scalar parameters are permitted.
// The peer cannot specify a destination, message number or virtual key.
type directedMessage struct {
	id, w, l uintptr
}

// WM_MOUSE* uses signed 16-bit words even on 64-bit Windows. In particular
// wheel messages use screen coordinates, which can be negative.
func directedMouse(i window.Input, x, y int) []directedMessage {
	if x < -32768 || x > 32767 || y < -32768 || y > 32767 || i.Mods & ^3 != 0 {
		return nil
	}
	at := uintptr(uint16(x)) | uintptr(uint16(y))<<16
	mods := uintptr(i.Mods) << 2 // MK_SHIFT, MK_CONTROL
	if i.Kind == "wheel" {
		var wheel []directedMessage
		for axis, d := range []int{3 * i.DY, -3 * i.DX} {
			if d != 0 {
				delta := uintptr(uint16(max(-32768, min(32767, d)))) << 16
				wheel = append(wheel, directedMessage{0x20a + uintptr(4*axis), mods | delta, at})
			}
		}
		return wheel
	}
	if i.Code != 0 && i.Code != 1 {
		return nil
	}
	down := directedMessage{0x201 + uintptr(3*i.Code), mods | 1<<i.Code, at}
	up := directedMessage{down.id + 1, mods, at}
	switch i.Kind {
	case "click":
		return []directedMessage{down, up}
	case "down":
		return []directedMessage{down}
	case "up":
		return []directedMessage{up}
	case "drag":
		return []directedMessage{{0x200, down.w, at}}
	case "hover":
		return []directedMessage{{0x200, mods, at}}
	}
	return nil
}

func directedKeys(i window.Input, scan uint16) []directedMessage {
	// Posted key messages don't change the real modifier state. Never
	// inject a global modifier, synthesize a shortcut, or paste instead.
	if i.Mods != 0 {
		return nil
	}
	if i.Kind == "text" {
		units := utf16.Encode([]rune(i.Text))
		msg := make([]directedMessage, len(units))
		for j, u := range units {
			msg[j] = directedMessage{0x102, uintptr(u), 1} // WM_CHAR
		}
		return msg
	}
	if i.Kind != "key" || scan == 0 {
		return nil
	}
	vk := map[int]uintptr{
		36: 0x0d, 48: 0x09, 51: 0x08, 53: 0x1b, 76: 0x0d,
		115: 0x24, 116: 0x21, 117: 0x2e, 119: 0x23, 121: 0x22,
		123: 0x25, 124: 0x27, 125: 0x28, 126: 0x26,
	}[i.Code]
	if vk == 0 {
		return nil
	}
	// Low eight bits are scan code, bit 8 marks an extended key.
	lp := 1 | uintptr(scan&0x1ff)<<16
	return []directedMessage{{0x100, vk, lp}, {0x101, vk, lp | 0xc0000000}}
}

// A posted gesture has its own button state. An unmatched release or a
// second down must not turn into a new click on a different control.
func directedGesture(i window.Input, held int) bool {
	switch i.Kind {
	case "drag", "up":
		return held == i.Code+1
	case "click", "down", "wheel", "hover", "key", "text":
		return held == 0
	}
	return false
}
