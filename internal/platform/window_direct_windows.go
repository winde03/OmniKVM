package platform

import (
	"errors"
	"unsafe"

	"omnikvm/internal/window"
)

var (
	winChildAt     = user32.NewProc("ChildWindowFromPointEx")
	winUnicode     = user32.NewProc("IsWindowUnicode")
	errPosted      = errors.New("Windows 未能完成后台输入，请核对内容。部分游戏需在 Windows 前台操作")
	errPostedFocus = errors.New("未能确认后台输入位置，请重新点击输入框")
)

// Only a local hit-test of a displayed, approved window can create this
// binding. Its button is never a physical Windows button.
type postedControl struct {
	target windowTarget
	x, y   int // screen position of the initial down, independent of drag/hover
	directedFocus
	button int
}

func (s *sharedWindow) owns(h uintptr) bool {
	if h == 0 || h == 0xffff || rootOf(h) != s.hwnd {
		return false
	}
	if h != s.hwnd {
		if child, _, _ := winIsChild.Call(s.hwnd, h); child == 0 {
			return false
		}
	}
	var pid uint32
	tid, _, _ := winThread.Call(h, uintptr(unsafe.Pointer(&pid)))
	return tid != 0 && pid != 0 && pid == s.pid
}

// Descend through the shared root only. WindowFromPoint would return the
// *covering* application, which must never be a posted input destination.
// Stop on disabled or cross-process children instead of clicking through.
func (s *sharedWindow) postedHit(x, y int) (windowTarget, bool) {
	t := s.windowTarget
	for depth := 0; depth < 32; depth++ {
		r, ok := t.client()
		if !ok || x < int(r.left) || y < int(r.top) || x >= int(r.right) || y >= int(r.bottom) {
			break
		}
		h, _, _ := winChildAt.Call(t.hwnd, packedPoint(x-int(r.left), y-int(r.top)), 5) // SKIPINVISIBLE | SKIPTRANSPARENT
		if h == t.hwnd {
			return t, true
		}
		if !s.owns(h) {
			break
		}
		t = windowTarget{hwnd: h, class: classOf(h)}
		t.tid, _, _ = winThread.Call(h, uintptr(unsafe.Pointer(&t.pid)))
		// Thread focus and modal state are checked against the root's
		// message queue. Do not cross into a separate input queue.
		if t.class == "" || t.tid != s.tid || t.pid != s.pid || !t.visible() {
			break
		}
	}
	return windowTarget{}, false
}

func (s *sharedWindow) usePosted(i window.Input) bool {
	exposed := false
	switch i.Kind {
	case "click", "down", "hover", "wheel":
		x, y, ok := atClientPoint(s.bounds, i.X, i.Y)
		exposed = ok && s.front() && rootAt(x, y) == s.hwnd
	}
	return directedRoute(i.Kind, s.posted != nil, exposed)
}

func (s *sharedWindow) postedMatches(front bool, g guiThreadInfo) bool {
	p := s.posted
	if p == nil || !s.directed || !s.multi || !s.owns(p.target.hwnd) || !p.target.same() || !p.target.visible() {
		return false
	}
	return p.matches(directedFocus{front, g.active, g.focus}, s.hwnd, p.target.hwnd)
}

func (s *sharedWindow) cancelPosted() {
	p := s.posted
	s.posted = nil
	// Cleanup only. WM_CANCELMODE cancels tracking without completing
	// another click or changing the state of the system mouse.
	if p != nil && p.button != 0 && s.canPreview(true) && s.owns(p.target.hwnd) && p.target.same() && p.target.visible() {
		postMessage.Call(p.target.hwnd, 0x1f, 0, 0)
	}
}

func (s *sharedWindow) validPostedTarget(target windowTarget, keyboard bool) bool {
	if !s.canPreview(true) || !target.visible() {
		return false
	}
	if r, valid := s.client(); !valid || r != s.bounds {
		return false
	}
	g, ok := s.threadInfo()
	if !ok || g.flags&(2|4|8|16) != 0 || g.menuOwner != 0 || g.moveSize != 0 || (g.capture != 0 && g.capture != target.hwnd) {
		return false
	}
	p := s.posted
	if p != nil && !s.postedMatches(s.front(), g) {
		return false
	}
	if keyboard {
		if p == nil || !s.armed || target != p.target || g.active == s.hwnd && g.focus != 0 && g.focus != target.hwnd {
			return false
		}
		hit, ok := s.postedHit(p.x, p.y)
		return ok && hit == target
	}
	return true
}

func (s *sharedWindow) applyPosted(i window.Input) error {
	p := s.posted
	held := 0
	if p != nil {
		held = p.button
	}
	if s.button != 0 || !directedGesture(i, held) || localChord() {
		if i.Kind == "hover" {
			return nil
		}
		return errClickChanged
	}
	var target windowTarget
	var messages []directedMessage
	keyboard := i.Kind == "text" || i.Kind == "key"
	if keyboard {
		if p == nil || !s.armed {
			return errPostedFocus
		}
		target = p.target
		if i.Kind == "text" {
			if unicode, _, _ := winUnicode.Call(target.hwnd); unicode == 0 {
				return errPosted
			}
		}
		messages = directedKeys(i, scanCode(i.Code, false))
		if len(messages) == 0 {
			return errors.New("后台不支持此组合键，请将原窗口切到 Windows 前台后重新点击")
		}
	} else {
		x, y, valid := atClientPoint(s.bounds, i.X, i.Y)
		if !valid {
			return errClickChanged
		}
		if held != 0 {
			target = p.target
		} else {
			var ok bool
			target, ok = s.postedHit(x, y)
			if !ok {
				if i.Kind == "hover" {
					return nil
				}
				return errClickChanged
			}
		}
		if i.Kind == "down" || i.Kind == "click" {
			g, ok := s.threadInfo()
			if !ok {
				return errClickChanged
			}
			if s.keys.active && p != nil && target != p.target {
				s.keys.reset(s.emitGameKey)
				s.keys.active = i.Game && i.Code == 0
			}
			p = &postedControl{target: target, x: x, y: y, directedFocus: directedFocus{s.front(), g.active, g.focus}}
			s.posted, s.armed, s.focus = p, s.keys.active, controlFocus{}
			s.hint = ""
		}
		if i.Kind != "wheel" {
			r, valid := target.client()
			if !valid {
				return errClickChanged
			}
			x -= int(r.left)
			y -= int(r.top)
		}
		messages = directedMouse(i, x, y)
	}
	if len(messages) == 0 {
		return errPosted
	}
	// Never retry a partial sequence. A successful PostMessage only means
	// queued. Applications using Raw Input can ignore it.
	for n, m := range messages {
		// Long commits can span a window change. Recheck the binding and
		// desktop during delivery, in addition to the HWND on every unit.
		if n%32 == 0 && !s.validPostedTarget(target, keyboard) {
			if keyboard {
				return errPostedFocus
			}
			return errClickChanged
		}
		if !Ready() || !s.owns(target.hwnd) || !target.same() {
			return errClickChanged
		}
		if accepted, _, _ := postMessage.Call(target.hwnd, m.id, m.w, m.l); accepted == 0 {
			return errPosted
		}
		switch m.id {
		case 0x201, 0x204:
			p.button = i.Code + 1
		case 0x202, 0x205:
			p.button = 0
			s.armed = i.Code == 0 || s.keys.active
			if !s.armed {
				s.posted = nil
			}
		}
	}
	return nil
}
