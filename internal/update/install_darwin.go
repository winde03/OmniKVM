package update

/*
#include <stdio.h>
#include <stdlib.h>
static int exchangeBundles(const char *left, const char *right) {
    return renamex_np(left, right, RENAME_SWAP);
}
*/
import "C"

import (
	"debug/macho"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"unsafe"

	"omnikvm/internal/update/feed"
)

const (
	macApp = "/Applications/OmniKVM.app"
	macBin = "/Contents/MacOS/OmniKVM"
)

func PrepareLaunch() error { return nil }

// Only the installed application may update itself. Never let a development
// binary, a translocated copy or a renamed app replace another installation.
func Install(file, version, sha256Hex string) error {
	exe, err := os.Executable()
	if err != nil || exe != macApp+macBin {
		return errors.New("请从「应用程序」启动 OmniKVM 后重试更新")
	}
	original, err := os.Stat(macApp)
	if err != nil || !original.IsDir() || !macBundleOK(macApp, Version) {
		return errors.New("本机应用已更改，请重新启动 OmniKVM 后再更新")
	}

	dir, err := os.MkdirTemp("", "OmniKVM-update-")
	if err != nil {
		return errors.New("无法创建更新目录，请检查可用磁盘空间")
	}
	defer os.RemoveAll(dir)
	staged, err := stageMac(dir, file, version, sha256Hex)
	if err != nil {
		return err
	}
	current, err := os.Stat(macApp)
	if err != nil || !os.SameFile(original, current) {
		return errors.New("本机应用已被替换，请重新启动 OmniKVM")
	}

	// Installer normally owns the app as root. Do not circumvent ownership
	// restrictions or leave a protected backup that this user cannot remove.
	if current.Sys().(*syscall.Stat_t).Uid == uint32(os.Geteuid()) {
		err = replaceMac(macApp, staged, restartMac)
		if err == nil || !(errors.Is(err, os.ErrPermission) || errors.Is(err, syscall.EXDEV) || errors.Is(err, syscall.ENOTSUP)) {
			return err
		}
	}
	if err := exec.Command("/usr/bin/osascript", "-e", authorizeMac, privilegedMac, filepath.Join(dir, feed.Mac), sha256Hex).Run(); err != nil {
		return errors.New("系统安装已取消或失败，请确认管理员授权后重试")
	}
	if !macBundleOK(macApp, version) {
		return errors.New("未能验证新安装的 OmniKVM，请从发布页重新下载安装包")
	}
	return restartMac(macApp)
}

// Hash the exact private copy that will be expanded, including when the
// original download had to wait for an active transfer or session to end.
func stageMac(dir, file, version, digest string) (string, error) {
	in, err := os.Open(file)
	if err != nil {
		return "", feed.ErrInvalid
	}
	defer in.Close()
	pkg := filepath.Join(dir, feed.Mac)
	out, err := os.OpenFile(pkg, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", errors.New("无法保存 Mac 安装包")
	}
	asset, err := feed.Inspect(io.TeeReader(in, out))
	if out.Close() != nil || err != nil || asset.SHA256 != digest {
		return "", feed.ErrInvalid
	}
	expanded := filepath.Join(dir, "expanded")
	if exec.Command("/usr/sbin/pkgutil", "--expand-full", pkg, expanded).Run() != nil {
		return "", errors.New("无法展开 Mac 安装包，请检查可用磁盘空间")
	}
	app := filepath.Join(expanded, "OmniKVM-component.pkg", "Payload", "OmniKVM.app")
	if !macBundleOK(app, version) {
		return "", feed.ErrInvalid
	}
	return app, nil
}

func macBundleOK(app, version string) bool {
	exe := app + macBin
	// The normal macOS temporary path starts with /var, a symlink. Allow
	// that prefix, but not a redirected bundle, executable or Contents.
	parent, err := filepath.EvalSymlinks(filepath.Dir(app))
	if err != nil {
		return false
	}
	real, err := filepath.EvalSymlinks(exe)
	if err != nil || real != filepath.Join(parent, filepath.Base(app))+macBin {
		return false
	}
	data, err := exec.Command("/usr/bin/plutil", "-convert", "json", "-o", "-", app+"/Contents/Info.plist").Output()
	var info struct{ CFBundleIdentifier, CFBundleShortVersionString, CFBundleExecutable string }
	if err != nil || json.Unmarshal(data, &info) != nil || info.CFBundleIdentifier != "cn.omnikvm.desktop" ||
		info.CFBundleExecutable != "OmniKVM" || info.CFBundleShortVersionString != version {
		return false
	}
	f, err := macho.OpenFat(exe)
	if err != nil {
		return false
	}
	defer f.Close()
	var arm, intel bool
	for _, arch := range f.Arches {
		arm = arm || arch.Cpu == macho.CpuArm64
		intel = intel || arch.Cpu == macho.CpuAmd64
	}
	return arm && intel && exec.Command("/usr/bin/codesign", "--verify", "--strict", "--all-architectures", app).Run() == nil
}

func exchangeMac(a, b string) error {
	left, right := C.CString(a), C.CString(b)
	defer C.free(unsafe.Pointer(left))
	defer C.free(unsafe.Pointer(right))
	if n, err := C.exchangeBundles(left, right); n != 0 {
		return err
	}
	return nil
}

// Both paths remain present throughout the swap. If the restart helper
// cannot start, roll back while the previous process is still running.
func replaceMac(app, staged string, start func(string) error) error {
	if err := exchangeMac(app, staged); err != nil {
		return err
	}
	if err := start(app); err != nil {
		if exchangeMac(app, staged) != nil {
			return errors.New("新版已安装，请手动重新打开 OmniKVM")
		}
		return errors.New("无法自动重启，已恢复原版本")
	}
	return nil
}

// The system authorization dialog can remain open indefinitely. Copy again
// inside a root-only temporary directory and verify the signed digest AFTER
// authorization. Pass all inputs as quoted positional arguments, never code.
const authorizeMac = `on run argv
set cmd to "/usr/bin/env -i PATH=/usr/bin:/bin:/usr/sbin:/sbin /bin/sh -c " & quoted form of (item 1 of argv) & " OmniKVM " & quoted form of (item 2 of argv) & " " & quoted form of (item 3 of argv)
do shell script cmd with prompt "安装已验证的 OmniKVM 更新" with administrator privileges
end run`

const privilegedMac = `set -eu
umask 077
dir=$(/usr/bin/mktemp -d /private/tmp/OmniKVM.XXXXXXXX)
trap '/bin/rm -rf "$dir"' EXIT
pkg="$dir/OmniKVM.pkg"
/bin/cat "$1" > "$pkg"
digest=$(/usr/bin/shasum -a 256 "$pkg")
[ "${digest%% *}" = "$2" ] || exit 1
/usr/sbin/installer -pkg "$pkg" -target /
`

// NSApplication handles a normal quit after Install returns. Wait for process
// exit rather than guessing how long its cleanup takes. Refuse to launch a
// different binary if the installation changed during that interval.
const relaunchMac = `set -eu
n=0
while kill -0 "$1" 2>/dev/null; do
    n=$((n+1))
    [ "$n" -le 200 ] || exit 1
    /bin/sleep 0.1
done
[ "$(/usr/bin/stat -f '%d:%i' "$2/Contents/MacOS/OmniKVM")" = "$3" ] || exit 1
exec /usr/bin/open "$2"
`

func restartMac(app string) error {
	info, err := os.Stat(app + macBin)
	if err != nil {
		return errors.New("找不到新版 OmniKVM")
	}
	st := info.Sys().(*syscall.Stat_t)
	child := exec.Command("/bin/sh", "-c", relaunchMac, "OmniKVM", strconv.Itoa(os.Getpid()), app, fmt.Sprintf("%d:%d", st.Dev, st.Ino))
	if child.Start() != nil {
		return errors.New("新版已安装，请手动重新打开 OmniKVM")
	}
	_ = child.Process.Release()
	return nil
}
