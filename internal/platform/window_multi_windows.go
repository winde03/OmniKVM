package platform

import (
	"errors"
	"time"
	"unsafe"

	"omnikvm/internal/window"
)

var (
	winDWMAttribute   = systemLibrary("dwmapi.dll").NewProc("DwmGetWindowAttribute")
	winActivate       = user32.NewProc("SetForegroundWindow")
	errNeedForeground = errors.New("请在 Windows 将此窗口切到前台，再点击要操作的位置")
	errClickChanged   = errors.New("窗口状态已改变，请核对画面后重新点击")
)

// Identity is local to Windows and immutable. Two windows of the same
// process, even on the same UI thread, must remain separate.
func (s *sharedWindow) SameWindow(other window.Source) bool {
	t, ok := other.(*sharedWindow)
	return ok && t != nil && s.hwnd != 0 && s.windowTarget == t.windowTarget
}

func (s *sharedWindow) SetMulti(enabled bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !enabled && s.directed {
		s.releaseLocked()
		s.directed = false
	}
	s.multi = enabled
}

// SetDirected enables posted input only for a negotiated session, never
// just because a window can be previewed in the background.
func (s *sharedWindow) SetDirected(enabled bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.directed != enabled {
		s.releaseLocked()
		s.directed = enabled
	}
}

func (s *sharedWindow) Foreground() bool { return s.front() }

// A repeated title-bar drag is resolved to the existing viewer. Restore
// the original bounds using the disposable drag source, without starting
// a second capture loop.
func (s *sharedWindow) RestoreDrop() { s.restoreOnce.Do(s.restore) }

// IsWindowVisible stays true for ordinary taskbar minimization. Applications
// which close to the tray remove WS_VISIBLE instead. Allow short hide/show
// cycles during layout changes, but never share a pixel while hidden.
func (s *sharedWindow) hiddenTooLong(visible bool, now time.Time) bool {
	if visible {
		s.hiddenSince = time.Time{}
		return false
	}
	if s.hiddenSince.IsZero() {
		s.hiddenSince = now
	}
	return now.Sub(s.hiddenSince) >= 350*time.Millisecond
}

func (s *sharedWindow) goneLocked() bool {
	if s.closed || !s.same() {
		return true
	}
	visible, _, _ := winVisible.Call(s.hwnd)
	return s.hiddenTooLong(visible != 0, time.Now())
}

// The normal KVM may temporarily suspend all painting. Keep checking the
// actual HWND even then, so a closed app never leaves a stale viewer.
func (s *sharedWindow) Closed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.goneLocked()
}

// A covered window can remain visible to DWM. A cloaked one may belong
// to a different virtual desktop. Fail closed if that cannot be checked.
func (t windowTarget) onDesktop() bool {
	if winDWMAttribute.Find() != nil {
		return false
	}
	var cloaked uint32
	const dwmwaCloaked = 14
	hr, _, _ := winDWMAttribute.Call(t.hwnd, dwmwaCloaked, uintptr(unsafe.Pointer(&cloaked)), unsafe.Sizeof(cloaked))
	return int32(hr) == 0 && cloaked == 0
}

func (t windowTarget) canPreview(multi bool) bool {
	if !Ready() || !t.same() || !t.permitted() || !t.visible() {
		return false
	}
	if _, ok := pointerPosition(); !ok {
		return false
	}
	return t.front() || multi && t.onDesktop()
}

func (s *sharedWindow) validClickLocked(i window.Input) bool {
	if !s.multi || s.closed || !i.Valid() || (i.Kind != "down" && i.Kind != "click") ||
		s.button != 0 || s.posted != nil && s.posted.button != 0 || s.status != "" || i.Revision != s.revision || len(s.picture.data) == 0 {
		return false
	}
	_, _, ok := atClientPoint(s.bounds, i.X, i.Y)
	return ok
}

// Called outside the desk lock. Windows can refuse a foreground request.
// Wait briefly for an asynchronous activation, never synthesizing a click
// or retrying the request. Apply revalidates identity, geometry, hit test
// and ownership again after the caller reacquires its own session lock.
func (s *sharedWindow) PrepareClick(i window.Input) error {
	s.mu.Lock()
	valid := s.validClickLocked(i) && s.refreshLocked() == nil && s.validClickLocked(i)
	directed := s.directed
	conflict := s.localConflictLocked()
	s.mu.Unlock()
	if !valid {
		return errClickChanged
	}
	if conflict {
		return errors.New("请松开 Windows 上的按键，再点击要操作的位置")
	}
	if directed {
		// Apply chooses the route after checking the latest hit. Do not
		// raise a window or steal focus from a local Windows user.
		return nil
	}
	if !s.front() {
		if !s.canPreview(true) {
			return errNeedForeground
		}
		if ok, _, _ := winActivate.Call(s.hwnd); ok == 0 {
			return errNeedForeground
		}
	}
	deadline := time.Now().Add(100 * time.Millisecond)
	for {
		s.mu.Lock()
		valid = s.validClickLocked(i)
		s.mu.Unlock()
		if !valid || !Ready() || !s.same() {
			return errClickChanged
		}
		if s.front() {
			g, ok := s.threadInfo()
			if ok && g.active == s.hwnd {
				return nil
			}
		}
		if time.Now().After(deadline) {
			return errNeedForeground
		}
		time.Sleep(4 * time.Millisecond)
	}
}
