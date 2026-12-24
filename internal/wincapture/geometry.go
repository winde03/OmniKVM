// Package wincapture captures the client area of one locally selected HWND.
// It has no path to capture a monitor or the desktop.
package wincapture

import "errors"

var (
	errSize    = errors.New("窗口尺寸超出采集范围")
	errBounds  = errors.New("无法确认窗口客户区")
	errSurface = errors.New("窗口采集纹理无效")
)

// These layouts are shared with SizeInt32, RECT, D3D11_BOX and
// D3D11_TEXTURE2D_DESC. Windows amd64 passes SizeInt32 by value.
type size struct{ w, h int32 }
type rect struct{ left, top, right, bottom int32 }
type box struct{ left, top, front, right, bottom, back uint32 }
type textureDesc struct {
	width, height, mips, array, format       uint32
	samples, quality, usage, bind, cpu, misc uint32
}

const bgra8 = 87 // DXGI_FORMAT_B8G8R8A8_UNORM

func (s size) valid() bool {
	return s.w > 0 && s.h > 0 && s.w <= 16384 && s.h <= 16384 && int64(s.w)*int64(s.h) <= 1<<24
}
func (s size) packed() uintptr { return uintptr(uint32(s.w)) | uintptr(uint32(s.h))<<32 }

// Resolve in physical pixels, including monitors to the left of the origin.
// GetWindowRect may also count invisible resizing borders. Only use a
// rectangle if its dimensions match the actual WGC frame exactly.
func crop(content, client size, x, y int32, outer rect) (box, bool) {
	if !content.valid() || !client.valid() ||
		int64(outer.right)-int64(outer.left) != int64(content.w) ||
		int64(outer.bottom)-int64(outer.top) != int64(content.h) {
		return box{}, false
	}
	l, t := int64(x)-int64(outer.left), int64(y)-int64(outer.top)
	r, b := l+int64(client.w), t+int64(client.h)
	if l < 0 || t < 0 || r > int64(content.w) || b > int64(content.h) {
		return box{}, false
	}
	return box{left: uint32(l), top: uint32(t), right: uint32(r), bottom: uint32(b), back: 1}, true
}

// CopySubresourceRegion doesn't return an HRESULT. Check the actual GPU
// resource, not just the producer's reported content size, before calling it.
func (d textureDesc) canCopy(b box, client size) bool {
	return client.valid() && d.format == bgra8 && d.samples == 1 && d.quality == 0 &&
		d.array == 1 && d.mips == 1 && b.front == 0 && b.back == 1 &&
		b.right > b.left && b.bottom > b.top && b.right <= d.width && b.bottom <= d.height &&
		b.right-b.left == uint32(client.w) && b.bottom-b.top == uint32(client.h)
}

// Never expose row padding or read trailing padding on the last row.
func mappedBytes(s size, pitch uint32) int {
	if !s.valid() || pitch < uint32(s.w)*4 || pitch > 1<<20 {
		return 0
	}
	return int(pitch)*(int(s.h)-1) + int(s.w)*4
}

func compactRows(src []byte, s size, pitch uint32, scratch *[]byte) []byte {
	n := mappedBytes(s, pitch)
	if n == 0 || n > len(src) {
		return nil
	}
	step, row := int(pitch), int(s.w)*4
	if step == row {
		return src[:n:n]
	}
	need := row * int(s.h)
	if cap(*scratch) < need {
		*scratch = make([]byte, need)
	}
	dst := (*scratch)[:need:need]
	for y := 0; y < int(s.h); y++ {
		copy(dst[y*row:(y+1)*row], src[y*step:y*step+row])
	}
	return dst
}
