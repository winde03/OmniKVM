package platform

import (
	"runtime"
	"sync"
)

// Convert just the selected client area to studio-range BT.709 NV12. No
// stage mutates or retains a mapped D3D surface. The 2x2 chroma samples
// average all four pixels. Rows are partitioned on chroma boundaries.
func gameNV12(dst, src []byte, w, h, dw, dh int, xs []int) bool {
	if dw < 2 || dh < 2 || dw&1 != 0 || dh&1 != 0 || dw > w || dh > h || w > 16384 || h > 16384 || w*h > 1<<24 || len(src) != w*h*4 || len(dst) != dw*dh*3/2 || len(xs) != dw {
		return false
	}
	for x := range dw {
		xs[x] = ((2*x + 1) * w / (2 * dw)) * 4
	}
	n := min(6, runtime.GOMAXPROCS(0), max(1, dw*dh/(320*180)))
	var colors [6]uint32
	var wg sync.WaitGroup
	for part := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var nonzero uint32
			for row := part * (dh / 2) / n; row < (part+1)*(dh/2)/n; row++ {
				y := row * 2
				src0 := src[(2*y+1)*h/(2*dh)*w*4:]
				src1 := src[(2*y+3)*h/(2*dh)*w*4:]
				y0, y1 := dst[y*dw:], dst[(y+1)*dw:]
				uv := dst[dw*dh+row*dw:]
				for x := 0; x < dw; x += 2 {
					i, j := xs[x], xs[x+1]
					b0, g0, r0 := int(src0[i]), int(src0[i+1]), int(src0[i+2])
					b1, g1, r1 := int(src0[j]), int(src0[j+1]), int(src0[j+2])
					b2, g2, r2 := int(src1[i]), int(src1[i+1]), int(src1[i+2])
					b3, g3, r3 := int(src1[j]), int(src1[j+1]), int(src1[j+2])
					y0[x] = byte(16 + (47*r0+157*g0+16*b0+128)/256)
					y0[x+1] = byte(16 + (47*r1+157*g1+16*b1+128)/256)
					y1[x] = byte(16 + (47*r2+157*g2+16*b2+128)/256)
					y1[x+1] = byte(16 + (47*r3+157*g3+16*b3+128)/256)
					r, g, b := r0+r1+r2+r3, g0+g1+g2+g3, b0+b1+b2+b3
					nonzero |= uint32(r | g | b)
					uv[x] = byte(128 + ((-26*r - 86*g + 112*b + 512) >> 10))
					uv[x+1] = byte(128 + ((112*r - 102*g - 10*b + 512) >> 10))
				}
			}
			colors[part] = nonzero
		}()
	}
	wg.Wait()
	return colors != [6]uint32{}
}
