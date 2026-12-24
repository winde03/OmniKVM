package winvideo

import (
	"errors"
	"time"
	"unsafe"
)

// Encoder owns one async hardware MFT. The caller confines New, Encode
// and Close to the same locked, COM-initialized MTA thread.
type Encoder struct {
	lib                                   *library
	activate, transform, events, options  *object
	inputID, outputID                     uint32
	size, fps                             int
	ticks                                 int64
	outputInfo                            struct{ flags, size, alignment uint32 }
	wantInput, haveOutput, pending, empty int
	stream                                bitstream
	force                                 bool
}

type mediaKind struct{ major, subtype guid }

// New does not enumerate software codecs. In particular, success here
// means a hardware MFT accepted both the requested type and CPU NV12.
func New(codec string, w, h, fps, mbps int) (*Encoder, error) {
	if unsafe.Sizeof(uintptr(0)) != 8 || w < 2 || h < 2 || w > 8192 || h > 8192 || w*h > 1<<24 || (w|h)&1 != 0 || fps < 1 || fps > 240 || mbps < 1 || mbps > 500 || (codec != "h264" && codec != "hevc") {
		return nil, errors.New("硬件编码参数无效")
	}
	lib, err := loadMedia()
	if err != nil {
		return nil, err
	}
	hr, _, _ := lib.start.Call(0x20070, 0)
	if result(hr).failed() {
		return nil, result(hr).problem("MFStartup")
	}
	e := &Encoder{lib: lib, size: w * h * 3 / 2, fps: fps, stream: bitstream{hevc: codec == "hevc"}}
	format := formatAVC
	if e.stream.hevc {
		format = formatHEVC
	}
	if err = e.open(w, h, mbps*1000000, format); err != nil {
		e.Close()
		return nil, err
	}
	return e, nil
}

func (e *Encoder) open(w, h, bitrate int, format guid) error {
	// MFT_ENUM_FLAG_HARDWARE | MFT_ENUM_FLAG_SORTANDFILTER. Filter by
	// output only. Some devices list NV12 only after SetOutputType.
	category := videoEncoder
	out := mediaKind{mediaVideo, format}
	var list **object
	var count uint32
	// GUID passed by value on the Microsoft x64 ABI is an indirect copy.
	hr, _, _ := e.lib.enumerate.Call(uintptr(unsafe.Pointer(&category)), 0x44, 0, uintptr(unsafe.Pointer(&out)), uintptr(unsafe.Pointer(&list)), uintptr(unsafe.Pointer(&count)))
	if result(hr).failed() {
		return result(hr).problem("MFTEnumEx")
	}
	if list == nil {
		return errors.New("未找到支持该格式的硬件编码器")
	}
	defer e.lib.free.Call(uintptr(unsafe.Pointer(list)))
	activations := unsafe.Slice(list, count)
	defer func() {
		for _, a := range activations {
			a.release()
		}
	}()
	last := errors.New("未找到支持该格式的硬件编码器")
	for _, a := range activations {
		if a == nil {
			continue
		}
		var t *object
		if r := a.call(33, uintptr(unsafe.Pointer(&iidTransform)), uintptr(unsafe.Pointer(&t))); r.failed() {
			last = r.problem("ActivateObject")
			continue
		}
		a.call(1) // AddRef until ShutdownObject
		e.activate, e.transform = a, t
		if err := e.setup(w, h, bitrate, format); err == nil {
			return nil
		} else {
			last = err
		}
		e.reset()
	}
	return last
}

func (e *Encoder) setup(w, h, bitrate int, format guid) error {
	t := e.transform
	var attrs *object
	if r := t.call(8, uintptr(unsafe.Pointer(&attrs))); r.failed() {
		return r.problem("GetAttributes")
	}
	defer attrs.release()
	if r := attrs.set32(&asyncUnlock, 1); r.failed() {
		return r.problem("ASYNC_UNLOCK")
	}
	attrs.set32(&lowLatency, 1)
	e.events = t.query(&iidEvents)
	if e.events == nil {
		return errors.New("硬件编码器缺少异步事件接口")
	}
	e.options = t.query(&iidCodecAPI)
	const ui4 = 19
	e.options.option(&lowLatency, 11, 0xffff) // VT_BOOL, VARIANT_TRUE
	e.options.option(&rateControl, ui4, 0)    // CBR
	e.options.option(&bFrames, ui4, 0)
	e.options.option(&gop, ui4, uint32(e.fps))
	e.options.option(&qualityVsSpeed, ui4, 40)

	e.inputID, e.outputID = 0, 0
	// Stream identifiers default to zero when GetStreamIDs is E_NOTIMPL.
	if r := t.call(5, 1, uintptr(unsafe.Pointer(&e.inputID)), 1, uintptr(unsafe.Pointer(&e.outputID))); r.failed() && r != 0x80004001 {
		return r.problem("GetStreamIDs")
	}
	if err := e.setType(w, h, bitrate, format); err != nil {
		return err
	}
	if err := e.setType(w, h, 0, formatNV12); err != nil {
		return err
	}
	if err := e.outputFormat(); err != nil {
		return err
	}
	for _, msg := range []uintptr{0x10000000, 0x10000003} { // BEGIN_STREAMING, START_OF_STREAM
		if r := t.call(23, msg, 0); r.failed() {
			return r.problem("StartStream")
		}
	}
	return nil
}

func (e *Encoder) setType(w, h, bitrate int, format guid) error {
	var mt *object
	hr, _, _ := e.lib.mediaType.Call(uintptr(unsafe.Pointer(&mt)))
	if result(hr).failed() {
		return result(hr).problem("MFCreateMediaType")
	}
	defer mt.release()
	for _, r := range []result{
		mt.setGUID(&majorType, &mediaVideo), mt.setGUID(&subtype, &format),
		mt.setPair(&frameSize, w, h), mt.setPair(&frameRate, e.fps, 1),
		mt.setPair(&pixelAspect, 1, 1), mt.set32(&interlaceMode, 2),
		// Progressive 8-bit BT.709 studio-range NV12.
		mt.set32(&yuvMatrix, 1), mt.set32(&nominalRange, 2),
		mt.set32(&primaries, 2), mt.set32(&transferFunction, 5),
	} {
		if r.failed() {
			return r.problem("MediaType")
		}
	}
	if bitrate == 0 {
		mt.set32(&defaultStride, w)
		if r := e.transform.call(15, uintptr(e.inputID), uintptr(unsafe.Pointer(mt)), 0); r.failed() {
			return r.problem("NV12")
		}
		return nil
	}
	if r := mt.set32(&avgBitrate, bitrate); r.failed() {
		return r.problem("Bitrate")
	}
	// Drivers usually offer H.264 High or Main and HEVC Main 8-bit.
	profiles := []int{100, 77, 66}
	if e.stream.hevc {
		profiles = []int{1}
	}
	var r result
	for _, p := range profiles {
		mt.set32(&profile, p)
		r = e.transform.call(16, uintptr(e.outputID), uintptr(unsafe.Pointer(mt)), 0)
		if !r.failed() {
			return nil
		}
	}
	return r.problem("SetOutputType")
}

func (e *Encoder) outputFormat() error {
	if r := e.transform.call(7, uintptr(e.outputID), uintptr(unsafe.Pointer(&e.outputInfo))); r.failed() {
		return r.problem("GetOutputStreamInfo")
	}
	e.readHeader()
	return nil
}

func (e *Encoder) readHeader() {
	var mt *object
	if e.transform.call(18, uintptr(e.outputID), uintptr(unsafe.Pointer(&mt))).failed() {
		return
	}
	defer mt.release()
	var n uint32
	if mt.call(14, uintptr(unsafe.Pointer(&sequenceHeader)), uintptr(unsafe.Pointer(&n))).failed() || n == 0 || n > 256<<10 {
		return
	}
	b := make([]byte, n)
	if !mt.call(15, uintptr(unsafe.Pointer(&sequenceHeader)), uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)), uintptr(unsafe.Pointer(&n))).failed() && int(n) <= len(b) {
		// Some drivers supply no blob at all and send headers in-band.
		_ = e.stream.configure(b[:n])
	}
}

func (e *Encoder) reset() {
	if e.transform != nil {
		e.transform.call(23, 0, 0)          // FLUSH. Do not deliver queued pictures after revocation.
		e.transform.call(23, 0x10000001, 0) // END_STREAMING
	}
	e.options.release()
	e.events.release()
	if e.activate != nil {
		e.activate.call(34)
	} // IMFActivate::ShutdownObject
	e.transform.release()
	e.activate.release()
	e.activate, e.transform, e.events, e.options = nil, nil, nil, nil
}

func (e *Encoder) Close() {
	if e != nil && e.lib != nil {
		e.reset()
		e.lib.stop.Call()
		e.lib = nil
	}
}

// Poll with MF_EVENT_FLAG_NO_WAIT. The capture thread can always abandon
// a stalled device without an unbounded blocking GetEvent or COM callback.
func (e *Encoder) event() (bool, error) {
	var event *object
	r := e.events.call(3, 1, uintptr(unsafe.Pointer(&event)))
	if r == 0xc00d3e80 {
		return false, nil
	} // MF_E_NO_EVENTS_AVAILABLE
	if r.failed() {
		return false, r.problem("GetEvent")
	}
	defer event.release()
	var kind uint32
	var status result
	if r = event.call(33, uintptr(unsafe.Pointer(&kind))); r.failed() {
		return false, r.problem("EventType")
	}
	if r = event.call(35, uintptr(unsafe.Pointer(&status))); r.failed() {
		return false, r.problem("EventStatus")
	}
	if status.failed() || kind == 1 {
		return false, status.problem("GPU")
	}
	switch kind {
	case 601:
		e.wantInput++ // METransformNeedInput
	case 602:
		e.haveOutput++ // METransformHaveOutput
	}
	return true, nil
}

// Encode accepts one tightly packed NV12 image. Waiting for a later async
// event is normal during warmup. Bound both the event loop and submissions
// to keep a failed or slower device from accumulating a long frame queue.
func (e *Encoder) Encode(nv12 []byte, forceIDR bool) (data []byte, key bool, err error) {
	if e == nil || e.transform == nil || len(nv12) != e.size {
		return nil, false, errors.New("无效的 NV12 图像")
	}
	wait := min(12*time.Millisecond, time.Second/time.Duration(e.fps))
	if e.ticks == 0 {
		wait = 60 * time.Millisecond
	}
	limit := time.Now().Add(wait)
	// A ready output can precede the next NeedInput event. Preserve a
	// pending keyframe request until an input was actually accepted.
	e.force = e.force || forceIDR
	submitted := false
	for i := 0; i < 256; i++ {
		if !submitted && e.wantInput > 0 && e.pending < 6 {
			if err = e.submit(nv12, e.force); err != nil {
				return nil, false, err
			}
			e.force = false
			e.wantInput--
			e.pending++
			submitted = true
		}
		if data == nil && e.haveOutput > 0 {
			e.haveOutput--
			data, key, err = e.output()
			if err != nil {
				return nil, false, err
			}
		}
		if data != nil && submitted || !time.Now().Before(limit) {
			break
		}
		var got bool
		if got, err = e.event(); err != nil {
			return nil, false, err
		}
		if !got {
			if data != nil {
				break
			}
			time.Sleep(250 * time.Microsecond)
		}
	}
	if data != nil {
		e.empty = 0
	} else {
		e.empty++
		if e.empty >= 16 {
			return nil, false, errors.New("硬件编码器未输出画面")
		}
	}
	return data, key, nil
}
