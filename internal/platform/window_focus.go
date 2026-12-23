package platform

import "time"

// A click reaches the remote UI thread asynchronously. Remember the child
// under mouse-down; never bind the previous edit control just because it
// still has keyboard focus when SendInput returns.
type controlFocus struct {
	hit, pinned   uintptr
	x, y          int // original screen-space click, never the current hover
	navigateUntil time.Time
}

func (c *controlFocus) observe(child uintptr, related, typing bool, now time.Time) bool {
	if c.pinned == 0 {
		if c.hit == 0 || child == 0 || (child != c.hit && !related) {
			// A button or static label may not take focus. It remains usable
			// with the mouse, but can't grant access to an unrelated editor.
			return !typing
		}
		c.pinned, c.hit = child, 0
	} else if child != c.pinned {
		if !now.Before(c.navigateUntil) {
			return false
		}
		if child == 0 {
			return !typing
		}
		c.pinned, c.navigateUntil = child, time.Time{}
	}
	if typing {
		c.navigateUntil = time.Time{}
	}
	return true
}

// Some desktop web views expose a separate accessibility HWND for the
// rendered document. The mouse can hit that surface while the top-level
// window retains keyboard focus, or vice versa. A common parent or PID
// alone must never authorize typing in an unrelated editor.
func (c *controlFocus) rendererChild(root, focus uintptr) uintptr {
	switch {
	case c.hit == 0 || focus == 0 || root == 0 || c.hit == focus:
		return 0
	case c.hit == root:
		return focus
	case focus == root:
		return c.hit
	}
	return 0
}

func (c *controlFocus) onRenderer(class string, sameOwner bool, left, top, right, bottom int) bool {
	return sameOwner && class == "Chrome_RenderWidgetHostHWND" &&
		c.x >= left && c.y >= top && c.x < right && c.y < bottom
}
