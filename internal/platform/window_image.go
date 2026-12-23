package platform

import (
	"bytes"
	"image"
	"image/jpeg"
	"image/png"
	"io"

	"omnikvm/internal/window"
)

// Abort the encoder as soon as the network frame budget is exhausted.
// In particular, do not allocate an unbounded PNG for a large photograph.
type imageBuffer struct{ buf bytes.Buffer }

func (b *imageBuffer) Write(p []byte) (int, error) {
	if len(p) > window.MaxFrame-b.buf.Len() {
		return 0, io.ErrShortWrite
	}
	return b.buf.Write(p)
}

// Preserve sharp text, one-pixel strokes and colored edges on current Macs.
// Retain JPEG for older peers and photographic frames too large for PNG.
func encodeWindowImage(img *image.RGBA, lossless bool) []byte {
	var b imageBuffer
	if lossless {
		encoder := png.Encoder{CompressionLevel: png.BestSpeed}
		if encoder.Encode(&b, img) == nil && b.buf.Len() <= window.MaxFrame {
			return b.buf.Bytes()
		}
	}
	for _, quality := range []int{96, 88, 76, 64} {
		b.buf.Reset()
		if jpeg.Encode(&b, img, &jpeg.Options{Quality: quality}) == nil && b.buf.Len() <= window.MaxFrame {
			return b.buf.Bytes()
		}
	}
	return nil
}
