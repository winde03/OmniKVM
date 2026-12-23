<div align="center">
  <img src="docs/images/icon.png" width="88" height="88" alt="">
  <h1>OmniKVM</h1>
  <p><strong>Use one keyboard and mouse across Mac and Windows. Drag individual Windows apps onto your Mac.</strong></p>
  <p>0.3.2 preview · macOS 12+ · Windows x64 · <a href="LICENSE">MIT</a></p>
  <p><a href="https://github.com/winde03/OmniKVM/releases/tag/v0.3.2">Download preview</a> · <a href="README.md">简体中文</a> · <a href="#quick-start">Quick start</a> · <a href="#build-from-source">Build from source</a></p>
</div>

![Drag Notepad to the edge of the Windows display, type in the Mac view, then close the view while the original stays open.](docs/images/window-drag.gif)

*Illustrated walkthrough. The app and its files stay on Windows. A borderless window on the Mac displays the selected app and sends clicks, scrolling and committed text back to it.*

## Download 0.3.2

| Platform | File | Installation |
| --- | --- | --- |
| macOS 12+, Apple silicon or Intel | [OmniKVM.pkg](https://github.com/winde03/OmniKVM/releases/download/v0.3.2/OmniKVM.pkg) | Open the package and launch OmniKVM from Applications |
| Windows x64 | [OmniKVM.exe](https://github.com/winde03/OmniKVM/releases/download/v0.3.2/OmniKVM.exe) | Exit the previous version from the tray and run the portable executable |

**Preview builds.** The Mac app is ad hoc signed. The installer is unsigned and has not been notarized. The Windows executable is unsigned. Review the [release notes and checksums](https://github.com/winde03/OmniKVM/releases/tag/v0.3.2) before installing. A Mac update may require renewed control permission.

## Quick start

Connect both computers to the same trusted LAN. Either platform can host keyboard and mouse sharing. For individual windows, use **0.3.2 on both computers**, with the **Mac as host and Windows as client**. The app currently uses Chinese UI labels.

1. On the Mac, select **主机** (host) and grant the requested control permission. On Windows, select **从控** (client), choose the Mac and request pairing. Compare the eight-digit codes and confirm on both computers.
2. Open **屏幕** (screens) on the Mac. Drag the displays into the same arrangement as your desk. Test the pointer in both directions across the shared edge.
3. On Windows, go to **设备** (devices) → **允许窗口拖到 Mac** (allow window sharing). Verify the host and select **允许本次连接** (allow for this connection).
4. Move the Mac pointer onto Windows. Drag a Notepad window by its title bar and release at the screen edge leading to the Mac. Click in the Mac view and type. The original document updates on Windows.

For a maximized window or custom title bar, point to the foreground app on Windows and press **Control + Option + W**.

> **Return control to the host** with `Control + Option + Esc` on a Mac host or `Ctrl + Alt + Esc` on a Windows host.

## Three examples

The screenshots below show the actual interface with sample devices, documents and latency values.

### Arrange displays of different heights

Move each display to match its physical position. Green lines mark paths between computers. The operating system handles movement between displays on the same computer. OmniKVM remembers the layout and reconnects to paired devices when restarted.

[![Three Mac monitors, including one in portrait orientation, below a Windows monitor](docs/images/layout.png)](docs/images/layout.png)

### Keep several apps open

Share up to **four windows** at a time. Click in a view to request focus on Windows. Only one window receives keyboard input at a time. In **设备**, click **显示** to bring a Mac view back to the front.

[![The devices panel lists two shared windows, each with independent controls](docs/images/windows.png)](docs/images/windows.png)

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
- Only the selected client area is streamed, without audio. Separate menus, dialogs, elevated windows, protected content and some GPU-rendered apps may be unavailable. Capture is capped at 30 fps in the foreground and 6 fps in the background.
- Automated tests cover simulated peers, handoffs, input ownership and independent closure. Windows desktop behavior, QQ text input and latency still need testing on physical devices.

## Build from source

Use a Mac with Xcode command line tools, Swift, Go 1.25 or newer, and Python 3.

```sh
git clone https://github.com/winde03/OmniKVM.git
cd OmniKVM
go test -race ./...
bash scripts/build.sh all
```

Find `OmniKVM.pkg` (Apple silicon and Intel) and `OmniKVM.exe` (portable, Windows x64) in `dist/OmniKVM-0.3.2/`. By default the Mac app is ad hoc signed, the installer is not notarized and the Windows executable is unsigned.

See the [developer notes](docs/DEVELOPMENT.md) and [installation guide](OmniKVM-安装指南.md) in Chinese. When filing an issue, include both OS versions, device roles, screen layout and steps to reproduce. Remove private keys, pairing data and personal content.

## License

[MIT License](LICENSE) · Copyright © 2026 winde03
