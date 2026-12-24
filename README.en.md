<div align="center">
  <img src="docs/images/icon.png" width="88" height="88" alt="">
  <h1>OmniKVM</h1>
  <p><strong>Use one keyboard and mouse across Mac and Windows. Drag individual Windows apps onto your Mac.</strong></p>
  <p>0.4.1 preview · macOS 12+ · Windows x64 · <a href="LICENSE">MIT</a></p>
  <p><a href="https://github.com/winde03/OmniKVM/releases/tag/v0.4.1">Download preview</a> · <a href="README.md">简体中文</a> · <a href="#quick-start">Quick start</a> · <a href="#build-from-source">Build from source</a></p>
</div>

![Drag Notepad to the edge of the Windows display, type in the Mac view, then close the view while the original stays open.](docs/images/window-drag.gif)

*Illustrated walkthrough. The app and its files stay on Windows. A borderless window on the Mac displays the selected app and sends clicks, scrolling and committed text back to it.*

## Download 0.4.1

| Platform | File | Installation |
| --- | --- | --- |
| macOS 12+, Apple silicon or Intel | [OmniKVM.pkg](https://github.com/winde03/OmniKVM/releases/download/v0.4.1/OmniKVM.pkg) | Open the package and launch OmniKVM from Applications |
| Windows x64 | [OmniKVM.exe](https://github.com/winde03/OmniKVM/releases/download/v0.4.1/OmniKVM.exe) | Exit the previous version from the tray and run the portable executable |

**Preview builds.** The Mac app is ad hoc signed. The installer is unsigned and has not been notarized. The Windows executable is unsigned. Review the [release notes and checksums](https://github.com/winde03/OmniKVM/releases/tag/v0.4.1) before installing. A Mac update may require renewed control permission.

### Automatic updates

**Already on 0.3.4 or 0.4.0?** Open **设备 → 软件更新 → 检查更新** (Devices → Software update → Check for updates) on each computer to try the updater. When automatic updates are enabled, both apps also check this repository at startup and every six hours, including preview releases. Install the files above manually if upgrading from 0.3.3 or earlier.

OmniKVM verifies the signed release manifest and download, waits for input to return to the host, all shared windows to close and transfers to finish, then counts down ten seconds before installing and restarting. You can cancel during download or while waiting. macOS may ask for administrator approval. Keep the portable Windows app in a writable folder.

## Quick start

Connect both computers to the same trusted LAN. Either platform can host keyboard and mouse sharing. For game keyboard controls, use **0.4.1 on both computers**, with the **Mac as host and Windows as client**. The app currently uses Chinese UI labels.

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

Share up to **four independent windows**. On the Mac, open **设备 → Windows 浮窗** (Devices → Windows views). Set the game to **游戏流畅** (Game), select **清晰** (Sharp) for text, and leave other windows on **自动** (Auto).

1. Once Windows grants permission, enable **新浮窗默认游戏模式** (Start new views in game mode) in **游戏串流** (Game streaming) on the Mac. Drag over a windowed or borderless game. For an existing view, pick its name in the same panel.
2. Start with **1080p, 60 fps, 35 Mbps and automatic codec selection**. **应用到窗口** (Apply to window) switches the selected view to game mode and saves the settings as defaults. Pick **新浮窗默认值** to change only the defaults.
3. Keep the game in the foreground on Windows and left-click inside its Mac view. Hold an arrow key or WASD, then press and release Space while continuing to move. Game mode enables physical key events by default. **Option + right-click → 游戏按键** (Game keys) toggles this independently for each view. Turn it off and click the chat box again to use the Mac input method.
4. Move around in the game. Check the actual capture method, codec, transport, resolution and receive rate below the window name. If motion looks blurry and there is network headroom, gradually raise the bitrate. If it stutters, try a lower resolution or frame rate.

[![Game streaming controls with Notepad in Auto and a racing game showing hardware codec status and receive rate](docs/images/game.png)](docs/images/game.png)

*The screenshot uses simulated frame rates, bitrates and timings. Performance in a live Windows game has yet to be measured.*

| Setting | Options |
| --- | --- |
| Resolution limit | 720p, 1080p, 2K, 4K, or native up to 4096 × 2160. Keeps the aspect ratio and never upscales |
| Target frame rate | 30, 60, 90 or 120 fps |
| Target bitrate | 10–150 Mbps |
| Video codec | Auto, H.264 or HEVC (H.265) |

**Which keys work?** The Mac sends separate press and release events for arrows, letters, numbers, Space, Shift, Control and function keys. Leaving the view releases held keys. Command and Option stay on the Mac. Some games may reject simulated input even in the foreground.

**How does video travel?** Game mode prefers Windows Graphics Capture (WGC) for the selected window, a Media Foundation hardware encoder on Windows and a VideoToolbox hardware decoder on the Mac. Delta frames prefer SRTP over UDP. Keyframes, input and control messages travel over TLS. Video can fall back to TLS if UDP is unavailable or frames are lost. Capture can fall back to PrintWindow. If hardware encoding or decoding fails, the panel shows the reason for switching to image streaming.

**What happens when another window covers the game?** Click a Mac view to switch control. For a covered or background window, OmniKVM checks the window handle (HWND) and process ID (PID) before directing mouse events and text to the corresponding control. Bring the app to the Windows foreground and click again before using shortcuts. Games using Raw Input may ignore background input.

| Action | How |
| --- | --- |
| Find a covered Mac view | Click **显示** next to the window in **设备** |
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

- Window sharing requires fresh permission after each reconnect. Permission includes viewing and operating selected windows while they are covered on Windows.
- If background input fails or focus cannot be confirmed, bring the app to the foreground on Windows and click in the Mac view again. Undelivered text is never automatically replayed. Verify the recipient before sending a message.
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

Find `OmniKVM.pkg` (Apple silicon and Intel) and `OmniKVM.exe` (portable, Windows x64) in `dist/OmniKVM-0.4.1/`. By default the Mac app is ad hoc signed, the installer is not notarized and the Windows executable is unsigned.

See the [developer notes](docs/DEVELOPMENT.md) and [installation guide](OmniKVM-安装指南.md) in Chinese. When filing an issue, include both OS versions, device roles, screen layout and steps to reproduce. Remove private keys, pairing data and personal content.

## License

[MIT License](LICENSE) · Copyright © 2026 winde03
