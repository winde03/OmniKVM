package winvideo

import (
	"errors"
	"unsafe"
)

var invalidBuffer = errors.New("硬件编码缓冲区无效")

// MF may retain an input sample across calls. Copy into a COM-owned buffer,
// and release our references independently of the encoder's references.
func (lib *library) makeSample(size int, pixels []byte) (*object, error) {
	if size <= 0 || size > 32<<20 || len(pixels) > size {
		return nil, invalidBuffer
	}
	var buffer *object
	hr, _, _ := lib.buffer.Call(uintptr(size), 511, uintptr(unsafe.Pointer(&buffer))) // MF_512_BYTE_ALIGNMENT
	if result(hr).failed() {
		return nil, result(hr).problem("MFCreateAlignedMemoryBuffer")
	}
	defer buffer.release()
	if pixels != nil {
		var dst *byte
		var capacity uint32
		if r := buffer.call(3, uintptr(unsafe.Pointer(&dst)), uintptr(unsafe.Pointer(&capacity)), 0); r.failed() {
			return nil, r.problem("InputLock")
		}
		if dst == nil || int(capacity) < size {
			buffer.call(4)
			return nil, invalidBuffer
		}
		copy(unsafe.Slice(dst, len(pixels)), pixels)
		if r := buffer.call(4); r.failed() {
			return nil, r.problem("InputUnlock")
		}
		if r := buffer.call(6, uintptr(len(pixels))); r.failed() {
			return nil, r.problem("InputLength")
		}
	}
	var sample *object
	hr, _, _ = lib.sample.Call(uintptr(unsafe.Pointer(&sample)))
	if result(hr).failed() {
		return nil, result(hr).problem("MFCreateSample")
	}
	if r := sample.call(42, uintptr(unsafe.Pointer(buffer))); r.failed() {
		sample.release()
		return nil, r.problem("AddBuffer")
	}
	return sample, nil
}

func (e *Encoder) submit(nv12 []byte, force bool) error {
	sample, err := e.lib.makeSample(e.size, nv12)
	if err != nil {
		return err
	}
	defer sample.release()
	// Compute absolute timestamps in 100 ns units to avoid accumulating
	// rounding errors at 60, 90 and 120 Hz.
	t := e.ticks * 10000000 / int64(e.fps)
	next := (e.ticks + 1) * 10000000 / int64(e.fps)
	if r := sample.call(36, uintptr(t)); r.failed() {
		return r.problem("SetSampleTime")
	}
	if r := sample.call(38, uintptr(next-t)); r.failed() {
		return r.problem("SetSampleDuration")
	}
	if force || e.ticks%int64(e.fps) == 0 {
		e.options.option(&forceKey, 19, 1)
	}
	if r := e.transform.call(24, uintptr(e.inputID), uintptr(unsafe.Pointer(sample)), 0); r.failed() {
		return r.problem("ProcessInput")
	}
	e.ticks++
	return nil
}

// MFT_OUTPUT_DATA_BUFFER with native x64 alignment.
type outputBuffer struct {
	id     uint32
	sample *object
	status uint32
	events *object
}

func (e *Encoder) output() ([]byte, bool, error) {
	out := outputBuffer{id: e.outputID}
	info := e.outputInfo
	// A driver advertising PROVIDES_SAMPLES or CAN_PROVIDE_SAMPLES may
	// choose its own pool. Otherwise, allocate according to cbSize.
	var allocated *object
	if info.flags&0x300 == 0 {
		var err error
		allocated, err = e.lib.makeSample(max(int(info.size), 256<<10), nil)
		if err != nil {
			return nil, false, err
		}
		defer allocated.release()
		out.sample = allocated
	}
	var status uint32
	r := e.transform.call(25, 0, 1, uintptr(unsafe.Pointer(&out)), uintptr(unsafe.Pointer(&status)))
	out.events.release()
	if out.sample != allocated {
		defer out.sample.release()
	}
	switch r {
	case 0xc00d6d72:
		return nil, false, nil // MF_E_TRANSFORM_NEED_MORE_INPUT
	case 0xc00d6d61: // MF_E_TRANSFORM_STREAM_CHANGE
		var mt *object
		if r = e.transform.call(14, uintptr(e.outputID), 0, uintptr(unsafe.Pointer(&mt))); r.failed() {
			return nil, false, r.problem("GetOutputAvailableType")
		}
		defer mt.release()
		if r = e.transform.call(16, uintptr(e.outputID), uintptr(unsafe.Pointer(mt)), 0); r.failed() {
			return nil, false, r.problem("StreamChange")
		}
		// This same output event still owns the undelivered picture.
		e.haveOutput++
		return nil, false, e.outputFormat()
	}
	if r.failed() {
		return nil, false, r.problem("ProcessOutput")
	}
	if out.sample == nil || out.status&0x300 == 0x300 {
		return nil, false, nil
	}
	if e.pending > 0 {
		e.pending--
	}
	var buffer *object
	if r = out.sample.call(41, uintptr(unsafe.Pointer(&buffer))); r.failed() {
		return nil, false, r.problem("OutputBuffer")
	}
	defer buffer.release()
	if !e.stream.started {
		e.readHeader()
	}
	var source *byte
	var capacity, n uint32
	if r = buffer.call(3, uintptr(unsafe.Pointer(&source)), uintptr(unsafe.Pointer(&capacity)), uintptr(unsafe.Pointer(&n))); r.failed() {
		return nil, false, r.problem("OutputLock")
	}
	defer buffer.call(4)
	if n == 0 {
		return nil, false, nil
	}
	if source == nil || n > capacity || n > maxAU {
		return nil, false, invalidBuffer
	}
	// normalize makes independent copies of every retained NAL.
	return e.stream.normalize(unsafe.Slice(source, int(n)))
}
