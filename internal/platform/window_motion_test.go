package platform

import (
	"bytes"
	"fmt"
	"image/jpeg"
	"image/png"
	"testing"
	"time"

	"omnikvm/internal/window"
)

// The input to encodePixels is an in-place, tightly packed, top-down DIB.
// Two different patterned surfaces simulate a continuous moving scene.
func motionSurface(w, h int, offset byte) []byte {
	out := make([]byte, w*h*4)
	for y := range h {
		for x := range w {
			i := (y*w + x) * 4
			out[i] = byte(x/5+y/7+(x*y>>5)&31) + offset
			out[i+1] = byte(y/3+((x+5*y)/103&1)*120) + offset
			out[i+2] = byte(x/13+y/7+(x^y)&31) + offset
		}
	}
	return out
}

func TestCaptureMotionTransitions(t *testing.T) {
	const w, h = 960, 540
	buf := motionSurface(w, h, 0)
	scene := motionSurface(w, h, 40)
	var prev picture
	p := window.Profile{Mode: window.Auto, LongEdge: 640, Quality: 80}
	start := time.Now()
	frame := func(ms int, raw []byte, wantMotion bool) picture {
		t.Helper()
		f := encodePixels(bytes.Clone(raw), w, h, prev, true, p, start.Add(time.Duration(ms)*time.Millisecond))
		if f.motion != wantMotion {
			t.Fatalf("%d: motion=%t", ms, f.motion)
		}
		if wantMotion {
			config, err := jpeg.DecodeConfig(bytes.NewReader(f.data))
			if err != nil || config.Width != 640 || config.Height != 360 {
				t.Fatal("motion resolution", config, err)
			}
		} else {
			config, err := png.DecodeConfig(bytes.NewReader(f.data))
			if err != nil || config.Width != w || config.Height != h {
				t.Fatal("lost source detail", config, err)
			}
		}
		prev = f
		return f
	}
	frame(0, buf, false)
	buf[0] ^= 255
	frame(40, buf, false)
	mv := frame(80, scene, true)
	if &frame(400, scene, true).data[0] != &mv.data[0] {
		t.Fatal("static picture encoded again")
	}
	sharp := frame(680, scene, false)
	if &frame(710, scene, false).data[0] != &sharp.data[0] {
		t.Fatal("unnecessary re-encode")
	}
	p.Mode = window.Smooth
	frame(750, scene, true)
	p.Mode = window.Sharp
	frame(790, scene, false)
	frame(810, buf, false)
	blank := encodePixels(make([]byte, len(buf)), w, h, prev, true, p, time.Now())
	if !blank.blank || len(blank.data) > 0 {
		t.Fatal("black DIB became a valid frame")
	}
	if f := encodePixels(nil, w, h, prev, true, p, time.Now()); f.blank || len(f.data) > 0 {
		t.Fatal("invalid DIB")
	}
}

func TestCaptureMotionWireCoordinates(t *testing.T) {
	const w, h = 737, 1105
	p := window.Profile{Mode: window.Smooth, LongEdge: 640, Quality: 80}
	f := encodePixels(motionSurface(w, h, 0), w, h, picture{}, true, p, time.Now())
	var buf bytes.Buffer
	if err := window.WriteFrame(&buf, window.Frame{Image: f.data, Width: w, Height: h, Revision: 88, Motion: true}); err != nil {
		t.Fatal(err)
	}
	got, err := window.ReadFrame(&buf)
	if err != nil || got.Width != w || got.Height != h || got.Revision != 88 || got.Motion {
		t.Fatal("wire geometry or protocol changed", err)
	}
	config, err := jpeg.DecodeConfig(bytes.NewReader(got.Image))
	if err != nil || config.Width != w*640/h || config.Height != 640 {
		t.Fatal(config, err)
	}
}

// Excludes PrintWindow, network, receiver and game rendering. Includes
// hashing, scene detection, BGRA conversion, scaling and image encoding.
func BenchmarkMovingCapture(b *testing.B) {
	const w, h = 1920, 1080
	frames := [][]byte{motionSurface(w, h, 0), motionSurface(w, h, 40)}
	for _, p := range []window.Profile{{}, {Mode: window.Auto, LongEdge: 1600, Quality: 83}, {Mode: window.Smooth, LongEdge: 1280, Quality: 80}} {
		name := "legacy-png"
		if p.Mode != "" {
			name = fmt.Sprintf("%s-%d", p.Mode, p.LongEdge)
		}
		b.Run(name, func(b *testing.B) {
			var prev picture
			i, total := 0, 0
			temp := make([]byte, w*h*4)
			copy(temp, frames[1])
			prev = encodePixels(temp, w, h, prev, true, p, time.Now())
			b.ReportAllocs()
			for b.Loop() {
				copy(temp, frames[i%2])
				prev = encodePixels(temp, w, h, prev, true, p, time.Now())
				if len(prev.data) == 0 {
					b.Fatal("missing frame")
				}
				total += len(prev.data)
				i++
			}
			b.ReportMetric(float64(total)/float64(i), "bytes/frame")
		})
	}
}
