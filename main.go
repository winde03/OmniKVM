// OmniKVM desktop entry point. Resume a previously chosen sharing role
// only after the platform has registered its desktop callbacks.
package main

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"omnikvm/internal/desk"
	"omnikvm/internal/platform"
	"omnikvm/internal/update"
	"omnikvm/internal/wire"
)

//go:embed ui
var assets embed.FS

func init() { runtime.LockOSThread() }
func main() {
	if err := run(); err != nil {
		platform.ShowError("无法启动 OmniKVM。\n" + err.Error())
	}
}

func run() error {
	if len(os.Args) == 2 && os.Args[1] == "--check-displays" {
		return json.NewEncoder(os.Stdout).Encode(platform.Screens())
	}
	if err := update.PrepareLaunch(); err != nil {
		return err
	}
	if platform.SecondInstance() {
		return nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	name, _ := os.Hostname()
	name = strings.TrimSuffix(name, ".local")
	if name == "" {
		name = runtime.GOOS
	}
	app, err := desk.New(filepath.Join(dir, "OmniKVM"), filepath.Join(home, "Downloads", "OmniKVM"), wire.Device{Name: name, OS: runtime.GOOS}, desk.Native{
		QuitForUpdate: platform.QuitForUpdate,
		Window:        windowNative(), Screens: platform.Screens, InputStatus: platform.InputStatus, Request: platform.RequestAccess,
		Enable: platform.Enable, Remote: platform.Remote,
		IdleCursor: platform.IdleCursor, Inject: platform.Inject,
		ClipboardVersion: platform.ClipboardVersion, ReadText: platform.ReadText,
		WriteText: platform.WriteText, OpenDir: platform.OpenDir,
	})
	if err != nil {
		return fmt.Errorf("无法初始化本机设置或配对身份。%w", err)
	}
	defer app.Close()
	static, err := fs.Sub(assets, "ui")
	if err != nil {
		return err
	}
	url, stop, err := app.Serve(static)
	if err != nil {
		return fmt.Errorf("无法启动本机控制面板。%w", err)
	}
	defer stop()
	platform.Run(url, app.Capture, app.Resume, func() { app.Close(); stop() })
	return nil
}
