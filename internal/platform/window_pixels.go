package platform

import (
	"encoding/binary"
	"image"
	"math/bits"
)

// fromBGRA converts a top-down DIB in place. The resulting image is valid
// until the capture slot is released. Width/height in the wire header and
// hit testing continue to refer to the full, unscaled Windows client area.
func fromBGRA(buf []byte, w, h, limit int) *image.RGBA {
	if w <= 0 || h <= 0 || w > 16384 || h > 16384 || limit <= 0 || w*h > 1<<24 || len(buf) < 4*w*h {
		return nil
	}
	width, height := w, h
	var rgb uint32
	const alpha uint64 = 0xff000000ff000000
	var both uint64
	if span := max(w, h); span <= limit {
		// Swap blue and red in two pixels at a time. Reversing all eight
		// bytes and rotating keeps the two pixels in their original order.
		p := buf[:4*w*h]
		for len(p) >= 8 {
			v := binary.LittleEndian.Uint64(p)
			both |= v
			binary.LittleEndian.PutUint64(p, bits.RotateLeft64(bits.ReverseBytes64(v), 32)>>8|alpha)
			p = p[8:]
		}
		if len(p) == 4 {
			v := binary.LittleEndian.Uint32(p)
			rgb |= v
			binary.LittleEndian.PutUint32(p, bits.ReverseBytes32(v)>>8|0xff000000)
		}
	} else {
		width, height = max(1, w*limit/span), max(1, h*limit/span)
		// Sample x*w/width using a single division per frame. Rounding the
		// 32.32 step up keeps exact boundaries; the accumulated error at
		// 16384 pixels stays below the smallest possible fractional step.
		step := ((uint64(w) << 32) + uint64(width-1)) / uint64(width)
		// Both samples are at or ahead of the write position.
		for y := range height {
			start := 4 * (y * h / height) * w
			src := buf[start : start+4*w]
			dst := buf[4*y*width : 4*(y+1)*width]
			var pos uint64
			for len(dst) >= 8 {
				u := binary.LittleEndian.Uint32(src[4*int(pos>>32):])
				v := binary.LittleEndian.Uint32(src[4*int((pos+step)>>32):])
				b := uint64(u) | (uint64(v) << 32)
				both |= b
				binary.LittleEndian.PutUint64(dst, bits.RotateLeft64(bits.ReverseBytes64(b), 32)>>8|alpha)
				dst = dst[8:]
				pos += step * 2
			}
			if len(dst) == 4 {
				v := binary.LittleEndian.Uint32(src[4*int(pos>>32):])
				rgb |= v
				binary.LittleEndian.PutUint32(dst, bits.ReverseBytes32(v)>>8|0xff000000)
			}
		}
	}
	// Some protected or GPU-only windows return success with no pixels.
	rgb |= uint32(both) | uint32(both>>32)
	if rgb&0x00ffffff == 0 {
		return nil
	}
	n := 4 * width * height
	return &image.RGBA{Pix: buf[:n:n], Stride: width * 4, Rect: image.Rect(0, 0, width, height)}
}
