package update

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"omnikvm/internal/update/feed"
)

// Keep the Windows swap transaction independently testable. All moves are
// inside one directory. The production mover must never overwrite a file.
func swapPortable(target, source, digest string, move func(string, string) error, launch func(string, string) error) error {
	info, err := os.Lstat(target)
	if err != nil || !info.Mode().IsRegular() || !filepath.IsAbs(target) {
		return errors.New("当前程序路径无效，请从本地文件夹直接运行 OmniKVM")
	}
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp, err := os.CreateTemp(filepath.Dir(target), ".omnikvm-*.new")
	if err != nil {
		return fmt.Errorf("无法写入当前程序目录，请把 OmniKVM 移到可写文件夹后重试（%w）", err)
	}
	staged, err := tmp.Stat()
	if err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	defer func() {
		if info, err := os.Lstat(tmp.Name()); err == nil && os.SameFile(info, staged) {
			os.Remove(tmp.Name())
		}
	}()
	asset, err := feed.Inspect(io.TeeReader(in, tmp))
	if err == nil {
		err = tmp.Sync()
	}
	if e := tmp.Close(); err == nil {
		err = e
	}
	if err != nil {
		return fmt.Errorf("无法保存新版程序（%w）", err)
	}
	if asset.SHA256 != digest {
		return errors.New("新版程序复制校验失败，已保留旧版")
	}

	var id [16]byte
	rand.Read(id[:])
	token := hex.EncodeToString(id[:])
	backup := portableBackup(target, token)
	if err := move(target, backup); err != nil {
		return fmt.Errorf("无法移动旧版程序，请检查文件夹权限和文件占用（%w）", err)
	}
	if err = move(tmp.Name(), target); err == nil {
		if err = launch(target, token); err == nil {
			return nil // The child cleans up after the old process exits.
		}
		// The child has stopped. Undo the move before restoring the old
		// name. An antivirus scan can hold the image briefly after exit.
		if info, e := os.Lstat(target); e != nil || !os.SameFile(info, staged) {
			return fmt.Errorf("程序文件在更新时已改变，旧版仍保存在 %s", backup)
		}
		if e := retryMove(move, target, tmp.Name()); e != nil {
			return fmt.Errorf("新版启动失败，旧版仍保存在 %s（%w）", backup, e)
		}
	}
	if e := retryMove(move, backup, target); e != nil {
		return fmt.Errorf("还原失败，旧版仍保存在 %s（%w）", backup, e)
	}
	return fmt.Errorf("无法更新，已恢复旧版（%w）", err)
}

func retryMove(move func(string, string) error, from, to string) error {
	var err error
	for i := 0; i < 20; i++ {
		if i > 0 {
			time.Sleep(100 * time.Millisecond)
		}
		if err = move(from, to); err == nil || os.IsExist(err) {
			break
		}
	}
	return err
}

// Only a nonce is passed between the processes, never a path to delete.
func portableBackup(target, token string) string {
	if len(token) != 32 {
		return ""
	}
	if _, err := hex.DecodeString(token); err != nil {
		return ""
	}
	return filepath.Join(filepath.Dir(target), ".omnikvm-"+token+".old")
}

func removePortableBackup(path string, original os.FileInfo) {
	for i := 0; i < 20; i++ {
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() || !os.SameFile(info, original) {
			return
		}
		if os.Remove(path) == nil {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}

const restartFlag = "--omnikvm-updated"

func startPortable(target, token, version string) error {
	backup, err := os.Open(portableBackup(target, token))
	if err != nil {
		return err
	}
	defer backup.Close()
	r, w, err := os.Pipe()
	if err != nil {
		return err
	}
	defer r.Close()
	cmd := exec.Command(target, restartFlag, token)
	cmd.Stdin, cmd.Stdout = backup, w
	err = cmd.Start()
	w.Close()
	if err != nil {
		return err
	}
	// The previous instance must not exit until the child confirms its
	// version and holds a synchronization handle to this exact process.
	ready := make(chan bool, 1)
	go func() {
		data, err := io.ReadAll(io.LimitReader(r, 128))
		ready <- err == nil && string(data) == token+" "+version
	}()
	select {
	case ok := <-ready:
		if ok {
			_ = cmd.Process.Release()
			return nil
		}
	case <-time.After(15 * time.Second):
	}
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	return errors.New("新版未能确认启动或版本不符")
}
