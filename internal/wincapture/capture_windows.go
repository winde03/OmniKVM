//go:build windows && amd64

package wincapture

import (
	"errors"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const buffers = 2

var loadAPIs = sync.OnceValues(systemAPIs)

// Capture and all its resources belong to a single MTA thread. The caller
// retains ownership of the HWND and checks its identity and authorization
// before and after a capture. No frame event handler or HWND is created here.
type Capture struct {
	api                      *native
	hwnd                     uintptr
	device, context, wrapped *object
	item, pool, session      *object
	frameSize                size
	staging                  *object
	stagingSize              size
	mapped                   bool
	scratch                  []byte
	resizing                 time.Time
}

// New must be paired with Close on the same locked OS thread.
func New(hwnd uintptr) (*Capture, error) {
	api, err := loadAPIs()
	if err != nil {
		return nil, err
	}
	desktop, _, _ := api.desktop.Call()
	shell, _, _ := api.shell.Call()
	root, _, _ := api.root.Call(hwnd, 2) // GA_ROOT
	if hwnd == 0 || hwnd == shell || hwnd == desktop || root != hwnd {
		return nil, errBounds
	}
	hr, _, _ := api.initialize.Call(1) // RO_INIT_MULTITHREADED
	if int32(hr) < 0 {
		return nil, failure("RoInitialize", hr)
	}
	c := &Capture{api: api, hwnd: hwnd}
	if err := c.start(); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

func (c *Capture) start() error {
	factory, err := c.api.activate("GraphicsCaptureItem", &itemInterop)
	if err != nil {
		return err
	}
	defer factory.release()
	// IGraphicsCaptureItemInterop.CreateForWindow is the sole capture target.
	hr, _, _ := syscall.SyscallN(factory.method[3], factory.addr(), c.hwnd, uintptr(unsafe.Pointer(&captureItem)), uintptr(unsafe.Pointer(&c.item)))
	if int32(hr) < 0 || c.item == nil {
		return failure("CreateForWindow", hr)
	}
	hr, _, _ = syscall.SyscallN(c.item.method[7], c.item.addr(), uintptr(unsafe.Pointer(&c.frameSize))) // Size
	if int32(hr) < 0 || !c.frameSize.valid() {
		return errSize
	}
	if err := c.openDevice(); err != nil {
		return err
	}
	pools, err := c.api.activate("Direct3D11CaptureFramePool", &poolStatics2)
	if err != nil {
		return err
	}
	defer pools.release()
	// Free-threaded pools can be polled without a UI dispatcher or callbacks.
	hr, _, _ = syscall.SyscallN(pools.method[6], pools.addr(), c.wrapped.addr(), bgra8, buffers, c.frameSize.packed(), uintptr(unsafe.Pointer(&c.pool)))
	if int32(hr) < 0 || c.pool == nil {
		return failure("CreateFreeThreaded", hr)
	}
	hr, _, _ = syscall.SyscallN(c.pool.method[10], c.pool.addr(), c.item.addr(), uintptr(unsafe.Pointer(&c.session)))
	if int32(hr) < 0 || c.session == nil {
		return failure("CreateCaptureSession", hr)
	}
	// Optional interfaces differ by OS release. Keep the system recording
	// border. Never opt a second window into this session.
	if s := c.session.query(&session2); s != nil {
		syscall.SyscallN(s.method[7], s.addr(), 0) // IsCursorCaptureEnabled
		s.release()
	}
	if s := c.session.query(&session6); s != nil {
		syscall.SyscallN(s.method[7], s.addr(), 0) // IncludeSecondaryWindows
		s.release()
	}
	if s := c.session.query(&session5); s != nil {
		// 100 ns units. Actual acquisition is paced by the stream scheduler.
		syscall.SyscallN(s.method[7], s.addr(), 80000) // MinUpdateInterval
		s.release()
	}
	hr, _, _ = syscall.SyscallN(c.session.method[6], c.session.addr()) // StartCapture
	if int32(hr) < 0 {
		return failure("StartCapture", hr)
	}
	return nil
}

func (c *Capture) openDevice() error {
	// D3D_DRIVER_TYPE_HARDWARE, D3D11_CREATE_DEVICE_BGRA_SUPPORT,
	// D3D11_SDK_VERSION. A software rasterizer is not a hardware path.
	hr, _, _ := c.api.createDevice.Call(0, 1, 0, 0x20, 0, 0, 7, uintptr(unsafe.Pointer(&c.device)), 0, uintptr(unsafe.Pointer(&c.context)))
	if int32(hr) < 0 || c.device == nil || c.context == nil {
		return failure("D3D11CreateDevice", hr)
	}
	dx := c.device.query(&dxgiDevice)
	if dx == nil {
		return errSurface
	}
	defer dx.release()
	var inspectable *object
	hr, _, _ = c.api.wrapDevice.Call(dx.addr(), uintptr(unsafe.Pointer(&inspectable)))
	if int32(hr) < 0 || inspectable == nil {
		return failure("CreateDirect3D11DeviceFromDXGIDevice", hr)
	}
	defer inspectable.release()
	c.wrapped = inspectable.query(&directDevice)
	if c.wrapped == nil {
		return errSurface
	}
	return nil
}

func (c *Capture) Close() {
	if c == nil || c.api == nil {
		return
	}
	c.unmap()
	c.session.close()
	c.pool.close()
	c.item.release()
	c.staging.release()
	c.wrapped.close()
	c.context.release()
	c.device.release()
	c.api.uninitialize.Call()
	clear(c.scratch)
	*c = Capture{}
}

// Drain at most the configured pool depth. Drop stale frames before any
// expensive GPU readback, even when the game renders faster than requested.
func (c *Capture) latest() (*object, error) {
	var frame *object
	for range buffers {
		var next *object
		hr, _, _ := syscall.SyscallN(c.pool.method[7], c.pool.addr(), uintptr(unsafe.Pointer(&next))) // TryGetNextFrame
		if int32(hr) < 0 {
			frame.close()
			return nil, failure("TryGetNextFrame", hr)
		}
		if next == nil {
			break
		}
		frame.close()
		frame = next
	}
	return frame, nil
}

// Frame returns a read-only BGRA view valid only until the next Frame or
// Close. A nil slice with no error means the producer has no new image.
func (c *Capture) Frame(w, h int) ([]byte, error) {
	if c == nil || c.api == nil {
		return nil, errors.New("窗口采集已停止")
	}
	c.unmap()
	client := size{int32(w), int32(h)}
	if w != int(client.w) || h != int(client.h) || !client.valid() {
		return nil, errSize
	}
	frame, err := c.latest()
	if err != nil || frame == nil {
		return nil, err
	}
	var content size
	hr, _, _ := syscall.SyscallN(frame.method[8], frame.addr(), uintptr(unsafe.Pointer(&content))) // ContentSize
	if int32(hr) < 0 || !content.valid() {
		frame.close()
		return nil, errSize
	}
	if content != c.frameSize {
		// The underlying texture may be smaller than ContentSize while
		// resizing. Return all borrowed frames before recreating the pool.
		frame.close()
		hr, _, _ = syscall.SyscallN(c.pool.method[6], c.pool.addr(), c.wrapped.addr(), bgra8, buffers, content.packed())
		if int32(hr) < 0 {
			return nil, failure("Recreate", hr)
		}
		c.frameSize = content
		c.resizing = time.Time{}
		return nil, nil
	}
	defer frame.close()
	area, ok := c.clientBox(client)
	if !ok {
		// The frame and current HWND can disagree briefly during a move.
		// Do not guess a crop, or return any pixels from that frame.
		if c.resizing.IsZero() {
			c.resizing = time.Now()
		}
		if time.Since(c.resizing) < 300*time.Millisecond {
			return nil, nil
		}
		return nil, errBounds
	}
	c.resizing = time.Time{}
	return c.readback(frame, client, area)
}

func (c *Capture) clientBox(client size) (box, bool) {
	var outer, cr rect
	var origin struct{ x, y int32 }
	visible, _, _ := c.api.visible.Call(c.hwnd)
	minimized, _, _ := c.api.minimized.Call(c.hwnd)
	if visible == 0 || minimized != 0 {
		return box{}, false
	}
	if ok, _, _ := c.api.clientRect.Call(c.hwnd, uintptr(unsafe.Pointer(&cr))); ok == 0 || cr != (rect{right: client.w, bottom: client.h}) {
		return box{}, false
	}
	if ok, _, _ := c.api.clientToScreen.Call(c.hwnd, uintptr(unsafe.Pointer(&origin))); ok == 0 {
		return box{}, false
	}
	const extendedFrameBounds = 9
	hr, _, _ := c.api.dwmAttr.Call(c.hwnd, extendedFrameBounds, uintptr(unsafe.Pointer(&outer)), unsafe.Sizeof(outer))
	if int32(hr) >= 0 {
		if area, ok := crop(c.frameSize, client, origin.x, origin.y, outer); ok {
			return area, true
		}
	}
	if ok, _, _ := c.api.windowRect.Call(c.hwnd, uintptr(unsafe.Pointer(&outer))); ok == 0 {
		return box{}, false
	}
	return crop(c.frameSize, client, origin.x, origin.y, outer)
}

func (c *Capture) readback(frame *object, client size, area box) ([]byte, error) {
	var surface, src *object
	hr, _, _ := syscall.SyscallN(frame.method[6], frame.addr(), uintptr(unsafe.Pointer(&surface))) // Surface
	if int32(hr) < 0 || surface == nil {
		return nil, failure("Surface", hr)
	}
	defer surface.release()
	access := surface.query(&dxgiAccess)
	if access == nil {
		return nil, errSurface
	}
	defer access.release()
	hr, _, _ = syscall.SyscallN(access.method[3], access.addr(), uintptr(unsafe.Pointer(&texture2D)), uintptr(unsafe.Pointer(&src)))
	if int32(hr) < 0 || src == nil {
		return nil, failure("GetInterface", hr)
	}
	defer src.release()
	var desc textureDesc
	syscall.SyscallN(src.method[10], src.addr(), uintptr(unsafe.Pointer(&desc))) // GetDesc
	if !desc.canCopy(area, client) {
		return nil, errSurface
	}
	if c.stagingSize != client {
		c.staging.release()
		c.staging = nil
		c.stagingSize = size{}
		// D3D11_USAGE_STAGING, D3D11_CPU_ACCESS_READ. Only allocate for
		// the cropped client rectangle, never for the non-client area.
		dst := textureDesc{width: uint32(client.w), height: uint32(client.h), mips: 1, array: 1, format: bgra8, samples: 1, usage: 3, cpu: 0x20000}
		hr, _, _ = syscall.SyscallN(c.device.method[5], c.device.addr(), uintptr(unsafe.Pointer(&dst)), 0, uintptr(unsafe.Pointer(&c.staging)))
		if int32(hr) < 0 || c.staging == nil {
			return nil, failure("CreateTexture2D", hr)
		}
		c.stagingSize = client
	}
	ctx := c.context
	syscall.SyscallN(ctx.method[46], ctx.addr(), c.staging.addr(), 0, 0, 0, 0, src.addr(), 0, uintptr(unsafe.Pointer(&area))) // CopySubresourceRegion
	var mapping struct {
		data                 unsafe.Pointer
		rowPitch, depthPitch uint32
	}
	hr, _, _ = syscall.SyscallN(ctx.method[14], ctx.addr(), c.staging.addr(), 0, 1, 0, uintptr(unsafe.Pointer(&mapping))) // Map, D3D11_MAP_READ
	if int32(hr) < 0 {
		return nil, failure("Map", hr)
	}
	c.mapped = true
	n := mappedBytes(client, mapping.rowPitch)
	if mapping.data == nil || n == 0 {
		c.unmap()
		return nil, errSurface
	}
	buf := unsafe.Slice((*byte)(mapping.data), n)
	out := compactRows(buf, client, mapping.rowPitch, &c.scratch)
	if mapping.rowPitch != uint32(client.w)*4 {
		c.unmap()
	}
	return out, nil
}

func (c *Capture) unmap() {
	if c.mapped {
		syscall.SyscallN(c.context.method[15], c.context.addr(), c.staging.addr(), 0)
		c.mapped = false
	}
}
