package platform

import (
	"hash/maphash"
	"time"

	"omnikvm/internal/window"
)

var frameSeed = maphash.MakeSeed()

// Keep a small, regular RGB sample of the last distinct frame. Ignore alpha
// (not guaranteed to be initialized by Windows) and minor color fluctuations.
const sampleCols, sampleRows = 48, 27

type sceneSample [sampleCols * sampleRows][3]byte

type picture struct {
	info              window.StreamInfo
	waiting           bool
	blank             bool // all-black capture: no usable pixels, never an input target
	hash              uint64
	data              []byte
	mode              window.Mode
	motion            bool
	sample            *sceneSample
	changed, animated time.Time
}

func sampleScene(buf []byte, w, h int, prev *sceneSample) (*sceneSample, int) {
	s := new(sceneSample)
	n := 0
	for y := 0; y < sampleRows; y++ {
		row := ((2*y + 1) * h / (2 * sampleRows)) * w
		for x := 0; x < sampleCols; x++ {
			off := (row + (2*x+1)*w/(2*sampleCols)) * 4
			i := y*sampleCols + x
			v := [3]byte{buf[off], buf[off+1], buf[off+2]}
			s[i] = v
			if prev != nil {
				p := prev[i]
				for c := range v {
					if delta := int(v[c]) - int(p[c]); delta > 10 || delta < -10 {
						n++
						break
					}
				}
			}
		}
	}
	return s, n
}

const settleTime = 550 * time.Millisecond

// Auto changes format only while a substantial part of the scene is moving.
// When motion ends, refresh even an unchanged frame once in full quality.
// Neither mouse coordinates nor input focus depend on the encoded dimensions.
func encodePixels(buf []byte, w, h int, prev picture, lossless bool, p window.Profile, now time.Time) picture {
	if w < 1 || h < 1 || w > 16384 || h > 16384 || w*h > 1<<24 || len(buf) != 4*w*h {
		return picture{}
	}
	hash := maphash.Bytes(frameSeed, buf)
	same := len(prev.data) > 0 && hash == prev.hash && p.Mode == prev.mode
	settled := now.Sub(prev.animated) >= settleTime
	if same && !(p.Mode == window.Auto && prev.motion && settled) {
		return prev
	}
	out := picture{hash: hash, mode: p.Mode, changed: now, motion: p.Mode == window.Smooth}
	if p.Mode == window.Auto {
		sample, changes := sampleScene(buf, w, h, prev.sample)
		out.sample = sample
		out.animated = prev.animated
		if !same && prev.sample != nil && (changes >= len(sample)/8 ||
			changes >= len(sample)/40 && now.Sub(prev.changed) < 250*time.Millisecond) {
			out.animated = now
		}
		out.motion = !out.animated.IsZero() && now.Sub(out.animated) < settleTime
	}
	limit := 4096
	if lossless {
		limit = 8192
	}
	if out.motion {
		limit = min(1920, max(640, p.LongEdge))
	}
	img := fromBGRA(buf, w, h, limit)
	if img == nil {
		return picture{blank: true}
	}
	if out.motion {
		out.data = encodeMotionJPEG(img, min(90, max(55, p.Quality)))
	} else {
		out.data = encodeWindowImage(img, lossless)
	}
	return out
}
