package platform

import (
	"errors"
	"time"
	"unicode/utf16"
	"unsafe"

	"omnikvm/internal/window"
)

func (s *sharedWindow) clickedRenderer(child uintptr) bool {
	// The keyboard owner must be the same active window as the initial
	// click, and the clicked page must still be under that point.
	if child == 0 || rootOf(child) != s.hwnd {
		return false
	}
	var pid uint32
	tid, _, _ := winThread.Call(child, uintptr(unsafe.Pointer(&pid)))
	current, _, _ := winAtPoint.Call(packedPoint(s.focus.x, s.focus.y))
	if current != s.focus.hit {
		return false
	}
	var r rect
	if ok, _, _ := winRect.Call(child, uintptr(unsafe.Pointer(&r))); ok == 0 {
		return false
	}
	return s.focus.onRenderer(classOf(child), tid == s.tid && pid == s.pid, int(r.left), int(r.top), int(r.right), int(r.bottom))
}

func (s *sharedWindow) controlMatches(g guiThreadInfo, typing bool) bool {
	if g.active != s.hwnd || (g.focus != 0 && !s.owns(g.focus)) {
		return false
	}
	hit := s.focus.hit
	related := false
	if child := s.focus.rendererChild(s.hwnd, g.focus); child != 0 {
		related = s.clickedRenderer(child)
	} else if hit != 0 && g.focus != 0 && g.focus != hit && hit != s.hwnd && g.focus != s.hwnd {
		// Composite controls can focus their own child or parent. The
		// top-level HWND alone cannot establish this relationship.
		a, _, _ := winIsChild.Call(hit, g.focus)
		b, _, _ := winIsChild.Call(g.focus, hit)
		related = a != 0 || b != 0
	}
	return s.focus.observe(g.focus, related, typing, time.Now())
}

func keyRecordInput(scan uint16, flags uint32) input {
	in := input{kind: 1}
	k := (*keyInput)(unsafe.Pointer(&in.mouse))
	k.scan, k.flags = scan, flags
	return in
}

func physicalKey(code int, up bool) input {
	return keyRecordInput(scanStroke(scanCode(code, false), !up))
}

func appendMods(batch []input, mods int, up bool) []input {
	// Shift and Control are the only remotely held modifiers. Reverse
	// their order on release to give applications a balanced chord.
	if !up && mods&1 != 0 {
		batch = append(batch, physicalKey(56, false))
	}
	if mods&2 != 0 {
		batch = append(batch, physicalKey(59, up))
	}
	if up && mods&1 != 0 {
		batch = append(batch, physicalKey(56, true))
	}
	return batch
}

func textBatch(text string) []input {
	units := utf16.Encode([]rune(text))
	batch := make([]input, 0, len(units)*2)
	for _, u := range units {
		// KEYEVENTF_UNICODE sends already committed IME text, not the
		// keystrokes used to compose it. Never paste or append Enter.
		batch = append(batch, keyRecordInput(u, 4), keyRecordInput(u, 6))
	}
	return batch
}

func pointerKey(code int, up bool) input {
	flags := uint32(2)
	if code == 1 {
		flags = 8
	}
	if up {
		flags <<= 1
	}
	return input{mouse: mouseInput{flags: flags}}
}

func atClientPoint(r rect, x, y int) (int, int, bool) {
	if x < 0 || y < 0 || x >= int(r.right-r.left) || y >= int(r.bottom-r.top) {
		return 0, 0, false
	}
	return int(r.left) + x, int(r.top) + y, true
}

// Send one contiguous sequence per click, chord or IME commit. No other
// input is inserted between a modifier press and the corresponding key.
func sendWindowInput(batch []input) bool {
	if len(batch) == 0 {
		return false
	}
	n, _, _ := sendInput.Call(uintptr(len(batch)), uintptr(unsafe.Pointer(&batch[0])), unsafe.Sizeof(batch[0]))
	if int(n) == len(batch) {
		return true
	}
	// A partial write is rare (e.g. a desktop becoming unavailable). Only
	// undo presses that actually made it into the Windows input stream.
	// Generated batches release presses in reverse order. Discard balanced
	// pairs rather than sending stray key-ups for already committed text.
	var held []input
	for _, in := range batch[:n] {
		if in.kind == 1 {
			k := (*keyInput)(unsafe.Pointer(&in.mouse))
			if k.flags&2 == 0 {
				k.flags |= 2
				held = append(held, in)
			} else if len(held) != 0 {
				held = held[:len(held)-1]
			}
		} else if in.mouse.flags == 2 || in.mouse.flags == 8 {
			in.mouse.flags <<= 1
			held = append(held, in)
		} else if (in.mouse.flags == 4 || in.mouse.flags == 16) && len(held) != 0 {
			held = held[:len(held)-1]
		}
	}
	for i := len(held) - 1; i >= 0; i-- {
		send(held[i])
	}
	return false
}

// Caller holds s.mu. This source owns only its own drag button/modifiers.
// Never call the ordinary KVM's global release from a floating window.
func (s *sharedWindow) releaseLocked() {
	s.keys.reset(s.emitGameKey)
	s.cancelPosted()
	if s.button != 0 {
		button(s.button-1, false)
	}
	if s.mods&2 != 0 {
		key(scanCode(59, false), false)
	}
	if s.mods&1 != 0 {
		key(scanCode(56, false), false)
	}
	s.button, s.mods, s.armed = 0, 0, false
	s.focus = controlFocus{}
}

func (s *sharedWindow) keyboard(i window.Input) error {
	if !s.armed || s.button != 0 {
		return errors.New("请先点击要输入的位置")
	}
	if localChord() {
		return errors.New("请松开 Windows 上的按键，再点击输入框")
	}
	var batch []input
	if i.Kind == "text" {
		batch = textBatch(i.Text)
	} else {
		if scanCode(i.Code, false) == 0 {
			return errors.New("暂不支持此按键")
		}
		batch = appendMods(batch, i.Mods, false)
		batch = append(batch, physicalKey(i.Code, false), physicalKey(i.Code, true))
		batch = appendMods(batch, i.Mods, true)
	}
	// Child edit controls belong to the shared root. Menus, modal sheets
	// and a different top-level window in the same application do not.
	g, ok := s.threadInfo()
	if !ok || !s.controlMatches(g, true) || !s.front() || !s.same() {
		return errors.New("未能确认输入焦点，请重新点击输入框")
	}
	// An overlay may have appeared after an exposed physical click.
	// Require another click to bind directed input instead of sending a
	// global shortcut behind an overlay or silently changing routes.
	if s.multi && s.directed && rootAt(s.focus.x, s.focus.y) != s.hwnd {
		return errClickChanged
	}
	if !sendWindowInput(batch) {
		return errors.New("Windows 未能完成输入，请核对文字和应用权限")
	}
	// A deliberate Tab/Shift-Tab, Find or address-bar shortcut may switch
	// focus once within this HWND. Never implicitly rebind on other keys.
	if i.Kind == "key" && (i.Code == 48 && i.Mods&2 == 0 || i.Mods == 2 && (i.Code == 3 || i.Code == 37)) {
		s.focus.navigateUntil = time.Now().Add(120 * time.Millisecond)
	}
	return nil
}

func (s *sharedWindow) pointer(i window.Input) bool {
	if i.Kind == "drag" || i.Kind == "up" {
		if s.button != i.Code+1 {
			return false
		}
	} else if s.button != 0 || s.localConflictLocked() {
		return false
	}
	x, y, ok := atClientPoint(s.bounds, i.X, i.Y)
	if !ok {
		return false
	}
	d := virtual.Load()
	if d == nil {
		d = readDesktop()
	}
	if x < d.x || y < d.y || x >= d.x+d.w || y >= d.y+d.h {
		return false
	}
	batch := make([]input, 0, 10)
	batch = append(batch, input{mouse: mouseInput{x: absolute(x, d.x, d.w), y: absolute(y, d.y, d.h), flags: 0x8000 | 0x4000 | 1}})
	mods := i.Mods & 3
	switch i.Kind {
	case "down", "click":
		batch = appendMods(batch, mods, false)
		batch = append(batch, pointerKey(i.Code, false))
		if i.Kind == "click" {
			batch = append(batch, pointerKey(i.Code, true))
			batch = appendMods(batch, mods, true)
		}
	case "up":
		batch = append(batch, pointerKey(i.Code, true))
		batch = appendMods(batch, s.mods, true)
	case "wheel":
		batch = appendMods(batch, mods, false)
		if i.DY != 0 {
			batch = append(batch, input{mouse: mouseInput{data: uint32(3 * i.DY), flags: 0x0800}})
		}
		if i.DX != 0 {
			batch = append(batch, input{mouse: mouseInput{data: uint32(-3 * i.DX), flags: 0x1000}})
		}
		batch = appendMods(batch, mods, true)
	case "drag", "hover":
	default:
		return false
	}
	// A topmost overlay can cover one pixel while the source is still
	// foreground. Don't click through another app or a separate popup.
	hit, _, _ := winAtPoint.Call(packedPoint(x, y))
	if !s.owns(hit) || !s.front() || !s.same() || !sendWindowInput(batch) {
		return false
	}
	if i.Kind == "down" || i.Kind == "click" {
		s.posted = nil
		s.focus = controlFocus{hit: hit, x: x, y: y}
		s.hint = ""
	}
	switch i.Kind {
	case "down":
		s.button, s.mods, s.armed = i.Code+1, mods, s.keys.active
	case "click", "up":
		s.button, s.mods, s.armed = 0, 0, i.Code == 0 || s.keys.active
		if s.armed {
			if g, ok := s.threadInfo(); ok && !s.controlMatches(g, false) {
				return false
			}
		}
	}
	return true
}

func (s *sharedWindow) Apply(i window.Input) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i.Kind == "release" {
		s.releaseLocked()
		return nil
	}
	if i.Kind == "close" {
		s.closeLocked()
		return nil
	}
	if !s.armed && (i.Kind == "hover" || i.Kind == "wheel") {
		if s.closed {
			return errWindowGone
		}
		return nil
	}
	if !i.Valid() || s.refreshLocked() != nil || s.status != "" || i.Revision != s.revision || len(s.picture.data) == 0 {
		s.releaseLocked()
		return errClickChanged
	}
	// Select the route once. A failed or partially accepted message must
	// never be replayed as global input (or the reverse).
	posted := s.multi && s.directed && s.usePosted(i)
	if i.Kind == "down" || i.Kind == "click" {
		if !i.Game || posted != (s.posted != nil) {
			s.keys.reset(s.emitGameKey)
		}
		s.keys.active = i.Game && s.multi && s.directed && (i.Code == 0 || s.keys.active)
	}
	var err error
	if i.IsGameKey() {
		err = s.gameKey(i)
	} else if s.keys.active && (i.Kind == "key" || i.Kind == "text" || i.Mods != 0) {
		err = errClickChanged
	} else if posted {
		err = s.applyPosted(i)
	} else if !s.front() {
		err = errNeedForeground
	} else if i.Kind == "key" || i.Kind == "text" {
		err = s.keyboard(i)
	} else if !s.pointer(i) && i.Kind != "hover" {
		err = errors.New("请确认点击位置未被其他窗口遮挡，再试一次")
	}
	// A passive hover can race with the last injected mouse-up. A
	// skipped movement does not invalidate a verified keyboard target.
	if err != nil {
		s.releaseLocked()
	}
	return err
}
