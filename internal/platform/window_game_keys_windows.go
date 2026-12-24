package platform

import (
	"errors"

	"omnikvm/internal/window"
)

var mapGameVK = user32.NewProc("MapVirtualKeyW")

// No game event may select a new destination. It uses exactly the route of
// the accepted click. Cleanup sends only the matching ups on that route.
func (s *sharedWindow) emitGameKey(scan uint16, down bool) bool {
	p := s.posted
	if p == nil {
		return key(scan, down)
	}
	if !s.owns(p.target.hwnd) || !p.target.same() {
		return false
	}
	vk, _, _ := mapGameVK.Call(gameScanForVK(scan), 3) // MAPVK_VSC_TO_VK_EX
	if vk == 0 {
		return false
	}
	m := gameKeyMessage(vk, scan, down)
	ok, _, _ := postMessage.Call(p.target.hwnd, m.id, m.w, m.l)
	return ok != 0
}

func (s *sharedWindow) localConflictLocked() bool {
	if !s.keys.active || s.posted != nil {
		return localChord()
	}
	return s.keys.localConflict(s.button, func(vk uintptr) bool {
		state, _, _ := keyState.Call(vk)
		return state&0x8000 != 0
	})
}

func (s *sharedWindow) gameKey(i window.Input) error {
	if !s.keys.active || !s.armed || !s.multi || !s.directed {
		return errors.New("请先点击要操作的游戏画面")
	}
	if i.Kind == "game-key-down" {
		if s.localConflictLocked() {
			return errors.New("请松开 Windows 上的按键后重新点击游戏")
		}
		if p := s.posted; p != nil {
			if !s.validPostedTarget(p.target, true) {
				return errPostedFocus
			}
		} else {
			g, ok := s.threadInfo()
			if !ok || g.active != s.hwnd || !s.front() || !s.same() || rootAt(s.focus.x, s.focus.y) != s.hwnd {
				return errClickChanged
			}
			// Some games have no child keyboard control. Only the exact
			// clicked foreground root can accept input without a focus HWND.
			rootOnly := g.focus == 0 && s.focus.hit == s.hwnd && s.focus.pinned == 0
			if !rootOnly && !s.controlMatches(g, true) {
				return errors.New("请在 Windows 激活游戏后，重新点击 Mac 上的游戏画面")
			}
		}
	}
	if !s.keys.apply(i, s.emitGameKey) {
		return errors.New("Windows 未接受游戏按键，请检查窗口焦点和应用权限")
	}
	return nil
}
