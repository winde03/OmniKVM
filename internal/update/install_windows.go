package update

import (
	"errors"
	"fmt"
	"os"
	"syscall"

	"omnikvm/internal/update/feed"
)

// The verified release is a portable executable. Keep the user's actual
// executable name, including non-ASCII characters and shell metacharacters.
func Install(file, version, sha256Hex string) error {
	target, err := os.Executable()
	if err != nil {
		return err
	}
	return swapPortable(target, file, sha256Hex, moveExclusive, func(target, token string) error {
		return launchPortable(target, token, version, sha256Hex)
	})
}

// MoveFileW fails if the destination already exists. os.Rename would allow
// replacing a file another process created during the swap.
func moveExclusive(from, to string) error {
	src, err := syscall.UTF16PtrFromString(from)
	if err != nil {
		return err
	}
	dst, err := syscall.UTF16PtrFromString(to)
	if err != nil {
		return err
	}
	return syscall.MoveFile(src, dst)
}

func launchPortable(target, token, version, digest string) error {
	// Verify the installed image again while denying writes and renames
	// until CreateProcess has mapped it and the child has acknowledged it.
	path, err := syscall.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	handle, err := syscall.CreateFile(path, syscall.GENERIC_READ, syscall.FILE_SHARE_READ,
		nil, syscall.OPEN_EXISTING, syscall.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return err
	}
	image := os.NewFile(uintptr(handle), target)
	defer image.Close()
	asset, err := feed.Inspect(image)
	if err != nil || asset.SHA256 != digest {
		return errors.New("启动前程序校验失败")
	}
	return startPortable(target, token, version)
}

// PrepareLaunch must run before the named single-instance mutex is opened.
// Stdin is an inherited handle to the backup, so command line input alone
// cannot authorize removal. The parent is alive until stdout signals ready.
func PrepareLaunch() error {
	if len(os.Args) < 2 || os.Args[1] != restartFlag {
		return nil
	}
	invalid := errors.New("更新交接失败，请重新打开 OmniKVM")
	if len(os.Args) != 3 || Version == "" {
		return invalid
	}
	target, err := os.Executable()
	if err != nil {
		return err
	}
	token := os.Args[2]
	backup := portableBackup(target, token)
	original, err := os.Stdin.Stat()
	if err != nil || !original.Mode().IsRegular() {
		return invalid
	}
	info, err := os.Lstat(backup)
	if err != nil || !info.Mode().IsRegular() || !os.SameFile(info, original) {
		return invalid
	}
	out, err := os.Stdout.Stat()
	if err != nil || out.Mode()&os.ModeNamedPipe == 0 {
		return invalid
	}
	parent, err := syscall.OpenProcess(syscall.SYNCHRONIZE, false, uint32(os.Getppid()))
	if err != nil {
		return invalid
	}
	defer syscall.CloseHandle(parent)
	os.Stdin.Close()
	_, err = fmt.Fprint(os.Stdout, token+" "+Version)
	os.Stdout.Close()
	if err != nil {
		return invalid
	}
	if result, err := syscall.WaitForSingleObject(parent, 30000); err != nil || result != syscall.WAIT_OBJECT_0 {
		return errors.New("旧版尚未退出，请退出托盘中的 OmniKVM 后重新打开")
	}
	removePortableBackup(backup, original)
	return nil
}
