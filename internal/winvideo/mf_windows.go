package winvideo

import (
	"errors"
	"fmt"
	"sync"
	"syscall"
	"unsafe"
)

// The desktop build is Windows x64 with cgo disabled. Resolve only system
// copies, and allow N/KN editions without the Media Feature Pack to fall back.
type library struct {
	start, stop, enumerate, mediaType, sample, buffer, free *syscall.LazyProc
}

var loadMedia = sync.OnceValues(func() (*library, error) {
	var path [32768]uint16
	n, _, _ := syscall.NewLazyDLL("kernel32.dll").NewProc("GetSystemDirectoryW").Call(
		uintptr(unsafe.Pointer(&path[0])), uintptr(len(path)))
	if n == 0 || n >= uintptr(len(path)) {
		return nil, errors.New("Windows 系统目录不可用")
	}
	dir := syscall.UTF16ToString(path[:n]) + "\\"
	mf := syscall.NewLazyDLL(dir + "mfplat.dll")
	ole := syscall.NewLazyDLL(dir + "ole32.dll")
	api := &library{start: mf.NewProc("MFStartup"), stop: mf.NewProc("MFShutdown"),
		enumerate: mf.NewProc("MFTEnumEx"), mediaType: mf.NewProc("MFCreateMediaType"),
		sample: mf.NewProc("MFCreateSample"), buffer: mf.NewProc("MFCreateAlignedMemoryBuffer"), free: ole.NewProc("CoTaskMemFree")}
	for _, p := range []*syscall.LazyProc{api.start, api.stop, api.enumerate, api.mediaType, api.sample, api.buffer, api.free} {
		if p.Find() != nil {
			return nil, errors.New("Windows Media Foundation 不可用")
		}
	}
	return api, nil
})

type result uint32

func (r result) failed() bool { return int32(r) < 0 }
func (r result) problem(operation string) error {
	return fmt.Errorf("硬件编码 %s (0x%08X)", operation, uint32(r))
}

// COM interfaces below use the Windows SDK order in mfobjects.h,
// mftransform.h and strmif.h. Each call is synchronous with respect to its
// argument pointers. The encoder retains media samples via COM references,
// never via pointers into Go memory.
type object struct{ methods *[48]uintptr }

//go:uintptrescapes
func (o *object) call(index int, args ...uintptr) result {
	argv := [7]uintptr{uintptr(unsafe.Pointer(o))}
	copy(argv[1:], args)
	r, _, _ := syscall.SyscallN(o.methods[index], argv[:1+len(args)]...)
	return result(r)
}

func (o *object) release() {
	if o != nil {
		o.call(2)
	}
}

func (o *object) query(id *guid) *object {
	var v *object
	if o.call(0, uintptr(unsafe.Pointer(id)), uintptr(unsafe.Pointer(&v))).failed() {
		return nil
	}
	return v
}

func (o *object) set32(id *guid, v int) result {
	return o.call(21, uintptr(unsafe.Pointer(id)), uintptr(v))
}
func (o *object) setPair(id *guid, x, y int) result {
	return o.call(22, uintptr(unsafe.Pointer(id)), uintptr(x)<<32|uintptr(y))
}
func (o *object) setGUID(id, value *guid) result {
	return o.call(24, uintptr(unsafe.Pointer(id)), uintptr(unsafe.Pointer(value)))
}

// ICodecAPI properties are driver dependent. The compressed media type
// remains authoritative for bitrate and size when a tuning control is absent.
func (o *object) option(id *guid, kind uint16, value uint32) {
	if o == nil {
		return
	}
	// VARIANT x64 consists of an 8-byte tag and a 16-byte union.
	v := [3]uint64{uint64(kind), uint64(value), 0}
	o.call(9, uintptr(unsafe.Pointer(id)), uintptr(unsafe.Pointer(&v)))
}

type guid = syscall.GUID

func fourCC(id uint32) guid {
	return guid{Data1: id, Data3: 0x10, Data4: [8]byte{0x80, 0, 0, 0xaa, 0, 0x38, 0x9b, 0x71}}
}

// Windows SDK identifiers for Media Foundation and ICodecAPI.
var (
	mediaVideo       = fourCC(0x73646976)
	formatNV12       = fourCC(0x3231564e)
	formatAVC        = fourCC(0x34363248)
	formatHEVC       = fourCC(0x43564548)
	videoEncoder     = guid{Data1: 0xf79eac7d, Data2: 0xe545, Data3: 0x4387, Data4: [8]byte{0xbd, 0xee, 0xd6, 0x47, 0xd7, 0xbd, 0xe4, 0x2a}}
	iidTransform     = guid{Data1: 0xbf94c121, Data2: 0x5b05, Data3: 0x4e6f, Data4: [8]byte{0x80, 0x00, 0xba, 0x59, 0x89, 0x61, 0x41, 0x4d}}
	iidEvents        = guid{Data1: 0x2CD0BD52, Data2: 0xBCD5, Data3: 0x4B89, Data4: [8]byte{0xb6, 0x2c, 0xea, 0xdc, 0x0c, 0x03, 0x1e, 0x7d}}
	iidCodecAPI      = guid{Data1: 0x901db4c7, Data2: 0x31ce, Data3: 0x41a2, Data4: [8]byte{0x85, 0xdc, 0x8f, 0xa0, 0xbf, 0x41, 0xb8, 0xda}}
	asyncUnlock      = guid{Data1: 0xe5666d6b, Data2: 0x3422, Data3: 0x4eb6, Data4: [8]byte{0xa4, 0x21, 0xda, 0x7d, 0xb1, 0xf8, 0xe2, 0x07}}
	majorType        = guid{Data1: 0x48eba18e, Data2: 0xf8c9, Data3: 0x4687, Data4: [8]byte{0xbf, 0x11, 0x0a, 0x74, 0xc9, 0xf9, 0x6a, 0x8f}}
	subtype          = guid{Data1: 0xf7e34c9a, Data2: 0x42e8, Data3: 0x4714, Data4: [8]byte{0xb7, 0x4b, 0xcb, 0x29, 0xd7, 0x2c, 0x35, 0xe5}}
	frameSize        = guid{Data1: 0x1652c33d, Data2: 0xd6b2, Data3: 0x4012, Data4: [8]byte{0xb8, 0x34, 0x72, 0x03, 0x08, 0x49, 0xa3, 0x7d}}
	frameRate        = guid{Data1: 0xc459a2e8, Data2: 0x3d2c, Data3: 0x4e44, Data4: [8]byte{0xb1, 0x32, 0xfe, 0xe5, 0x15, 0x6c, 0x7b, 0xb0}}
	pixelAspect      = guid{Data1: 0xc6376a1e, Data2: 0x8d0a, Data3: 0x4027, Data4: [8]byte{0xbe, 0x45, 0x6d, 0x9a, 0x0a, 0xd3, 0x9b, 0xb6}}
	interlaceMode    = guid{Data1: 0xe2724bb8, Data2: 0xe676, Data3: 0x4806, Data4: [8]byte{0xb4, 0xb2, 0xa8, 0xd6, 0xef, 0xb4, 0x4c, 0xcd}}
	avgBitrate       = guid{Data1: 0x20332624, Data2: 0xfb0d, Data3: 0x4d9e, Data4: [8]byte{0xbd, 0x0d, 0xcb, 0xf6, 0x78, 0x6c, 0x10, 0x2e}}
	profile          = guid{Data1: 0xad76a80b, Data2: 0x2d5c, Data3: 0x4e0b, Data4: [8]byte{0xb3, 0x75, 0x64, 0xe5, 0x20, 0x13, 0x70, 0x36}}
	sequenceHeader   = guid{Data1: 0x3c036de7, Data2: 0x3ad0, Data3: 0x4c9e, Data4: [8]byte{0x92, 0x16, 0xee, 0x6d, 0x6a, 0xc2, 0x1c, 0xb3}}
	defaultStride    = guid{Data1: 0x644b4e48, Data2: 0x1e02, Data3: 0x4516, Data4: [8]byte{0xb0, 0xeb, 0xc0, 0x1c, 0xa9, 0xd4, 0x9a, 0xc6}}
	yuvMatrix        = guid{Data1: 0x3e23d450, Data2: 0x2c75, Data3: 0x4d25, Data4: [8]byte{0xa0, 0x0e, 0xb9, 0x16, 0x70, 0xd1, 0x23, 0x27}}
	nominalRange     = guid{Data1: 0xc21b8ee5, Data2: 0xb956, Data3: 0x4071, Data4: [8]byte{0x8d, 0xaf, 0x32, 0x5e, 0xdf, 0x5c, 0xab, 0x11}}
	primaries        = guid{Data1: 0xdbfbe4d7, Data2: 0x0740, Data3: 0x4ee0, Data4: [8]byte{0x81, 0x92, 0x85, 0x0a, 0xb0, 0xe2, 0x19, 0x35}}
	transferFunction = guid{Data1: 0x5fb0fce9, Data2: 0xbe5c, Data3: 0x4935, Data4: [8]byte{0xa8, 0x11, 0xec, 0x83, 0x8f, 0x8e, 0xed, 0x93}}
	lowLatency       = guid{Data1: 0x9c27891a, Data2: 0xed7a, Data3: 0x40e1, Data4: [8]byte{0x88, 0xe8, 0xb2, 0x27, 0x27, 0xa0, 0x24, 0xee}}
	rateControl      = guid{Data1: 0x1c0608e9, Data2: 0x370c, Data3: 0x4710, Data4: [8]byte{0x8a, 0x58, 0xcb, 0x61, 0x81, 0xc4, 0x24, 0x23}}
	gop              = guid{Data1: 0x95f31b26, Data2: 0x95a4, Data3: 0x41aa, Data4: [8]byte{0x93, 0x03, 0x24, 0x6a, 0x7f, 0xc6, 0xee, 0xf1}}
	bFrames          = guid{Data1: 0x8d390aac, Data2: 0xdc5c, Data3: 0x4200, Data4: [8]byte{0xb5, 0x7f, 0x81, 0x4d, 0x04, 0xba, 0xba, 0xb2}}
	forceKey         = guid{Data1: 0x398c1b98, Data2: 0x8353, Data3: 0x475a, Data4: [8]byte{0x9e, 0xf2, 0x8f, 0x26, 0x5d, 0x26, 0x03, 0x45}}
	qualityVsSpeed   = guid{Data1: 0x98332df8, Data2: 0x03cd, Data3: 0x476b, Data4: [8]byte{0x89, 0xfa, 0x3f, 0x9e, 0x44, 0x2d, 0xec, 0x9f}}
)
