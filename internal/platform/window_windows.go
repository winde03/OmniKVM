// The window remains on the Windows desktop. Only a local title-bar drag or
// explicit point-and-share gesture may create a source. The peer never supplies
// a PID, window handle or screen capture rectangle.
package platform

import (
	"errors"
	"os"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"omnikvm/internal/window"
)

var (
	winAtPoint    = user32.NewProc("WindowFromPoint")
	winAncestor   = user32.NewProc("GetAncestor")
	winForeground = user32.NewProc("GetForegroundWindow")
	winThread     = user32.NewProc("GetWindowThreadProcessId")
	winInfo       = user32.NewProc("GetGUIThreadInfo")
	winIsChild    = user32.NewProc("IsChild")
	winRect       = user32.NewProc("GetWindowRect")
	winClient     = user32.NewProc("GetClientRect")
	winToScreen   = user32.NewProc("ClientToScreen")
	winExStyle    = user32.NewProc("GetWindowLongPtrW")
	winVisible    = user32.NewProc("IsWindowVisible")
	winEnabled    = user32.NewProc("IsWindowEnabled")
	winMinimized  = user32.NewProc("IsIconic")
	winMaximized  = user32.NewProc("IsZoomed")
	winClass      = user32.NewProc("GetClassNameW")
	winTitle      = user32.NewProc("GetWindowTextW")
	winAffinity   = user32.NewProc("GetWindowDisplayAffinity")
	winSendTimed  = user32.NewProc("SendMessageTimeoutW")
)

type guiThreadInfo struct {
	size, flags                                        uint32
	active, focus, capture, menuOwner, moveSize, caret uintptr
	caretRect                                          rect
}

type windowTarget struct {
	hwnd, tid uintptr
	pid       uint32
	class     string
}

// On the supported 64-bit ABIs a POINT is passed by value in a single register.
// Preserve the sign of each coordinate independently on offset monitors.
func packedPoint(x, y int) uintptr {
	return uintptr(uint32(x)) | uintptr(uint32(y))<<32
}

func rootAt(x, y int) uintptr {
	h, _, _ := winAtPoint.Call(packedPoint(x, y))
	return rootOf(h)
}

func rootOf(h uintptr) uintptr {
	if h == 0 {
		return 0
	}
	root, _, _ := winAncestor.Call(h, 2) // GA_ROOT, never GA_ROOTOWNER
	return root
}

func classOf(h uintptr) string {
	var b [256]uint16
	winClass.Call(h, uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)))
	return syscall.UTF16ToString(b[:])
}

func targetAt(x, y int) (windowTarget, bool) {
	if !Ready() {
		return windowTarget{}, false
	}
	if _, ok := pointerPosition(); !ok {
		return windowTarget{}, false
	}
	h := rootAt(x, y)
	if h == 0 || h == owner.Load() {
		return windowTarget{}, false
	}
	t := windowTarget{hwnd: h}
	t.tid, _, _ = winThread.Call(h, uintptr(unsafe.Pointer(&t.pid)))
	if t.tid == 0 || t.pid == 0 || t.pid == uint32(os.Getpid()) {
		return windowTarget{}, false
	}
	ex, _, _ := winExStyle.Call(h, ^uintptr(19)) // GWL_EXSTYLE
	if ex&(0x80|0x08000000) != 0 {               // TOOLWINDOW or NOACTIVATE
		return windowTarget{}, false
	}
	t.class = classOf(h)
	switch t.class {
	case "", "Progman", "WorkerW", "Shell_TrayWnd", "Shell_SecondaryTrayWnd", "#32768", "#32769", "tooltips_class32", "Windows.UI.Core.CoreWindow", "Ghost":
		return windowTarget{}, false
	}
	return t, t.visible() && t.permitted()
}

func (t windowTarget) same() bool {
	var pid uint32
	tid, _, _ := winThread.Call(t.hwnd, uintptr(unsafe.Pointer(&pid)))
	return t.tid == tid && t.pid == pid && t.class == classOf(t.hwnd)
}

func (t windowTarget) visible() bool {
	visible, _, _ := winVisible.Call(t.hwnd)
	minimized, _, _ := winMinimized.Call(t.hwnd)
	enabled, _, _ := winEnabled.Call(t.hwnd)
	return visible != 0 && minimized == 0 && enabled != 0
}

func (t windowTarget) permitted() bool {
	var affinity uint32
	// The query isn't supported for all windows. Respect any protection it
	// reports, and never fall back to reading the desktop if capture fails.
	if winAffinity.Find() == nil {
		// Ordinary non-layered windows may not support this query. Never
		// interpret an explicit denial as permission to share.
		if ok, _, err := winAffinity.Call(t.hwnd, uintptr(unsafe.Pointer(&affinity))); affinity != 0 || (ok == 0 && err == syscall.ERROR_ACCESS_DENIED) {
			return false
		}
	}
	return true
}

func (t windowTarget) front() bool {
	h, _, _ := winForeground.Call()
	return Ready() && h == t.hwnd
}

func (t windowTarget) threadInfo() (guiThreadInfo, bool) {
	var g guiThreadInfo
	g.size = uint32(unsafe.Sizeof(g))
	ok, _, _ := winInfo.Call(t.tid, uintptr(unsafe.Pointer(&g)))
	return g, ok != 0
}

func (t windowTarget) outer() (rect, bool) {
	var r rect
	ok, _, _ := winRect.Call(t.hwnd, uintptr(unsafe.Pointer(&r)))
	return r, ok != 0 && r.right > r.left && r.bottom > r.top
}

func (t windowTarget) client() (rect, bool) {
	var r rect
	var p point
	if ok, _, _ := winClient.Call(t.hwnd, uintptr(unsafe.Pointer(&r))); ok == 0 || r.right <= 0 || r.bottom <= 0 {
		return rect{}, false
	}
	if ok, _, _ := winToScreen.Call(t.hwnd, uintptr(unsafe.Pointer(&p))); ok == 0 {
		return rect{}, false
	}
	return rect{p.x, p.y, p.x + r.right, p.y + r.bottom}, true
}

type windowDrag struct {
	windowTarget
	start     point
	bounds    rect
	maximized bool
}

func BeginWindow(x, y int) window.Drag {
	t, ok := targetAt(x, y)
	if !ok {
		return nil
	}
	r, ok := t.outer()
	if !ok {
		return nil
	}
	zoom, _, _ := winMaximized.Call(t.hwnd)
	// No calls into the target application's window procedure on button down.
	return &windowDrag{t, point{int32(x), int32(y)}, r, zoom != 0}
}

func (d *windowDrag) moved(pos point, now rect, moving, caption bool) bool {
	dx, dy := pos.x-d.start.x, pos.y-d.start.y
	if int64(dx)*int64(dx)+int64(dy)*int64(dy) < 64 {
		return false
	}
	translated := now.left != d.bounds.left || now.top != d.bounds.top
	sameSize := now.right-now.left == d.bounds.right-d.bounds.left && now.bottom-now.top == d.bounds.bottom-d.bounds.top
	// A move/size loop alone also fires while resizing. A real translation
	// of the same rectangle distinguishes a move, including custom captions.
	// Dragging from maximized can restore the original (smaller) bounds.
	if translated && (sameSize || d.maximized) {
		if moving || caption {
			return true
		}
		// Some custom chrome moves without entering the system move loop. The
		// same grab point must still be under the pointer after the move.
		deltaX, deltaY := now.left-d.bounds.left-dx, now.top-d.bounds.top-dy
		return sameSize && deltaX >= -3 && deltaX <= 3 && deltaY >= -3 && deltaY <= 3
	}
	// With "show window contents while dragging" off, the actual bounds
	// don't change until mouse-up. Require a positive title-bar hit too.
	return moving && caption && now == d.bounds
}

func (d *windowDrag) Drop(x, y int) window.Source {
	if !d.front() || !d.same() || !d.visible() || !d.permitted() {
		return nil
	}
	g, ok := d.threadInfo()
	if !ok {
		return nil
	}
	now, ok := d.outer()
	if !ok {
		return nil
	}
	moving := g.flags&2 != 0 && g.moveSize == d.hwnd // GUI_INMOVESIZE
	var result uintptr
	if !moving || now == d.bounds {
		// Only query on an actual edge drop, never on routine clicks. Never
		// wait for an unresponsive application's hit test.
		hx, hy := d.start.x+now.left-d.bounds.left, d.start.y+now.top-d.bounds.top
		if hx >= -32768 && hx <= 32767 && hy >= -32768 && hy <= 32767 {
			lp := uintptr(uint16(hx)) | uintptr(uint16(hy))<<16
			winSendTimed.Call(d.hwnd, 0x84, 0, lp, 0x23, 8, uintptr(unsafe.Pointer(&result))) // WM_NCHITTEST
		}
	}
	if !d.moved(point{int32(x), int32(y)}, now, moving, result == 2) { // HTCAPTION
		return nil
	}
	return &sharedWindow{windowTarget: d.windowTarget, original: d.bounds}
}

// Explicit fallback for apps without a standard Windows caption.
func WindowAt(x, y int) window.Source {
	t, ok := targetAt(x, y)
	if !ok || !t.front() {
		return nil
	}
	return &sharedWindow{windowTarget: t}
}

type sharedWindow struct {
	worker  *gameWorker
	picture picture
	profile window.Profile
	windowTarget
	original    rect
	restoreOnce sync.Once

	mu              sync.Mutex // never held across PrintWindow or image encoding
	closed, armed   bool
	multi, directed bool
	posted          *postedControl
	hiddenSince     time.Time
	blankSince      time.Time
	focus           controlFocus
	keys            gameKeyboard
	button          int // 0 = no drag, otherwise Code + 1
	mods            int
	revision        uint64
	bounds          rect
	status, hint    string
}

func (s *sharedWindow) Title() string {
	var b [192]uint16
	s.mu.Lock()
	multi := s.multi
	s.mu.Unlock()
	if s.canPreview(multi) {
		winTitle.Call(s.hwnd, uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)))
	}
	if b[0] == 0 {
		return "Windows 窗口"
	}
	return syscall.UTF16ToString(b[:])
}

// The real mouse-up must finish first. Moving a title bar to a lower edge
// would otherwise leave the client area off-screen and impossible to click.
func (s *sharedWindow) restore() {
	if s.original == (rect{}) {
		return
	}
	for i := 0; i < 32; i++ {
		time.Sleep(8 * time.Millisecond)
		g, ok := s.threadInfo()
		if !ok || !s.front() || !s.same() || !s.visible() {
			return
		}
		if g.flags&2 != 0 || mouseButtonDown() {
			continue
		}
		s.mu.Lock()
		if !s.closed && s.front() && s.same() {
			r := s.original
			// SWP_NOZORDER | NOACTIVATE | NOOWNERZORDER | ASYNCWINDOWPOS
			setWindowPos.Call(s.hwnd, 0, uintptr(r.left), uintptr(r.top), uintptr(r.right-r.left), uintptr(r.bottom-r.top), 0x4214)
		}
		s.mu.Unlock()
		time.Sleep(24 * time.Millisecond)
		return
	}
}

var errWindowGone = errors.New("Windows 窗口已关闭")

func (s *sharedWindow) closeLocked() {
	s.stopGameLocked()
	s.closed = true
	s.picture = picture{}
	s.releaseLocked()
}
func (s *sharedWindow) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closeLocked()
}

func (s *sharedWindow) updateLocked(r rect, status string) {
	if s.revision == 0 || s.bounds != r || s.status != status {
		s.releaseLocked()
		s.stopGameLocked()
		s.bounds, s.status, s.hint = r, status, ""
		if status != "" {
			// A minimized or otherwise paused window cannot produce frames.
			// Time spent paused must not count as a continuous black image.
			s.blankSince = time.Time{}
		}
		s.revision++
		s.picture = picture{}
	}
}

// Revalidate on every event, and both before and after rendering. A previously
// accepted revision must not become usable again after returning from a pause.
func (s *sharedWindow) refreshLocked() error {
	if s.goneLocked() {
		s.closeLocked()
		return errWindowGone
	}
	if !s.permitted() {
		s.closeLocked()
		return errors.New("此窗口禁止共享")
	}
	front := s.front()
	if !Ready() || !s.visible() || !front && (!s.multi || !s.onDesktop()) {
		s.updateLocked(rect{}, "请在 Windows 还原此窗口或处理弹窗")
		return nil
	}
	if _, ok := pointerPosition(); !ok {
		s.updateLocked(rect{}, "Windows 桌面暂不可用")
		return nil
	}
	// A physical gesture never turns into a posted one on focus loss.
	if s.posted == nil && (s.armed || s.button != 0) &&
		(!front || s.keys.pressed() && rootAt(s.focus.x, s.focus.y) != s.hwnd) {
		s.releaseLocked()
		s.revision++
	}
	g, ok := s.threadInfo()
	if !ok {
		s.updateLocked(rect{}, "Windows 窗口暂不可用")
		return nil
	}
	if s.posted != nil && !s.postedMatches(front, g) {
		s.releaseLocked()
		s.revision++
		s.hint = "输入焦点已变化，请重新点击目标位置"
	}
	// An inactive sibling can share this thread. Its active menu or
	// mouse capture should not blank every other preview.
	if !front && g.active != s.hwnd {
		g = guiThreadInfo{}
	}
	if g.flags&(4|8|16) != 0 {
		s.updateLocked(rect{}, "独立菜单在原电脑显示，请移回 Windows 按 Esc 关闭菜单")
		return nil
	}
	if g.flags&2 != 0 || (g.capture != 0 && rootOf(g.capture) != s.hwnd) {
		s.updateLocked(rect{}, "请先在 Windows 完成拖动或处理弹窗")
		return nil
	}
	if s.posted == nil && s.armed && !s.controlMatches(g, false) {
		// The same foreground application is still shareable, but
		// input must not follow an unrelated focus change.
		s.releaseLocked()
		s.revision++
		s.hint = "输入焦点已变化，请重新点击目标位置"
	}
	r, ok := s.client()
	if !ok {
		s.updateLocked(rect{}, "Windows 窗口暂不可用")
		return nil
	}
	s.updateLocked(r, "")
	return nil
}
