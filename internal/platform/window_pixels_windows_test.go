package platform

import (
	"bytes"
	"runtime"
	"testing"
	"time"

	"omnikvm/internal/window"
)

// These memory bitmaps never select a real window or read screen contents.
func TestWindowBitmapReuse(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	dc, _, _ := makeDC.Call(0)
	if dc == 0 {
		t.Skip("No GDI memory context")
	}
	defer dropDC.Call(dc)
	one, two := takeBitmap(dc, 128, 64), takeBitmap(dc, 64, 128)
	if one.bmp == 0 || two.bmp == 0 {
		if one.bmp != 0 {
			dropDIB.Call(one.bmp)
		}
		if two.bmp != 0 {
			dropDIB.Call(two.bmp)
		}
		t.Fatal("could not create compatible DIBs")
	}
	oldOne, oldTwo := one.bmp, two.bmp
	for i := range one.pixels {
		one.pixels[i] = 0xb5
		two.pixels[i] = 0x31
	}
	one.recycle()
	two.recycle()
	// Same area, but reversed dimensions must not produce the same
	// bitmap. The matching DIB should survive an out-of-order request.
	second, first := takeBitmap(dc, 64, 128), takeBitmap(dc, 128, 64)
	if first.bmp != 0 {
		defer first.recycle()
	}
	if second.bmp != 0 {
		defer second.recycle()
	}
	if second.bmp != oldTwo || first.bmp != oldOne {
		t.Fatalf("wrong handle after resize: %d %d (want %d %d)", second.bmp, first.bmp, oldTwo, oldOne)
	}
	blank := make([]byte, 4*64*128)
	if !bytes.Equal(first.pixels, blank) || !bytes.Equal(second.pixels, blank) {
		t.Fatal("cached DIB retained a previous window's pixels")
	}
}

func TestWindowBitmapExpiry(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	dc, _, _ := makeDC.Call(0)
	if dc == 0 {
		t.Skip("No GDI memory context")
	}
	defer dropDC.Call(dc)
	surface := takeBitmap(dc, 16, 16)
	if surface.bmp == 0 {
		t.Fatal("could not create compatible DIB")
	}
	surface.recycle()
	// While the DIB is idle the cache timer releases it. Inspect the
	// Go-side list only, never dereferencing expired native memory.
	deadline := time.Now().Add(bitmapTTL + 2*time.Second)
	for {
		spareBitmaps.Lock()
		idle := len(spareBitmaps.idle)
		reaping := spareBitmaps.reaping
		spareBitmaps.Unlock()
		if idle == 0 && !reaping {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("idle bitmap pool did not drain")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestWindowTransientBlank(t *testing.T) {
	for _, mode := range []window.Mode{window.Auto, window.Smooth} {
		now := time.Now()
		s := &sharedWindow{profile: window.Profile{Mode: mode}, armed: true, revision: 3, focus: controlFocus{pinned: 8}, hint: "old", picture: picture{data: []byte{1}}}
		for _, d := range []time.Duration{0, 2 * time.Second, 7 * time.Second} {
			f, err := s.finishCaptureLocked(picture{blank: true}, 1920, 1080, now.Add(d))
			if err != nil || f.Status == "" || len(f.Image) != 0 || s.closed || s.armed || s.hint != "" || s.focus != (controlFocus{}) || s.revision != 4 || len(s.picture.data) > 0 || !s.blankSince.Equal(now) {
				t.Fatalf("invalid blank pause in %v at %v", mode, d)
			}
		}
		frame, err := s.finishCaptureLocked(picture{data: []byte{2}, motion: true}, 1920, 1080, now.Add(maxBlankPause-time.Millisecond))
		if err != nil || frame.Status != "" || len(frame.Image) != 1 || frame.Image[0] != 2 || !frame.Motion || frame.Width != 1920 || frame.Height != 1080 || frame.Revision != 4 || !s.blankSince.IsZero() || s.armed {
			t.Fatal("resume retained an old frame or rearmed input")
		}
		later := now.Add(12 * time.Second)
		if _, err := s.finishCaptureLocked(picture{blank: true}, 1920, 1080, later); err != nil || !s.blankSince.Equal(later) {
			t.Fatal("second pause did not restart timeout")
		}
		if _, err := s.finishCaptureLocked(picture{blank: true}, 1920, 1080, later.Add(maxBlankPause)); err != errCannotRender || !s.closed {
			t.Fatal("persistent blank did not stop capture")
		}
	}
}

func TestWindowBlankRequiresLiveMotionSource(t *testing.T) {
	for _, tc := range []struct {
		mode              window.Mode
		hadPicture, blank bool
	}{
		{window.Smooth, false, true}, {window.Auto, false, true}, {window.Sharp, true, true}, {"", true, true}, {window.Smooth, true, false},
	} {
		s := &sharedWindow{profile: window.Profile{Mode: tc.mode}}
		if tc.hadPicture {
			s.picture = picture{data: []byte{1}}
		}
		_, err := s.finishCaptureLocked(picture{blank: tc.blank}, 640, 480, time.Now())
		if err != errCannotRender || !s.closed || !s.blankSince.IsZero() {
			t.Fatalf("unexpected recovery attempt for %+v", tc)
		}
	}
}

func TestWindowPauseInterruptsBlankTimeout(t *testing.T) {
	now := time.Now()
	s := &sharedWindow{profile: window.Profile{Mode: window.Smooth}, revision: 1, picture: picture{data: []byte{1}}}
	if _, err := s.finishCaptureLocked(picture{blank: true}, 1280, 720, now); err != nil || s.blankSince.IsZero() {
		t.Fatal("expected a transient blank")
	}
	s.updateLocked(rect{}, "minimized")
	if !s.blankSince.IsZero() || s.closed {
		t.Fatal("paused window retained the black-frame timeout")
	}
	s.updateLocked(rect{right: 1280, bottom: 720}, "")
	f, err := s.finishCaptureLocked(picture{data: []byte{2}}, 1280, 720, now.Add(2*maxBlankPause))
	if err != nil || len(f.Image) == 0 || s.closed || s.armed {
		t.Fatal("restoring after a long pause should permit a fresh frame, without rearming input")
	}
}
