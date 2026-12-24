package platform

import "omnikvm/internal/window"

// A binding starts at an explicit game click in one floating window. Keep
// these keys separate from the KVM router and the office shortcut batches.
type gameKeyboard struct {
	active bool
	held   [128]bool
}

func (g *gameKeyboard) pressed() bool { return g.held != [128]bool{} }

// Only the sender of a successful down owns its up. A user can hold W,
// strafe, jump and release individual keys without OS repeats adding taps.
func (g *gameKeyboard) apply(i window.Input, emit func(uint16, bool) bool) bool {
	if !g.active || !i.IsGameKey() || !i.Valid() {
		return false
	}
	code, down := i.Code, i.Kind == "game-key-down"
	if g.held[code] == down {
		return true
	}
	// Keep Ctrl+Esc and Ctrl+Shift+Esc local, in either press order.
	if down && (code == 53 && (g.held[59] || g.held[62]) || (code == 59 || code == 62) && g.held[53]) {
		return false
	}
	if !emit(window.WindowsScan(code), down) {
		return false
	}
	g.held[code] = down
	return true
}

func (g *gameKeyboard) reset(emit func(uint16, bool) bool) {
	// End ordinary presses before the modifiers that accompanied them.
	for _, mods := range []bool{false, true} {
		for code, down := range g.held {
			if down && (code == 56 || code == 59 || code == 60 || code == 62) == mods {
				emit(window.WindowsScan(code), false)
			}
		}
	}
	*g = gameKeyboard{}
}

// GetAsyncKeyState includes our own injected modifiers and button. Ignore
// only those exact sides/buttons, never a different local modifier.
func (g *gameKeyboard) localConflict(button int, isDown func(uintptr) bool) bool {
	for _, vk := range [...]uintptr{1, 2, 4, 5, 6, 0x5b, 0x5c, 0xa4, 0xa5} {
		if (vk > 2 || int(vk) != button) && isDown(vk) {
			return true
		}
	}
	for side, code := range [...]int{56, 60, 59, 62} {
		if !g.held[code] && isDown(0xa0+uintptr(side)) {
			return true
		}
	}
	return false
}

// MapVirtualKey expects an E0 prefix in the high byte. WM_KEY* instead
// uses bit 24 of lParam to distinguish arrows from the numeric keypad.
func gameScanForVK(scan uint16) uintptr {
	if scan&window.ExtendedScan != 0 {
		return uintptr(scan&255) | 0xe000
	}
	return uintptr(scan)
}
func gameKeyMessage(vk uintptr, scan uint16, down bool) directedMessage {
	switch vk {
	case 0xa0, 0xa1:
		vk = 0x10 // VK_SHIFT
	case 0xa2, 0xa3:
		vk = 0x11 // VK_CONTROL
	}
	m := directedMessage{0x100, vk, 1 | uintptr(scan&0x1ff)<<16}
	if !down {
		m.id = 0x101
		m.l |= 0xc0000000
	}
	return m
}

// SendInput expects the E0 prefix as KEYEVENTF_EXTENDEDKEY, not as part
// of the scan byte. This is what distinguishes arrows from keypad digits.
func scanStroke(scan uint16, down bool) (uint16, uint32) {
	flags := uint32(8) // KEYEVENTF_SCANCODE
	if scan&window.ExtendedScan != 0 {
		flags |= 1
	}
	if !down {
		flags |= 2
	}
	return scan & 255, flags
}
