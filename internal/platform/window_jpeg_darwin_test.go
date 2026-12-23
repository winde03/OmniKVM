package platform

import (
	"bytes"
	"image"
	"image/draw"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Use the macOS image pipeline in addition to Go's decoder. Decode to
// actual pixels so a valid SOF header alone cannot make the test pass.
func TestMotionJPEGMacDecode(t *testing.T) {
	if testing.Short() {
		t.Skip("macOS image conversion")
	}
	dir := t.TempDir()
	img := motionFixture(1283, 723)
	decode := func(data []byte) []byte {
		in, out := filepath.Join(dir, "source.jpg"), filepath.Join(dir, "decoded.png")
		if err := os.WriteFile(in, data, 0600); err != nil {
			t.Fatal(err)
		}
		if res, err := exec.Command("/usr/bin/sips", "-s", "format", "png", in, "--out", out).CombinedOutput(); err != nil {
			t.Fatalf("sips: %v %s", err, res)
		}
		p, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.Remove(out); err != nil {
			t.Fatal(err)
		}
		decoded, err := png.Decode(bytes.NewReader(p))
		if err != nil {
			t.Fatal(err)
		}
		if decoded.Bounds().Size() != img.Rect.Size() {
			t.Fatal(decoded.Bounds())
		}
		pixels := image.NewRGBA(decoded.Bounds())
		draw.Draw(pixels, pixels.Bounds(), decoded, image.Point{}, draw.Src)
		return pixels.Pix
	}
	if !bytes.Equal(decode(serialJPEG(img, 82)), decode(stripedJPEG(img, 82, 4))) {
		t.Fatal("macOS decoder produced different pixels for the striped image")
	}
}
