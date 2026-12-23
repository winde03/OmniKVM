package platform

import (
	"errors"
	"hash/maphash"
	"image"
	"runtime"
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
	frameSeed       = maphash.MakeSeed()
)

type dibHeader struct {
	size                   uint32
	width, height          int32
	planes, bits           uint16
	compression, imageSize uint32
	xRes, yRes             int32
	used, important        uint32
}

type picture struct {
	hash uint64
	data []byte
}

func (s *sharedWindow) Capture(lossless bool) (window.Frame, error) {
	s.restoreOnce.Do(s.restore)
	s.mu.Lock()
	if err := s.refreshLocked(); err != nil {
		s.mu.Unlock()
		return window.Frame{}, err
	}
	f := window.Frame{Status: s.status, Revision: s.revision}
	width, height := int(s.bounds.right-s.bounds.left), int(s.bounds.bottom-s.bounds.top)
	previous := s.picture
	s.mu.Unlock()
	if f.Status != "" {
		return f, nil
	}
	// Bound per-frame memory before allocating any native graphics objects.
	if width < 1 || height < 1 || width > 16384 || height > 16384 || width*height > 16777216 {
		return window.Frame{}, errors.New("请缩小 Windows 窗口后再共享")
	}
	select {
	case printSlot <- struct{}{}:
	case <-time.After(750 * time.Millisecond):
		// Congestion on other windows must not close this one.
		return window.Frame{Status: "Windows 正在等待其他窗口响应"}, nil
	}
	out := make(chan picture, 1)
	go func() {
		result := s.render(width, height, f.Revision, previous, lossless)
		<-printSlot
		out <- result
	}()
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
	if f.Revision != s.revision {
		// Do not present a stale bitmap. With no actual pause the next
		// capture will supply the new geometry or keyboard revision.
		return window.Frame{Revision: s.revision, Status: s.status}, nil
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
	s.picture = pix
	f.Hint = s.hint
	f.Image, f.Width, f.Height = pix.data, width, height
	return f, nil
}

func (s *sharedWindow) render(w, h int, revision uint64, previous picture, lossless bool) picture {
	// A compatible memory DC created without a source HDC is thread-owned.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	dc, _, _ := makeDC.Call(0)
	if dc == 0 {
		return picture{}
	}
	defer dropDC.Call(dc)
	header := dibHeader{width: int32(w), height: -int32(h), planes: 1, bits: 32} // top down, BGRA
	header.size = uint32(unsafe.Sizeof(header))
	var ptr unsafe.Pointer
	bmp, _, _ := makeDIB.Call(dc, uintptr(unsafe.Pointer(&header)), 0, uintptr(unsafe.Pointer(&ptr)), 0, 0)
	if bmp == 0 {
		return picture{}
	}
	defer dropDIB.Call(bmp)
	old, _, _ := pickDIB.Call(dc, bmp)
	if old == 0 || old == ^uintptr(0) || ptr == nil {
		return picture{}
	}
	defer pickDIB.Call(dc, old)
	buf := unsafe.Slice((*byte)(ptr), 4*w*h)
	clear(buf)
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
	hash := maphash.Bytes(frameSeed, buf)
	if previous.data != nil && hash == previous.hash {
		return previous
	}
	// Convert in place. Scaling only reads pixels ahead of the output
	// cursor. Clicks always use the original, unscaled client coordinates.
	limit := 4096
	if lossless {
		limit = 8192
	}
	img := fromBGRA(buf, w, h, limit)
	if img == nil {
		return picture{}
	}
	return picture{hash: hash, data: encodeWindowImage(img, lossless)}
}

func fromBGRA(buf []byte, w, h, limit int) *image.RGBA {
	width, height := w, h
	if span := max(w, h); span > limit {
		width, height = max(1, w*limit/span), max(1, h*limit/span)
	}
	nonBlack := false
	for y := 0; y < height; y++ {
		row := y * h / height * w
		for x := 0; x < width; x++ {
			src := 4 * (row + x*w/width)
			dst := 4 * (y*width + x)
			b, g, r := buf[src], buf[src+1], buf[src+2]
			nonBlack = nonBlack || b|g|r != 0
			buf[dst], buf[dst+1], buf[dst+2], buf[dst+3] = r, g, b, 255
		}
	}
	// Some GPU-only or protected windows return success with empty pixels.
	if !nonBlack {
		return nil
	}
	return &image.RGBA{Pix: buf[:4*width*height], Stride: width * 4, Rect: image.Rect(0, 0, width, height)}
}
