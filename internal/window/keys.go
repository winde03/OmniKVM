package window

// Scan-code translation preserves the active Windows keyboard layout. Bit 8
// indicates an E0-prefixed scan code. Unmapped media/Fn keys are ignored.
const ExtendedScan = 0x100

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
	54: ExtendedScan | 0x5c, 55: ExtendedScan | 0x5b, 56: 0x2a, 57: 0x3a, 58: 0x38, 59: 0x1d,
	60: 0x36, 61: ExtendedScan | 0x38, 62: ExtendedScan | 0x1d,
	// Numeric keypad
	65: 0x53, 67: 0x37, 69: 0x4e, 71: 0x45, 75: ExtendedScan | 0x35, 76: ExtendedScan | 0x1c, 78: 0x4a,
	81: 0x59, 82: 0x52, 83: 0x4f, 84: 0x50, 85: 0x51, 86: 0x4b, 87: 0x4c,
	88: 0x4d, 89: 0x47, 91: 0x48, 92: 0x49,
	// F1–F20
	122: 0x3b, 120: 0x3c, 99: 0x3d, 118: 0x3e, 96: 0x3f, 97: 0x40, 98: 0x41,
	100: 0x42, 101: 0x43, 109: 0x44, 103: 0x57, 111: 0x58, 105: 0x64, 107: 0x65,
	113: 0x66, 106: 0x67, 64: 0x68, 79: 0x69, 80: 0x6a, 90: 0x6b,
	// Help/Insert, Home, PageUp, Delete, End, PageDown, arrows
	114: ExtendedScan | 0x52, 115: ExtendedScan | 0x47, 116: ExtendedScan | 0x49, 117: ExtendedScan | 0x53, 119: ExtendedScan | 0x4f,
	121: ExtendedScan | 0x51, 123: ExtendedScan | 0x4b, 124: ExtendedScan | 0x4d, 125: ExtendedScan | 0x50, 126: ExtendedScan | 0x48,
}

// WindowsScan is the single physical mapping shared by full KVM and
// floating windows. Each endpoint validates the Mac position locally.
func WindowsScan(code int) uint16 {
	if code < 0 || code >= len(macScan) {
		return 0
	}
	return macScan[code]
}

// GameKey leaves Command/Option shortcuts and locking keys local. In
// particular, never turn Command into a Windows key on the floating view.
func GameKey(code int) bool {
	switch code {
	case 54, 55, 57, 58, 61, 71:
		return false
	}
	return WindowsScan(code) != 0
}

func (i Input) IsGameKey() bool {
	return i.Kind == "game-key-down" || i.Kind == "game-key-up"
}
