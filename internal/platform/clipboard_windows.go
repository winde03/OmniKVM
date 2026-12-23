package platform

import (
	"runtime"
	"syscall"
	"time"
	"unsafe"
)

const (
	cfUnicodeText = 13
	cfHDROP       = 15
	clipLimit     = 8 << 20
)

var (
	openClipboard           = user32.NewProc("OpenClipboard")
	closeClipboard          = user32.NewProc("CloseClipboard")
	clipAvailable           = user32.NewProc("IsClipboardFormatAvailable")
	getClipboard            = user32.NewProc("GetClipboardData")
	setClipboard            = user32.NewProc("SetClipboardData")
	emptyClipboard          = user32.NewProc("EmptyClipboard")
	globalSize              = kernel32.NewProc("GlobalSize")
	globalLock              = kernel32.NewProc("GlobalLock")
	globalUnlock            = kernel32.NewProc("GlobalUnlock")
	globalAlloc             = kernel32.NewProc("GlobalAlloc")
	globalFree              = kernel32.NewProc("GlobalFree")
	moveMemory              = kernel32.NewProc("RtlMoveMemory")
	privateClipFormat, _, _ = user32.NewProc("RegisterClipboardFormatW").Call(
		uintptr(unsafe.Pointer(utf16Ptr("ExcludeClipboardContentFromMonitorProcessing"))))
)

// The thread that opens the clipboard must close it. Fail promptly if another
// process still holds it; input injection is independent of this retry loop.
func openClip() bool {
	h := owner.Load()
	if h == 0 || !Ready() {
		return false
	}
	for i := 0; i < 5; i++ {
		if ok, _, _ := openClipboard.Call(h); ok != 0 {
			return true
		}
		time.Sleep(8 * time.Millisecond)
	}
	return false
}

func hasFormat(f uintptr) bool {
	if f == 0 {
		return false
	}
	v, _, _ := clipAvailable.Call(f)
	return v != 0
}

func ReadText() (string, bool) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if !openClip() {
		return "", false
	}
	defer closeClipboard.Call()
	if hasFormat(cfHDROP) || hasFormat(privateClipFormat) || !hasFormat(cfUnicodeText) {
		return "", false
	}
	h, _, _ := getClipboard.Call(cfUnicodeText)
	if h == 0 {
		return "", false
	}
	size, _, _ := globalSize.Call(h)
	if size < 2 || size > clipLimit {
		return "", false
	}
	p, _, _ := globalLock.Call(h)
	if p == 0 {
		return "", false
	}
	defer globalUnlock.Call(h)
	buf := make([]uint16, size/2)
	moveMemory.Call(uintptr(unsafe.Pointer(&buf[0])), p, uintptr(len(buf))*2)
	// A clipboard owner is not guaranteed to supply well-formed CF_UNICODETEXT.
	for i, c := range buf {
		if c == 0 {
			return syscall.UTF16ToString(buf[:i]), i != 0
		}
	}
	return "", false
}

func WriteText(s string) bool {
	if s == "" || len(s) > clipLimit {
		return false
	}
	buf, err := syscall.UTF16FromString(s)
	if err != nil || len(buf)*2 > clipLimit {
		return false
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if !openClip() {
		return false
	}
	defer closeClipboard.Call()
	size := uintptr(len(buf)) * 2
	h, _, _ := globalAlloc.Call(2, size) // GMEM_MOVEABLE required for SetClipboardData
	if h == 0 {
		return false
	}
	defer func() {
		if h != 0 {
			globalFree.Call(h)
		}
	}()
	p, _, _ := globalLock.Call(h)
	if p == 0 {
		return false
	}
	moveMemory.Call(p, uintptr(unsafe.Pointer(&buf[0])), size)
	globalUnlock.Call(h)
	if ok, _, _ := emptyClipboard.Call(); ok == 0 {
		return false
	}
	if ok, _, _ := setClipboard.Call(cfUnicodeText, h); ok == 0 {
		return false
	}
	h = 0 // system owns the allocation after successful transfer
	return true
}

var clipboardSequence = user32.NewProc("GetClipboardSequenceNumber")

// ClipboardVersion lets the sync worker skip repeated allocations and avoid
// repeatedly opening the clipboard while other applications are using it.
func ClipboardVersion() uint64 {
	if !Ready() || clipboardSequence.Find() != nil {
		return 0
	}
	n, _, _ := clipboardSequence.Call()
	return uint64(uint32(n))
}
