package platform

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/jpeg"
	"runtime"
	"sync"

	"omnikvm/internal/window"
)

// Across simultaneous captures, allow at most three additional encoders.
// When they are busy, other windows keep encoding on their own goroutines.
const maxJPEGWorkers = 4

var (
	motionHelpers = make(chan struct{}, min(maxJPEGWorkers, max(1, runtime.GOMAXPROCS(0)/2))-1)
	motionScratch = sync.Pool{New: func() any { return new(imageBuffer) }}
)

// encodeMotionJPEG emits an ordinary baseline JPEG. Independent stripes let
// us overlap the DCT and entropy coding without a native JPEG dependency.
func encodeMotionJPEG(img *image.RGBA, quality int) []byte {
	if img == nil || img.Rect.Empty() {
		return nil
	}
	w, h := img.Rect.Dx(), img.Rect.Dy()
	if w > 8192 || h > 8192 || w*h > 1<<24 {
		return nil
	}
	workers := 1
	limit := min(maxJPEGWorkers, runtime.GOMAXPROCS(0)/2, (w*h)/(128<<10), (h+15)/16)
acquire:
	for workers < limit {
		select {
		case motionHelpers <- struct{}{}:
			workers++
		default:
			break acquire
		}
	}
	if workers == 1 {
		return serialJPEG(img, quality)
	}
	defer func() {
		for i := 1; i < workers; i++ {
			<-motionHelpers
		}
	}()
	return stripedJPEG(img, quality, workers)
}

func serialJPEG(img *image.RGBA, quality int) []byte {
	var b imageBuffer
	if jpeg.Encode(&b, img, &jpeg.Options{Quality: quality}) != nil {
		return nil
	}
	return b.buf.Bytes()
}

func stripedJPEG(img *image.RGBA, quality, workers int) []byte {
	// Go encodes RGB as 4:2:0 with one MCU spanning 16 x 16 pixels.
	// Only the final stripe may end inside an MCU row.
	w, h := img.Rect.Dx(), img.Rect.Dy()
	rows := ((h+15)/16 + workers - 1) / workers
	interval := rows * ((w + 15) / 16)
	if interval > 65535 {
		return serialJPEG(img, quality)
	}
	dy := rows * 16
	n := (h + dy - 1) / dy
	var scratch [maxJPEGWorkers]*imageBuffer
	var parts [maxJPEGWorkers][]byte
	encode := func(i int) {
		band := img.Rect
		band.Min.Y += i * dy
		band.Max.Y = min(band.Max.Y, band.Min.Y+dy)
		b := motionScratch.Get().(*imageBuffer)
		scratch[i] = b
		if jpeg.Encode(b, img.SubImage(band), &jpeg.Options{Quality: quality}) == nil {
			parts[i] = b.buf.Bytes()
		}
	}
	var wg sync.WaitGroup
	for i := 1; i < n; i++ {
		wg.Go(func() { encode(i) })
	}
	encode(0)
	wg.Wait()
	defer func() {
		for _, b := range scratch[:n] {
			if b.buf.Cap() <= 512<<10 {
				b.buf.Reset()
				motionScratch.Put(b)
			}
		}
	}()
	// Each stripe's bitstream ends on a byte boundary and starts with
	// zero DC predictors. Tell the decoder to restart at those boundaries.
	for _, part := range parts[:n] {
		if part == nil {
			return nil
		}
	}
	height, sos, scan := jpeg420Offsets(parts[0])
	if scan == 0 {
		return serialJPEG(img, quality)
	}
	size := scan + 6 + 2*n // DRI plus n-1 restart markers and EOI
	for _, p := range parts[:n] {
		// Never splice mismatched quantization, sampling or Huffman tables.
		// A changed Go encoder format simply selects the serial path.
		if len(p) <= scan+2 || !bytes.Equal(p[:height], parts[0][:height]) ||
			!bytes.Equal(p[height+2:scan], parts[0][height+2:scan]) || !bytes.HasSuffix(p, []byte{0xff, 0xd9}) {
			return serialJPEG(img, quality)
		}
		size += len(p) - scan - 2
		if size > window.MaxFrame {
			return nil
		}
	}
	out := make([]byte, 0, size)
	out = append(out, parts[0][:sos]...)
	binary.BigEndian.PutUint16(out[height:], uint16(h))
	out = append(out, 0xff, 0xdd, 0, 4, byte(interval>>8), byte(interval))
	out = append(out, parts[0][sos:scan]...)
	for i, p := range parts[:n] {
		if i > 0 {
			out = append(out, 0xff, 0xd0+byte(i-1))
		}
		out = append(out, p[scan:len(p)-2]...)
	}
	return append(out, 0xff, 0xd9)
}

// Inspect only locally generated headers. Segment lengths, not a byte
// search, distinguish markers from table contents.
func jpeg420Offsets(data []byte) (height, sos, scan int) {
	if !bytes.HasPrefix(data, []byte{0xff, 0xd8}) {
		return 0, 0, 0
	}
	for i := 2; i+4 <= len(data) && data[i] == 0xff; {
		length := int(binary.BigEndian.Uint16(data[i+2:]))
		end := i + 2 + length
		if length < 2 || end > len(data) {
			break
		}
		switch data[i+1] {
		case 0xdb, 0xc4: // DQT, DHT
		case 0xc0: // SOF0, 8-bit YCbCr, 4:2:0
			if length != 17 || data[i+4] != 8 || height != 0 ||
				!bytes.Equal(data[i+9:end], []byte{3, 1, 0x22, 0, 2, 0x11, 1, 3, 0x11, 1}) {
				return 0, 0, 0
			}
			height = i + 5
		case 0xda: // SOS
			if height == 0 || length != 12 || data[i+4] != 3 {
				return 0, 0, 0
			}
			return height, i, end
		default:
			return 0, 0, 0
		}
		i = end
	}
	return 0, 0, 0
}
