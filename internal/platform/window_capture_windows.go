package platform

import (
	"errors"
	"runtime"
	"slices"
	"sync"
	"time"
	"unsafe"

	"omnikvm/internal/window"
)

var (
	gdi         = systemLibrary("gdi32.dll")
	makeDC      = gdi.NewProc("CreateCompatibleDC")
	makeDIB     = gdi.NewProc("CreateDIBSection")
	pickDIB     = gdi.NewProc("SelectObject")
	dropDIB     = gdi.NewProc("DeleteObject")
	dropDC      = gdi.NewProc("DeleteDC")
	flushDIB    = gdi.NewProc("GdiFlush")
	printWindow = user32.NewProc("PrintWindow")

	// PrintWindow is synchronous and can hang in third-party code. Allow
	// a second independent target to progress, capping native DIBs at
	// 2 x 64 MiB across all windows and reconnects. A blocked slot stays
	// charged until that specific call relinquishes its own DC and bitmap.
	printSlot       = make(chan struct{}, 2)
	errCannotRender = errors.New("此窗口无法显示，请还原窗口或尝试普通桌面应用")
)

type dibHeader struct {
	size                   uint32
	width, height          int32
	planes, bits           uint16
	compression, imageSize uint32
	xRes, yRes             int32
	used, important        uint32
}

// Only deselected, cleared bitmaps are cached. A DC belongs to the thread
// that created it and is never reused. A slot acquired before render owns
// exactly one bitmap until PrintWindow returns, even if Capture times out.
type captureBitmap struct {
	bmp       uintptr
	pixels    []byte
	width     int
	idleSince time.Time
}

const (
	bitmapTTL     = time.Second
	maxBlankPause = 8 * time.Second
)

var spareBitmaps struct {
	sync.Mutex
	idle    []captureBitmap
	reaping bool
}

func takeBitmap(dc uintptr, w, h int) captureBitmap {
	spareBitmaps.Lock()
	if len(spareBitmaps.idle) > 0 {
		// Prefer an exact match. Otherwise discard the oldest idle DIB
		// before allocating its replacement to preserve the memory cap.
		index := 0
		for i, b := range spareBitmaps.idle {
			if b.width == w && len(b.pixels) == 4*w*h {
				index = i
				break
			}
		}
		b := spareBitmaps.idle[index]
		spareBitmaps.idle = slices.Delete(spareBitmaps.idle, index, index+1)
		spareBitmaps.Unlock()
		if b.width == w && len(b.pixels) == 4*w*h {
			return b
		}
		dropDIB.Call(b.bmp)
	} else {
		spareBitmaps.Unlock()
	}
	header := dibHeader{width: int32(w), height: -int32(h), planes: 1, bits: 32}
	header.size = uint32(unsafe.Sizeof(header))
	var ptr unsafe.Pointer
	bmp, _, _ := makeDIB.Call(dc, uintptr(unsafe.Pointer(&header)), 0, uintptr(unsafe.Pointer(&ptr)), 0, 0)
	if bmp == 0 {
		return captureBitmap{}
	}
	if ptr == nil {
		dropDIB.Call(bmp)
		return captureBitmap{}
	}
	buf := unsafe.Slice((*byte)(ptr), 4*w*h)
	clear(buf)
	return captureBitmap{bmp: bmp, pixels: buf, width: w}
}

func (b captureBitmap) recycle() {
	// Some apps leave parts of the bitmap unpainted. Erase this window's
	// pixels before allowing another target to acquire the same storage.
	clear(b.pixels)
	spareBitmaps.Lock()
	defer spareBitmaps.Unlock()
	b.idleSince = time.Now()
	spareBitmaps.idle = append(spareBitmaps.idle, b)
	if !spareBitmaps.reaping {
		spareBitmaps.reaping = true
		time.AfterFunc(bitmapTTL, reapBitmaps)
	}
}

func reapBitmaps() {
	spareBitmaps.Lock()
	defer spareBitmaps.Unlock()
	for len(spareBitmaps.idle) > 0 {
		b := spareBitmaps.idle[0]
		if delay := bitmapTTL - time.Since(b.idleSince); delay > 0 {
			time.AfterFunc(delay, reapBitmaps)
			return
		}
		dropDIB.Call(b.bmp)
		spareBitmaps.idle = slices.Delete(spareBitmaps.idle, 0, 1)
	}
	spareBitmaps.reaping = false
}

func (s *sharedWindow) Capture(lossless bool) (window.Frame, error) {
	s.restoreOnce.Do(s.restore)
	s.mu.Lock()
	if err := s.refreshLocked(); err != nil {
		s.mu.Unlock()
		return window.Frame{}, err
	}
	if !s.blankSince.IsZero() && time.Since(s.blankSince) >= maxBlankPause {
		s.closeLocked()
		s.mu.Unlock()
		return window.Frame{}, errCannotRender
	}
	f := window.Frame{Status: s.status, Revision: s.revision}
	width, height := int(s.bounds.right-s.bounds.left), int(s.bounds.bottom-s.bounds.top)
	previous := s.picture
	profile := s.profile
	var worker *gameWorker
	if f.Status == "" && profile.Mode == window.Smooth && profile.Game.Valid() {
		worker = s.gameLocked()
	}
	s.mu.Unlock()
	if f.Status != "" {
		return f, nil
	}
	// Bound per-frame memory before allocating any native graphics objects.
	if width < 1 || height < 1 || width > 16384 || height > 16384 || width*height > 16777216 {
		return window.Frame{}, errors.New("请缩小 Windows 窗口后再共享")
	}
	out := make(chan picture, 1)
	if worker != nil {
		req := gameRequest{width, height, f.Revision, profile, out}
		select {
		case <-worker.done:
			return window.Frame{}, nil
		case worker.requests <- req:
		case <-time.After(2 * time.Second):
			return window.Frame{}, errCannotRender
		}
	} else {
		select {
		case printSlot <- struct{}{}:
		case <-time.After(750 * time.Millisecond):
			// Congestion on other windows must not close this one.
			return window.Frame{Status: "Windows 正在等待其他窗口响应"}, nil
		}

		go func() {
			result := s.render(width, height, f.Revision, previous, lossless)
			<-printSlot
			out <- result
		}()
	}
	var pix picture
	select {
	case pix = <-out:
	case <-time.After(2500 * time.Millisecond):
		return window.Frame{}, errors.New("Windows 窗口未响应，已停止共享")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.refreshLocked(); err != nil {
		return window.Frame{}, err
	}
	if f.Revision != s.revision || pix.waiting {
		// Do not present a stale bitmap. With no actual pause the next
		// capture will supply the new geometry or keyboard revision.
		return window.Frame{Revision: s.revision, Status: s.status}, nil
	}
	return s.finishCaptureLocked(pix, width, height, time.Now())
}

// Called only after target identity, permissions and geometry are checked
// again. Some games switch temporarily to a solid black loading screen.
// Clear the old image and disarm input throughout that transition. Retry
// only previously visible motion-capable windows, never an initial failure.
func (s *sharedWindow) finishCaptureLocked(pix picture, width, height int, now time.Time) (window.Frame, error) {
	if !s.blankSince.IsZero() && now.Sub(s.blankSince) >= maxBlankPause {
		s.closeLocked()
		return window.Frame{}, errCannotRender
	}
	if pix.blank && (s.profile.Mode == window.Smooth || s.profile.Mode == window.Auto) && (len(s.picture.data) > 0 || !s.blankSince.IsZero()) {
		if s.blankSince.IsZero() {
			s.blankSince = now
			s.releaseLocked()
			s.hint = ""
			s.picture = picture{}
			s.revision++
		}
		return window.Frame{Status: "画面暂时不可用，输入已暂停，正在重试"}, nil
	}
	if len(pix.data) == 0 {
		if s.multi && !s.front() {
			// Some GPU-backed apps cannot paint while occluded. Keep the
			// session available for a return to the foreground.
			return window.Frame{Status: "请在 Windows 将此窗口切到前台以恢复画面"}, nil
		}
		s.closeLocked()
		return window.Frame{}, errCannotRender
	}
	s.blankSince = time.Time{}
	s.picture = pix
	f := window.Frame{Revision: s.revision, Hint: s.hint}
	f.Image, f.Width, f.Height = pix.data, width, height
	f.Motion = pix.motion
	f.StreamInfo = pix.info
	return f, nil
}

func (s *sharedWindow) render(w, h int, revision uint64, previous picture, lossless bool) picture {
	return s.withBitmap(w, h, revision, func(buf []byte) picture { return s.encodeCapture(buf, w, h, previous, lossless) })
}
func (s *sharedWindow) withBitmap(w, h int, revision uint64, consume func([]byte) picture) picture {
	// A compatible memory DC created without a source HDC is thread-owned.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	dc, _, _ := makeDC.Call(0)
	if dc == 0 {
		return picture{}
	}
	surface := takeBitmap(dc, w, h)
	if surface.bmp == 0 {
		dropDC.Call(dc)
		return picture{}
	}
	old, _, _ := pickDIB.Call(dc, surface.bmp)
	if old == 0 || old == ^uintptr(0) {
		dropDC.Call(dc)
		dropDIB.Call(surface.bmp)
		return picture{}
	}
	defer func() {
		selected, _, _ := pickDIB.Call(dc, old)
		dropDC.Call(dc)
		if selected == surface.bmp {
			surface.recycle()
		} else {
			dropDIB.Call(surface.bmp)
		}
	}()
	buf := surface.pixels
	s.mu.Lock()
	ready := !s.closed && s.revision == revision
	multi := s.multi
	s.mu.Unlock()
	if !ready || !s.canPreview(multi) {
		return picture{}
	}
	ok, _, _ := printWindow.Call(s.hwnd, dc, 1|2) // PW_CLIENTONLY | PW_RENDERFULLCONTENT
	flushDIB.Call()
	if ok == 0 || !s.canPreview(multi) {
		return picture{}
	}
	return consume(buf)
}
