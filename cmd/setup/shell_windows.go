package main

import (
	"fmt"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

func systemDLL(name string) *syscall.LazyDLL {
	var dir [32768]uint16
	n, _, _ := syscall.NewLazyDLL("kernel32.dll").NewProc("GetSystemDirectoryW").Call(uintptr(unsafe.Pointer(&dir[0])), uintptr(len(dir)))
	if n == 0 || n >= uintptr(len(dir)) {
		panic("Windows system directory unavailable")
	}
	return syscall.NewLazyDLL(filepath.Join(syscall.UTF16ToString(dir[:n]), name))
}

var (
	user   = systemDLL("user32.dll")
	ole    = systemDLL("ole32.dll")
	advapi = syscall.NewLazyDLL("advapi32.dll")
	shell  = syscall.NewLazyDLL("shell32.dll")
)

func wide(s string) *uint16 {
	p, _ := syscall.UTF16PtrFromString(s)
	return p
}

func box(text string, mode uintptr) bool {
	reply, _, _ := user.NewProc("MessageBoxW").Call(0, uintptr(unsafe.Pointer(wide(text))),
		uintptr(unsafe.Pointer(wide("OmniKVM · 安装与卸载"))), mode)
	return reply == 6 // IDYES
}

func folder(id uintptr) (string, error) {
	var path [260]uint16
	hr, _, _ := shell.NewProc("SHGetFolderPathW").Call(0, id, 0, 0, uintptr(unsafe.Pointer(&path[0])))
	dir := syscall.UTF16ToString(path[:])
	if int32(hr) < 0 || !filepath.IsAbs(dir) {
		return "", fmt.Errorf("无法获取系统文件夹（%#x）", id)
	}
	return dir, nil
}

// IShellLinkW and IPersistFile are system interfaces. No shell command,
// launcher script, or external scripting environment is required.
type guid struct {
	a    uint32
	b, c uint16
	tail [8]byte
}
type unknown struct{ methods *[21]uintptr }

func (o *unknown) release() {
	syscall.SyscallN(o.methods[2], uintptr(unsafe.Pointer(o)))
}

func shortcut(target, destination string) error {
	hr, _, _ := ole.NewProc("CoInitializeEx").Call(0, 2)
	if int32(hr) < 0 {
		return fmt.Errorf("无法初始化 Windows Shell（%#x）", uint32(hr))
	}
	defer ole.NewProc("CoUninitialize").Call()
	cid := guid{a: 0x21401, tail: [8]byte{0xc0, 0, 0, 0, 0, 0, 0, 0x46}}
	iid, fileIID := cid, cid
	iid.a = 0x214f9
	fileIID.a = 0x10b
	var link, persist *unknown
	hr, _, _ = ole.NewProc("CoCreateInstance").Call(uintptr(unsafe.Pointer(&cid)), 0, 1, uintptr(unsafe.Pointer(&iid)), uintptr(unsafe.Pointer(&link)))
	if int32(hr) < 0 {
		return fmt.Errorf("无法创建快捷方式（%#x）", uint32(hr))
	}
	defer link.release()
	hr, _, _ = syscall.SyscallN(link.methods[20], uintptr(unsafe.Pointer(link)), uintptr(unsafe.Pointer(wide(target))))
	if int32(hr) < 0 {
		return fmt.Errorf("无法设置快捷方式目标（%#x）", uint32(hr))
	}
	hr, _, _ = syscall.SyscallN(link.methods[0], uintptr(unsafe.Pointer(link)), uintptr(unsafe.Pointer(&fileIID)), uintptr(unsafe.Pointer(&persist)))
	if int32(hr) < 0 {
		return fmt.Errorf("无法获取 IPersistFile（%#x）", uint32(hr))
	}
	defer persist.release()
	hr, _, _ = syscall.SyscallN(persist.methods[6], uintptr(unsafe.Pointer(persist)), uintptr(unsafe.Pointer(wide(destination))), 1)
	if int32(hr) < 0 {
		return fmt.Errorf("无法保存快捷方式（%#x）", uint32(hr))
	}
	return nil
}

const uninstallKey = "Software\\Microsoft\\Windows\\CurrentVersion\\Uninstall\\OmniKVM-79945EDF-56C1-4BFC-B67C-8BB8E45D3072"

func ownsKey(dir string) (bool, error) {
	var h syscall.Handle
	err := syscall.RegOpenKeyEx(syscall.HKEY_CURRENT_USER, wide(uninstallKey), 0, syscall.KEY_QUERY_VALUE, &h)
	if err == syscall.ERROR_FILE_NOT_FOUND {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer syscall.RegCloseKey(h)
	var buf [512]uint16
	size := uint32(unsafe.Sizeof(buf))
	var typ uint32
	err = syscall.RegQueryValueEx(h, wide("InstallLocation"), nil, &typ, (*byte)(unsafe.Pointer(&buf[0])), &size)
	if err != nil || typ != syscall.REG_SZ || !strings.EqualFold(syscall.UTF16ToString(buf[:]), dir) {
		return false, fmt.Errorf("同名卸载信息不属于当前目录，已保留")
	}
	return true, nil
}

func settings(dir string, remove bool) error {
	owned, err := ownsKey(dir)
	if err != nil {
		return err
	}
	path := wide(uninstallKey)
	if remove {
		if !owned {
			return nil
		}
		v, _, _ := advapi.NewProc("RegDeleteKeyW").Call(syscall.HKEY_CURRENT_USER, uintptr(unsafe.Pointer(path)))
		if v != 0 {
			return syscall.Errno(v)
		}
		return nil
	}
	var h syscall.Handle
	v, _, _ := advapi.NewProc("RegCreateKeyExW").Call(syscall.HKEY_CURRENT_USER, uintptr(unsafe.Pointer(path)), 0, 0, 0, syscall.KEY_SET_VALUE, 0, uintptr(unsafe.Pointer(&h)), 0)
	if v != 0 {
		return syscall.Errno(v)
	}
	defer syscall.RegCloseKey(h)
	for _, pair := range [][2]string{
		{"InstallLocation", dir},
		{"UninstallString", fmt.Sprintf("\"%s\"", filepath.Join(dir, "Uninstall.exe"))},
		{"DisplayIcon", filepath.Join(dir, "OmniKVM.exe")},
		{"DisplayVersion", version},
		{"DisplayName", "OmniKVM"},
	} {
		value := syscall.StringToUTF16(pair[1])
		v, _, _ = advapi.NewProc("RegSetValueExW").Call(uintptr(h), uintptr(unsafe.Pointer(wide(pair[0]))), 0, syscall.REG_SZ, uintptr(unsafe.Pointer(&value[0])), uintptr(len(value)*2))
		if v != 0 {
			return syscall.Errno(v)
		}
	}
	return nil
}
