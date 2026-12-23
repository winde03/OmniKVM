<div align="center">
  <img src="docs/images/icon.png" width="88" height="88" alt="">
  <h1>OmniKVM</h1>
  <p><strong>一套键鼠控制 Mac 和 Windows，还能把 Windows 窗口拖到 Mac 上操作。</strong></p>
  <p>0.3.4 预览版 · macOS 12+ · Windows x64 · <a href="LICENSE">MIT</a></p>
  <p><a href="https://github.com/winde03/OmniKVM/releases/tag/v0.3.4">下载预览版</a> · <a href="OmniKVM-安装指南.md">安装与配对</a> · <a href="#快速开始">快速开始</a> · <a href="docs/DEVELOPMENT.md">构建与开发</a> · <a href="README.en.md">English</a></p>
</div>

![在 Windows 拖动记事本到屏幕边缘，在 Mac 浮窗输入会议地点，再关闭浮窗。Windows 原窗口保留输入的文字。](docs/images/window-drag.gif)

*操作示意动画。程序和文件始终在 Windows 上，Mac 显示所选窗口的内容，并将鼠标操作和已确认的文字传回去。*

## 下载 0.3.4 预览版

| 平台 | 下载 | 使用方式 |
| --- | --- | --- |
| macOS 12 及以上，Apple Silicon 或 Intel | [OmniKVM.pkg](https://github.com/winde03/OmniKVM/releases/download/v0.3.4/OmniKVM.pkg) | 双击安装，从「应用程序」启动 |
| Windows x64 | [OmniKVM.exe](https://github.com/winde03/OmniKVM/releases/download/v0.3.4/OmniKVM.exe) | 便携版，先从托盘退出旧版，再运行新程序 |

**签名说明**　Mac 应用使用临时签名，安装包未签名、未公证。Windows 程序没有发布者签名。安装前可核对[发布说明与 SHA-256 校验值](https://github.com/winde03/OmniKVM/releases/tag/v0.3.4)。Mac 升级后可能需要重新授予控制权限。

### 自动更新

从 0.3.3 或更早版本升级时，请先手动安装一次上面的两个文件。从 0.3.4 起，两端会分别在启动后和每 6 小时从本仓库检查新版，包括预览版。打开 **「设备」→「软件更新」** 可以查看版本、下载进度，或改成手动检查。

下载完成后，OmniKVM 会等键鼠回到主机、所有浮窗关闭、文件传输结束，再倒计时 10 秒安装并重启。下载和等待期间可以点「取消本次」。Mac 可能要求管理员确认。Windows 请将便携程序放在可写目录。详见[更新说明](OmniKVM-安装指南.md#自动更新)。

## 快速开始

两台电脑接入同一个可信局域网。普通键鼠共享可以任选一台做主机。要使用上面的窗口拖动功能，两端都使用 **0.3.4**，由 **Mac 做主机、Windows 做从控**。

1. **配对。** 在 Mac 选择「主机」，按提示授予键鼠控制权限。在 Windows 选择「从控」，找到 Mac 后请求配对。核对两端的 8 位配对码，在两端确认。
2. **摆放屏幕。** 在 Mac 的「屏幕」页，按桌上显示器的相对位置拖动屏幕。把鼠标移过两台电脑相接的边缘，确认能往返。
3. **允许窗口共享。** 在 Windows 打开「设备」→「允许窗口拖到 Mac」，核对主机名称，点「允许本次连接」。
4. **试试记事本。** 用 Mac 的鼠标移动到 Windows，拖住记事本标题栏，在通往 Mac 的屏幕边缘松手。点击 Mac 浮窗的正文，输入一行文字，观察 Windows 端同步更新。

如果窗口已经最大化，或标题栏拖不动，把鼠标指向 Windows 前台窗口，按 **Control + Option + W**。首次试用可先打开两份空白文档，分别输入不同内容，熟悉焦点切换。

> **随时回到主机**　Mac 按 `Control + Option + Esc`，Windows 按 `Ctrl + Alt + Esc`。

## 三个使用场景

以下图片由 OmniKVM 的界面配合示例数据渲染。设备名、地址、延迟、帧率和更新进度均为示例。

### 三块 Mac 屏幕，上方再放一块 Windows 屏幕

左侧竖屏比横屏高，可以单独拖动它调整高低。绿色连线显示电脑之间的切换路径。Mac 自己的三块屏幕仍遵循 macOS 的显示器排列。下次启动会恢复布局、角色和键位设置，并尝试重连已配对设备。

[![一块 Windows 横屏在上，三块 Mac 屏幕在下，左侧为竖屏](docs/images/layout.png)](docs/images/layout.png)

### 让游戏更流畅，保留记事本的文字细节

重复拖入其他 Windows 窗口，Mac 上最多同时显示 **4 个独立浮窗**。点击哪个浮窗，就尝试激活对应的 Windows 窗口。被遮住的浮窗可以在「设备」页点「显示」找回。

在 Mac 的 **「设备」→「Windows 浮窗」** 中，可以为每个窗口单独选择画面模式。共享游戏时，建议在 Windows 使用窗口化或无边框窗口，保持游戏在前台，再为它选择 **「游戏流畅」**。

| 模式 | 适用场景 | Windows 前台 / 后台 |
| --- | --- | --- |
| 自动（默认） | 画面快速变化时提高帧率，静止后恢复清晰细节 | 动态时目标 60 / 最高 6 FPS |
| 游戏流畅 | 优先传新画面，必要时降低分辨率与画质 | 目标 60 / 最高 30 FPS |
| 清晰 | 文档、聊天和代码，优先无损传输 | 最高 30 / 最高 6 FPS |

「接收 FPS」统计 Mac 最近一秒收到的画面数。静止时约为 1，游戏本身的渲染帧率请在游戏内查看。实际流畅度取决于 Windows 抓屏、编码、网络和 Mac 显示性能。

[![设备页示例，记事本选择自动，赛车游戏选择游戏流畅，两者分别显示接收帧率](docs/images/windows.png)](docs/images/windows.png)

| 想做什么 | 操作 |
| --- | --- |
| 移动浮窗 | 拖动顶部，或按住 `Option` 拖动任意位置 |
| 改变大小、置顶 | 拖动边缘等比缩放，`⌘0` 恢复原始像素大小，`Option + 右键` 打开选项 |
| 只关 Mac 浮窗 | 鼠标移到顶部，点左上角红色 ×，或按 `⌘W`。Windows 原窗口和其他浮窗保留 |
| 在 Windows 关闭原窗口 | 对应浮窗自动关闭。隐藏到托盘也会结束共享，普通最小化只暂停画面 |
| 撤销本次窗口授权 | 在 Windows 关闭「允许窗口拖到 Mac」。断开连接也会清除这项授权 |

### 发文件，复制一段文字

在「文件」页选择目标设备，拖入文件。对方需在 2 分钟内确认接收，单个文件最大 100 GiB。从控之间的传输经主机中转。只想复制文字时，在两端开启「自动同步剪贴板」即可。复制敏感内容前请关闭同步。

[![文件页展示本机接收目录、一项正在发送的文件和一项已完成的接收任务](docs/images/files.png)](docs/images/files.png)

在接收端点「打开接收目录」，或复制路径。默认目录为 Mac 的 `~/Downloads/OmniKVM` 和 Windows 的 `%USERPROFILE%\Downloads\OmniKVM`。

## 试用前须知

- **权限与连接**　键鼠、文件和窗口画面通过局域网传输。初次配对需双方确认。已配对设备能自动重连，窗口共享需在每次连接后重新允许。已选中的窗口切到后台后，内容仍可能在 Mac 上显示。
- **输入焦点**　Windows 可能拒绝切换前台窗口。遇到提示时，在 Windows 将目标窗口切到前台，再在 Mac 点击输入框。未送达的文字不会自动重发。聊天时请先核对收件人。
- **画面范围**　仅传所选窗口的内容区域，无声音。独立菜单、弹窗、管理员窗口、受保护内容及部分硬件加速界面可能无法显示或操作。独占全屏游戏建议切到窗口模式再试。
- **测试范围**　已覆盖模拟双机、跨屏回切、多窗口焦点和独立关闭。真实 Windows 桌面、游戏帧率和 QQ 输入法仍需实机验证。

找不到设备、Mac 已授权仍提示未生效，或需要调整跨屏路径，请查阅[安装与故障排查指南](OmniKVM-安装指南.md)。

## 从源码构建

在装有 Xcode 命令行工具、Swift、Go 1.25+ 和 Python 3 的 Mac 上运行以下命令。

```sh
git clone https://github.com/winde03/OmniKVM.git
cd OmniKVM
go test -race ./...
bash scripts/build.sh all
```

产物在 `dist/OmniKVM-0.3.4/` 下。`OmniKVM.pkg` 支持 Apple Silicon 和 Intel，`OmniKVM.exe` 是 Windows x64 便携程序。默认构建的 Mac 应用使用临时签名，安装包未公证，Windows 程序无发布者签名。

有关单平台构建、签名、测试和模块分工，请看[开发说明](docs/DEVELOPMENT.md)。报告问题时，请附两端系统与应用版本、屏幕布局和复现步骤。请勿上传私钥、配对文件、验证码或含私人内容的截图。

## 许可证

[MIT License](LICENSE) · Copyright © 2026 winde03
