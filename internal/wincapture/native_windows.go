//go:build windows && amd64

package wincapture

import (
	"errors"
	"fmt"
	"syscall"
	"unsafe"
)

// Graphics.Capture and D3D11 ABI. No COM registration or third-party
// runtime is required. Resolve optional APIs lazily and from System32 only.
type native struct {
	initialize, uninitialize, createString, deleteString, factory             *syscall.LazyProc
	createDevice, wrapDevice, windowRect, clientRect, clientToScreen, dwmAttr *syscall.LazyProc
	desktop, shell, root, visible, minimized                                  *syscall.LazyProc
}

func systemAPIs() (*native, error) {
	getDir := syscall.NewLazyDLL("kernel32.dll").NewProc("GetSystemDirectoryW")
	var buf [32768]uint16
	n, _, _ := getDir.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 || n >= uintptr(len(buf)) {
		return nil, errors.New("无法定位 Windows 系统目录")
	}
	dir := syscall.UTF16ToString(buf[:n]) + "\\"
	com := syscall.NewLazyDLL(dir + "combase.dll")
	d3d := syscall.NewLazyDLL(dir + "d3d11.dll")
	dwm := syscall.NewLazyDLL(dir + "dwmapi.dll")
	user := syscall.NewLazyDLL(dir + "user32.dll")
	var err error
	load := func(dll *syscall.LazyDLL, name string) *syscall.LazyProc {
		p := dll.NewProc(name)
		if err == nil && p.Find() != nil {
			err = fmt.Errorf("系统不支持窗口采集接口 %s", name)
		}
		return p
	}
	api := &native{
		initialize: load(com, "RoInitialize"), uninitialize: load(com, "RoUninitialize"),
		createString: load(com, "WindowsCreateString"), deleteString: load(com, "WindowsDeleteString"),
		factory: load(com, "RoGetActivationFactory"), createDevice: load(d3d, "D3D11CreateDevice"),
		wrapDevice: load(d3d, "CreateDirect3D11DeviceFromDXGIDevice"),
		windowRect: load(user, "GetWindowRect"), clientRect: load(user, "GetClientRect"),
		clientToScreen: load(user, "ClientToScreen"), dwmAttr: load(dwm, "DwmGetWindowAttribute"),
		desktop: load(user, "GetDesktopWindow"), shell: load(user, "GetShellWindow"),
		root: load(user, "GetAncestor"), visible: load(user, "IsWindowVisible"), minimized: load(user, "IsIconic"),
	}
	return api, err
}

var (
	itemInterop  = syscall.GUID{Data1: 0x3628e81b, Data2: 0x3cac, Data3: 0x4c60, Data4: [8]byte{0xb7, 0xf4, 0x23, 0xce, 0x0e, 0x0c, 0x33, 0x56}}
	captureItem  = syscall.GUID{Data1: 0x79c3f95b, Data2: 0x31f7, Data3: 0x4ec2, Data4: [8]byte{0xa4, 0x64, 0x63, 0x2e, 0xf5, 0xd3, 0x07, 0x60}}
	poolStatics2 = syscall.GUID{Data1: 0x589b103f, Data2: 0x6bbc, Data3: 0x5df5, Data4: [8]byte{0xa9, 0x91, 0x02, 0xe2, 0x8b, 0x3b, 0x66, 0xd5}}
	session2     = syscall.GUID{Data1: 0x2c39ae40, Data2: 0x7d2e, Data3: 0x5044, Data4: [8]byte{0x80, 0x4e, 0x8b, 0x67, 0x99, 0xd4, 0xcf, 0x9e}}
	session5     = syscall.GUID{Data1: 0x67c0ea62, Data2: 0x1f85, Data3: 0x5061, Data4: [8]byte{0x92, 0x5a, 0x23, 0x9b, 0xe0, 0xac, 0x09, 0xcb}}
	session6     = syscall.GUID{Data1: 0xd7419236, Data2: 0xbe20, Data3: 0x5e9f, Data4: [8]byte{0xbc, 0xd6, 0xc4, 0xe9, 0x8f, 0xd6, 0xaf, 0xdc}}
	dxgiDevice   = syscall.GUID{Data1: 0x54ec77fa, Data2: 0x1377, Data3: 0x44e6, Data4: [8]byte{0x8c, 0x32, 0x88, 0xfd, 0x5f, 0x44, 0xc8, 0x4c}}
	directDevice = syscall.GUID{Data1: 0xa37624ab, Data2: 0x8d5f, Data3: 0x4650, Data4: [8]byte{0x9d, 0x3e, 0x9e, 0xae, 0x3d, 0x9b, 0xc6, 0x70}}
	dxgiAccess   = syscall.GUID{Data1: 0xa9b3d012, Data2: 0x3df2, Data3: 0x4ee3, Data4: [8]byte{0xb8, 0xd1, 0x86, 0x95, 0xf4, 0x57, 0xd3, 0xc1}}
	texture2D    = syscall.GUID{Data1: 0x6f15aaf2, Data2: 0xd208, Data3: 0x4e89, Data4: [8]byte{0x9a, 0xb4, 0x48, 0x95, 0x35, 0xd3, 0x4f, 0x9c}}
	closable     = syscall.GUID{Data1: 0x30d5a829, Data2: 0x7fa4, Data3: 0x4026, Data4: [8]byte{0x83, 0xbb, 0xd7, 0x5b, 0xae, 0x4e, 0xa9, 0x9e}}
)

// Unmanaged interface pointer. Use SyscallN directly so Go keeps out
// parameters alive and at a stable address through every native call.
type object struct{ method *[47]uintptr }

func (p *object) addr() uintptr { return uintptr(unsafe.Pointer(p)) }
func (p *object) release() {
	if p != nil {
		syscall.SyscallN(p.method[2], p.addr())
	}
}
func (p *object) query(iid *syscall.GUID) *object {
	var q *object
	hr, _, _ := syscall.SyscallN(p.method[0], p.addr(), uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&q)))
	if int32(hr) < 0 {
		return nil
	}
	return q
}
func (p *object) close() {
	if p == nil {
		return
	}
	if q := p.query(&closable); q != nil {
		syscall.SyscallN(q.method[6], q.addr()) // IClosable.Close
		q.release()
	}
	p.release()
}

func failure(name string, hr uintptr) error {
	return fmt.Errorf("Windows 采集 %s 失败 (0x%08X)", name, uint32(hr))
}
func (a *native) activate(class string, iid *syscall.GUID) (*object, error) {
	name, err := syscall.UTF16FromString("Windows.Graphics.Capture." + class)
	if err != nil {
		return nil, err
	}
	var h uintptr
	hr, _, _ := a.createString.Call(uintptr(unsafe.Pointer(&name[0])), uintptr(len(name)-1), uintptr(unsafe.Pointer(&h)))
	if int32(hr) < 0 {
		return nil, failure("WindowsCreateString", hr)
	}
	defer a.deleteString.Call(h)
	var factory *object
	hr, _, _ = a.factory.Call(h, uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&factory)))
	if int32(hr) < 0 || factory == nil {
		return nil, failure(class, hr)
	}
	return factory, nil
}
