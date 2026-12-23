package platform

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"unsafe"
)

// Use the system Explorer, not an executable beside the portable app or in
// PATH. Pass the directory as one argument, including spaces and non-ASCII.
func startExplorer(path string) error {
	var dir [syscall.MAX_PATH]uint16
	n, _, err := kernel32.NewProc("GetSystemWindowsDirectoryW").Call(
		uintptr(unsafe.Pointer(&dir[0])), uintptr(len(dir)))
	if n == 0 {
		return err
	}
	if n >= uintptr(len(dir)) {
		return errors.New("系统目录路径过长")
	}
	root := syscall.UTF16ToString(dir[:n])
	if !filepath.IsAbs(root) {
		return errors.New("系统目录无效")
	}
	cmd := exec.Command(filepath.Join(root, "explorer.exe"), path)
	if err := cmd.Start(); err != nil {
		return err
	}
	// Explorer may reuse an existing window or stay alive indefinitely.
	_ = cmd.Process.Release()
	return nil
}

func OpenDir(path string) error {
	return openFolder(path, startExplorer, shellOpen)
}

func openFolder(path string, launch func(string) error, fallback func(string) bool) error {
	if !filepath.IsAbs(path) {
		return errors.New("文件夹路径无效")
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("接收路径被同名文件占用")
	}
	if err := launch(path); err != nil && !fallback(path) {
		return fmt.Errorf("资源管理器启动失败，系统备用方式也未能打开（%w）", err)
	}
	return nil
}
