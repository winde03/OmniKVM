<div align="center">
  <img src="docs/images/icon.png" width="88" height="88" alt="">
  <h1>OmniKVM</h1>
  <p><strong>Use one keyboard and mouse across Mac and Windows. Drag individual Windows apps onto your Mac.</strong></p>
  <p>0.3.4 preview · macOS 12+ · Windows x64 · <a href="LICENSE">MIT</a></p>
  <p><a href="https://github.com/winde03/OmniKVM/releases/tag/v0.3.4">Download preview</a> · <a href="README.md">简体中文</a> · <a href="#quick-start">Quick start</a> · <a href="#build-from-source">Build from source</a></p>
</div>

![Drag Notepad to the edge of the Windows display, type in the Mac view, then close the view while the original stays open.](docs/images/window-drag.gif)

*Illustrated walkthrough. The app and its files stay on Windows. A borderless window on the Mac displays the selected app and sends clicks, scrolling and committed text back to it.*

## Download 0.3.4

| Platform | File | Installation |
| --- | --- | --- |
| macOS 12+, Apple silicon or Intel | [OmniKVM.pkg](https://github.com/winde03/OmniKVM/releases/download/v0.3.4/OmniKVM.pkg) | Open the package and launch OmniKVM from Applications |
| Windows x64 | [OmniKVM.exe](https://github.com/winde03/OmniKVM/releases/download/v0.3.4/OmniKVM.exe) | Exit the previous version from the tray and run the portable executable |

**Preview builds.** The Mac app is ad hoc signed. The installer is unsigned and has not been notarized. The Windows executable is unsigned. Review the [release notes and checksums](https://github.com/winde03/OmniKVM/releases/tag/v0.3.4) before installing. A Mac update may require renewed control permission.

### Automatic updates

Install 0.3.4 manually on each computer once if upgrading from 0.3.3 or earlier. Both apps then check this repository at startup and every six hours, including preview releases. In **设备 → 软件更新** (Devices → Software update), check the version, view download progress or turn off automatic updates.

OmniKVM verifies the signed release manifest and download, waits for input to return to the host, all shared windows to close and transfers to finish, then counts down ten seconds before installing and restarting. You can cancel during download or while waiting. macOS may ask for administrator approval. Keep the portable Windows app in a writable folder.

## Quick start

Connect both computers to the same trusted LAN. Either platform can host keyboard and mouse sharing. For individual windows, use **0.3.4 on both computers**, with the **Mac as host and Windows as client**. The app currently uses Chinese UI labels.

1. On the Mac, select **主机** (host) and grant the requested control permission. On Windows, select **从控** (client), choose the Mac and request pairing. Compare the eight-digit codes and confirm on both computers.
2. Open **屏幕** (screens) on the Mac. Drag the displays into the same arrangement as your desk. Test the pointer in both directions across the shared edge.
3. On Windows, go to **设备** (devices) → **允许窗口拖到 Mac** (allow window sharing). Verify the host and select **允许本次连接** (allow for this connection).
4. Move the Mac pointer onto Windows. Drag a Notepad window by its title bar and release at the screen edge leading to the Mac. Click in the Mac view and type. The original document updates on Windows.

For a maximized window or custom title bar, point to the foreground app on Windows and press **Control + Option + W**.

> **Return control to the host** with `Control + Option + Esc` on a Mac host or `Ctrl + Alt + Esc` on a Windows host.

## Three examples

The screenshots below show the actual interface with sample devices, windows, latencies, frame rates and update progress.

### Arrange displays of different heights

Move each display to match its physical position. Green lines mark paths between computers. The operating system handles movement between displays on the same computer. OmniKVM remembers the layout and reconnects to paired devices when restarted.

[![Three Mac monitors, including one in portrait orientation, below a Windows monitor](docs/images/layout.png)](docs/images/layout.png)

### Stream a game alongside a document

Share up to **four windows** at a time. Click in a view to request focus on Windows. Only one window receives keyboard input at a time. In **设备**, click **显示** to bring a Mac view back to the front.

On the Mac, open **设备 → Windows 浮窗** and choose a mode for each view. For games, try a windowed or borderless game in the Windows foreground and select **游戏流畅**.

| Mode | Behavior | Windows foreground / background |
| --- | --- | --- |
| 自动 (Auto, default) | Adapts to motion and restores detail when the picture settles | Targets 60 fps in motion / up to 6 fps |
| 游戏流畅 (Smooth) | Prioritizes fresh frames and may lower resolution and image quality | Targets 60 fps / up to 30 fps |
| 清晰 (Sharp) | Prefers lossless images for text, chat and code | Up to 30 fps / up to 6 fps |

**接收 FPS** counts images received on the Mac in the past second. A still view may show about 1 fps. The game has its own rendering rate. Capture, encoding, network throughput and display performance all affect the experience.

[![Example device panel with Notepad in Auto and a racing game in Smooth, each with a receive rate](docs/images/windows.png)](docs/images/windows.png)

| Action | How |
| --- | --- |
| Move a view | Drag the top edge or hold `Option` and drag anywhere |
| Resize or pin | Drag an edge to resize, press `⌘0` for native pixels or `Option + right-click` for options |
| Close just the Mac view | Hover at the top and click the red × or press `⌘W`. Other views and the Windows app stay open |
| Close the Windows original | The matching Mac view closes. Hiding to the tray ends sharing, while minimizing to the taskbar pauses the picture |
| Revoke permission | Turn off **允许窗口拖到 Mac** on Windows. Disconnecting also clears permission |

### Transfer files and copy text

Choose a destination in **文件** (files) and drop the files into the panel. The recipient has two minutes to accept. Each file can be up to 100 GiB. The host relays transfers between clients. For plain text, enable **自动同步剪贴板** on both devices. Disable clipboard sync before copying sensitive data.

[![The files panel shows the destination directory and transfer history](docs/images/files.png)](docs/images/files.png)

Click **打开接收目录** to open the destination folder. The defaults are `~/Downloads/OmniKVM` on Mac and `%USERPROFILE%\Downloads\OmniKVM` on Windows.

## Preview limitations

- Window sharing requires fresh permission after each reconnect. Previously selected windows can remain visible on the Mac while in the background on Windows.
- Windows may deny an activation request. Bring the app to the foreground on Windows and click in the Mac view again. Undelivered text is never automatically replayed. Verify the recipient before sending a message.
- Only the selected client area is streamed, without audio. Separate menus, dialogs, elevated windows, protected content and some GPU-rendered apps may be unavailable. Try windowed mode if exclusive fullscreen capture fails.
- Automated tests cover simulated peers, handoffs, input ownership and independent closure. Windows desktop behavior, QQ text input and latency still need testing on physical devices.

## Build from source

Use a Mac with Xcode command line tools, Swift, Go 1.25 or newer, and Python 3.

```sh
git clone https://github.com/winde03/OmniKVM.git
cd OmniKVM
go test -race ./...
bash scripts/build.sh all
```

Find `OmniKVM.pkg` (Apple silicon and Intel) and `OmniKVM.exe` (portable, Windows x64) in `dist/OmniKVM-0.3.4/`. By default the Mac app is ad hoc signed, the installer is not notarized and the Windows executable is unsigned.

See the [developer notes](docs/DEVELOPMENT.md) and [installation guide](OmniKVM-安装指南.md) in Chinese. When filing an issue, include both OS versions, device roles, screen layout and steps to reproduce. Remove private keys, pairing data and personal content.

## License

[MIT License](LICENSE) · Copyright © 2026 winde03
