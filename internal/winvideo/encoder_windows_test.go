package winvideo

import (
	"os"
	"runtime"
	"syscall"
	"testing"
	"unsafe"
)

func TestABI(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) != 8 {
		t.Skip("desktop ships for x64")
	}
	var out outputBuffer
	if unsafe.Sizeof(out) != 32 || unsafe.Offsetof(out.sample) != 8 || unsafe.Offsetof(out.events) != 24 || unsafe.Sizeof(mediaKind{}) != 32 || unsafe.Sizeof(guid{}) != 16 {
		t.Fatal("wrong COM ABI")
	}
}

// Opt in on a physical Windows machine. This never captures the desktop.
// Set OMNIKVM_TEST_MFT=h264 or hevc to require that hardware codec.
func TestHardwareMFT(t *testing.T) {
	codec := os.Getenv("OMNIKVM_TEST_MFT")
	if codec == "" {
		t.Skip("no hardware codec requested")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	var path [32768]uint16
	n, _, _ := syscall.NewLazyDLL("kernel32.dll").NewProc("GetSystemDirectoryW").Call(uintptr(unsafe.Pointer(&path[0])), uintptr(len(path)))
	if n == 0 || n >= uintptr(len(path)) {
		t.Fatal("system directory unavailable")
	}
	ole := syscall.NewLazyDLL(syscall.UTF16ToString(path[:n]) + "\\ole32.dll")
	hr, _, _ := ole.NewProc("CoInitializeEx").Call(0, 0)
	if result(hr).failed() {
		t.Fatal(result(hr).problem("COM"))
	}
	defer ole.NewProc("CoUninitialize").Call()
	const width, height = 1280, 720
	enc, err := New(codec, width, height, 60, 20)
	if err != nil {
		t.Fatal(err)
	}
	defer enc.Close()
	pixels := make([]byte, width*height*3/2)
	for i := range pixels {
		pixels[i] = 128
	}
	frames, keys := 0, 0
	for i := 0; i < 100; i++ {
		for j := 0; j < width*height; j++ {
			pixels[j] = byte(16 + (j%width+9*i)%220)
		}
		au, key, err := enc.Encode(pixels, i == 32)
		if err != nil {
			t.Fatal(err)
		}
		if len(au) == 0 {
			continue
		}
		if key {
			probe := bitstream{hevc: codec == "hevc"}
			if _, k, err := probe.normalize(au); !k || err != nil {
				t.Fatal("key lacks parameters", err)
			}
			keys++
		}
		if keys == 0 {
			t.Fatal("no random-access point")
		}
		frames++
	}
	if frames < 20 || keys < 2 {
		t.Fatal("hardware stalled", frames, keys)
	}
	t.Logf("%s: %d pictures, %d keyframes", codec, frames, keys)
}
