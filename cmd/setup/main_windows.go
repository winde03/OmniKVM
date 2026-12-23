// OmniKVM's current-user Windows installer doubles as the uninstaller.
// It never requests elevation and never traverses or removes user data.
package main

import (
	"crypto/sha256"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"
)

//go:embed payload
var payload embed.FS

const (
	version = "0.1.0"
	product = "OmniKVM-79945EDF-56C1-4BFC-B67C-8BB8E45D3072"
	receipt = "OmniKVM.install.json"
	confirm = 0x24
	warning = 0x30
	info    = 0x40
)

type manifest struct {
	Product string
	Hash    map[string]string
}

func digest(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }

// Accept only regular files. Names and directories always come from our code,
// never from a previous installation's manifest.
func readFile(path string) ([]byte, error) {
	fi, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() || fi.Size() > 128<<20 {
		return nil, fmt.Errorf("保留已有文件：%s", path)
	}
	return os.ReadFile(path)
}

func check(path, hash string) ([]byte, error) {
	data, err := readFile(path)
	if err != nil {
		return nil, err
	}
	if data != nil && (hash == "" || digest(data) != hash) {
		return nil, fmt.Errorf("已有文件不属于本次安装或已被修改，未覆盖：%s", path)
	}
	return data, nil
}

func atomicWrite(path string, data []byte, replace bool) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "OmniKVM-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if replace {
		return os.Rename(tmp.Name(), path)
	}
	return syscall.MoveFile(wide(tmp.Name()), wide(path))
}

type entry struct {
	name, path string
}

func links() ([]entry, []string) {
	var out []entry
	var warnings []string
	for _, f := range []struct {
		name string
		id   uintptr
	}{{"桌面", 0x10}, {"开始菜单", 2}} {
		dir, err := folder(f.id)
		if err != nil {
			warnings = append(warnings, "无法访问"+f.name)
			continue
		}
		out = append(out, entry{f.name, filepath.Join(dir, "OmniKVM.lnk")})
	}
	return out, warnings
}

func linkBytes(target string) ([]byte, error) {
	tmp, err := os.MkdirTemp("", "OmniKVM-")
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp)
	name := filepath.Join(tmp, "OmniKVM.lnk")
	defer os.Remove(name)
	if err := shortcut(target, name); err != nil {
		return nil, err
	}
	return os.ReadFile(name)
}

type setup struct {
	dir, app, uninstaller, marker string
	current                       manifest
	prior                         []byte
}

func (s setup) install(self string) (err error) {
	app, err := payload.ReadFile("payload/OmniKVM.exe")
	if err != nil || len(app) < 2 || string(app[:2]) != "MZ" {
		return errors.New("安装包缺少 OmniKVM.exe，请重新获取完整安装包。")
	}
	uninstaller, err := os.ReadFile(self)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(s.dir, 0755); err != nil {
		return err
	}
	next := manifest{product, make(map[string]string)}
	var undo []func() error
	defer func() {
		if err != nil {
			for i := len(undo) - 1; i >= 0; i-- {
				err = errors.Join(err, undo[i]())
			}
		}
	}()
	write := func(e entry, data []byte) error {
		before, err := check(e.path, s.current.Hash[e.name])
		if err != nil {
			return err
		}
		if err = atomicWrite(e.path, data, before != nil); err != nil {
			return err
		}
		next.Hash[e.name] = digest(data)
		undo = append(undo, func() error {
			if _, err := check(e.path, next.Hash[e.name]); err != nil {
				return err
			}
			if before == nil {
				return os.Remove(e.path)
			}
			return atomicWrite(e.path, before, true)
		})
		return nil
	}
	if err = write(entry{"app", s.app}, app); err != nil {
		return err
	}
	if err = write(entry{"uninstall", s.uninstaller}, uninstaller); err != nil {
		return err
	}
	shortcuts, warnings := links()
	if data, linkErr := linkBytes(s.app); linkErr == nil {
		for _, e := range shortcuts {
			if writeErr := write(e, data); writeErr != nil {
				next.Hash[e.name] = s.current.Hash[e.name]
				warnings = append(warnings, e.name+"快捷方式未更新，"+writeErr.Error())
			}
		}
	} else {
		for _, e := range shortcuts {
			next.Hash[e.name] = s.current.Hash[e.name]
		}
		warnings = append(warnings, linkErr.Error())
	}
	encoded, err := json.Marshal(next)
	if err != nil {
		return err
	}
	if err = atomicWrite(s.marker, encoded, s.prior != nil); err != nil {
		return err
	}
	if registryErr := settings(s.dir, false); registryErr != nil {
		warnings = append(warnings, "无法注册卸载项。可手动运行 "+s.uninstaller+"。\n"+registryErr.Error())
	}
	if len(warnings) != 0 {
		box(strings.Join(warnings, "\n"), warning)
	}
	if box("OmniKVM 已安装。\n\n关闭面板后程序在通知区域运行。双击托盘图标重新打开，右键选择“退出”可停止运行。\n\n现在打开 OmniKVM 吗？", confirm) {
		cmd := exec.Command(s.app)
		cmd.Dir = s.dir
		if launchErr := cmd.Start(); launchErr != nil {
			box("无法启动程序："+launchErr.Error(), warning)
		} else {
			_ = cmd.Process.Release()
		}
	}
	return nil
}

func (s setup) uninstall() error {
	if s.prior == nil {
		return errors.New("缺少原始安装记录。为保护已有文件，已取消卸载。")
	}
	if _, err := check(s.uninstaller, s.current.Hash["uninstall"]); err != nil {
		return err
	}
	app, err := check(s.app, s.current.Hash["app"])
	if err != nil {
		return err
	}
	if app != nil {
		if err = os.Remove(s.app); err != nil {
			return err
		}
	}
	shortcuts, warnings := links()
	for _, e := range shortcuts {
		if s.current.Hash[e.name] == "" {
			continue
		}
		data, err := check(e.path, s.current.Hash[e.name])
		if err == nil && data != nil {
			err = os.Remove(e.path)
		}
		if err != nil {
			warnings = append(warnings, "已保留"+e.name+"快捷方式。")
		}
	}
	if err = settings(s.dir, true); err != nil {
		warnings = append(warnings, err.Error())
	}
	// Windows may keep our own image mapped until process exit. Move it to a
	// unique temporary directory on the same volume for normal temp cleanup.
	tmp, tmpErr := os.MkdirTemp("", "OmniKVM-")
	if tmpErr == nil {
		defer os.Remove(tmp)
		moved := filepath.Join(tmp, "Uninstall.exe")
		tmpErr = os.Rename(s.uninstaller, moved)
		if tmpErr == nil {
			defer os.Remove(moved)
		}
	}
	if tmpErr != nil {
		warnings = append(warnings, "本窗口关闭后可手动删除 "+s.uninstaller)
	}
	if err = os.Remove(s.marker); err != nil {
		warnings = append(warnings, err.Error())
	}
	_ = os.Remove(s.dir) // only succeeds if empty
	if len(warnings) > 0 {
		box(strings.Join(warnings, "\n"), warning)
	}
	box("已卸载 OmniKVM。配对信息、偏好设置和接收的文件均已保留。", info)
	return nil
}

func run() error {
	local, err := folder(0x1c)
	if err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	dir := filepath.Join(local, "Programs", "OmniKVM")
	if fi, statErr := os.Lstat(dir); statErr == nil && !fi.IsDir() {
		return fmt.Errorf("目标路径不是普通目录：%s", dir)
	} else if statErr != nil && !os.IsNotExist(statErr) {
		return statErr
	}
	s := setup{dir: dir, app: filepath.Join(dir, "OmniKVM.exe"), uninstaller: filepath.Join(dir, "Uninstall.exe"), marker: filepath.Join(dir, receipt)}
	remove := strings.EqualFold(filepath.Clean(self), s.uninstaller)
	s.prior, err = readFile(s.marker)
	if err != nil {
		return err
	}
	if s.prior != nil && (json.Unmarshal(s.prior, &s.current) != nil || s.current.Product != product) {
		return fmt.Errorf("已有其他安装记录，已取消操作：%s", s.marker)
	}
	prompt := "将 OmniKVM " + version + " 安装到当前用户的目录？\n\n" + dir + "\n\n将创建桌面和开始菜单快捷方式，保留已有设置。"
	if remove {
		prompt = "卸载 OmniKVM 及其快捷方式？\n\n" + dir + "\n\n配对信息、偏好设置和接收的文件都会保留。"
	}
	if !box(prompt, confirm) {
		return nil
	}
	if hwnd, _, _ := user.NewProc("FindWindowW").Call(uintptr(unsafe.Pointer(wide("OmniKVM.Receiver.Tray.v1"))), 0); hwnd != 0 {
		return errors.New("OmniKVM 正在运行，请右键单击通知区域的 OmniKVM 图标，选择“退出”后重试。")
	}
	if remove {
		return s.uninstall()
	}
	return s.install(self)
}

func main() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	mutex, _, err := syscall.NewLazyDLL("kernel32.dll").NewProc("CreateMutexW").Call(0, 0, uintptr(unsafe.Pointer(wide("Local\\OmniKVM.Setup.v1"))))
	if mutex == 0 || err == syscall.ERROR_ALREADY_EXISTS {
		box("无法启动安装程序，请确认没有其他安装窗口在运行。", warning)
		return
	}
	defer syscall.CloseHandle(syscall.Handle(mutex))
	if err := run(); err != nil {
		box("操作未完成\n\n"+err.Error(), warning)
	}
}
