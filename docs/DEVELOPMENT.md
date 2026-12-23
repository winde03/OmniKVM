# OmniKVM 开发说明

[项目首页](../README.md) · [安装与配对](../OmniKVM-安装指南.md) · [English](../README.en.md)

## 在 Mac 上构建

完整构建使用 macOS、Xcode 与命令行工具、Swift、Go 1.25 或更新版本、Python 3。Go 模块只使用标准库和项目内的包。原生桥接依赖 macOS SDK 或 Windows 系统接口。界面文件随程序嵌入，无需前端打包服务。

在仓库根目录执行以下命令。

```sh
go test -race ./...
go vet ./...
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go vet ./...
bash scripts/build.sh all
```

| 命令 | 输出 |
| --- | --- |
| `bash scripts/build.sh mac` | 含 arm64 与 x86_64 两种架构的 `OmniKVM.pkg` |
| `bash scripts/build.sh win` | Windows x64 便携程序 `OmniKVM.exe` |
| `bash scripts/build.sh all` | 同时构建两端并执行 `scripts/release.py` |

构建脚本使用 `plutil` 读取版本，并用 Swift 生成图标，单独打包 Windows 也需要在 Mac 上运行。`cmd/setup` 是历史安装器，当前 Windows 版本直接运行便携程序。不要删掉 `cmd/setup/payload/README.txt`，它是历史安装器编译时嵌入的占位文件。

发布目录为 `dist/OmniKVM-0.3.4/`。验包脚本要求目录里只有上述两个文件，其他归档请放在目录外。脚本会核对 Windows PE 架构、GUI 子系统、Mac 安装位置、两种 Mac 可执行文件的架构、应用签名和嵌入的界面。

### 签名和版本

未设置 `MAC_SIGN_IDENTITY` 时，Mac 应用使用临时签名。macOS 可能在更新后要求重新授权。可通过该变量指定本机可用的 Developer ID Application 证书名或指纹，签名失败时构建会中止。脚本仅签署应用，不签署安装包、不执行公证。Windows 端不包含发布者签名。

发新版时，递增 `scripts/Info.plist` 的短版本和构建号，并同步更新文档。打包脚本从同一份 plist 生成 Windows 清单并向两端注入 `internal/update.Version`。直接执行 `go build` 时该字段为空，开发构建不会自动替换自身。

### 发布带自动更新的版本

0.3.4 开始，客户端读取本仓库最近 100 个公开 Release（含预览版），按三个数字比较 `vX.Y.Z` 标签。跳过草稿、非规范标签和旧版本。客户端仅使用内置仓库和固定文件名下载。签名绑定项目、版本、两端文件的大小与 SHA-256。单个更新包上限为 256 MiB。

发布者在构建并验包后执行以下命令。签名私钥应独立保管并做加密备份，权限为 `0600`。请勿把它复制到源码、安装包、公开附件或日志。

```sh
bash scripts/build.sh all
OMNIKVM_UPDATE_KEY="/path/to/private/update.key" bash scripts/prepare-update.sh
```

把 `dist/OmniKVM-X.Y.Z/` 中的 `OmniKVM.pkg`、`OmniKVM.exe` 和 `dist/OmniKVM-X.Y.Z-update/` 中的 `OmniKVM-update.json`、`SHA256SUMS.txt` 一并附加到同一版本的 GitHub Release。建议先准备草稿，上传完成后再公开。签名后重新构建必须重新生成更新清单。发布后可用以下命令实际检查、下载和验证两个文件，测试不会启动安装器。

```sh
OMNIKVM_TEST_GITHUB=0.3.4 go test -run '^TestGitHubReleaseFixture$' -count=1 -v ./internal/update
```

独立分支发布前应替换 `internal/update/feed` 中的仓库名和公钥。仅初次创建独立渠道时，在已保护的目录中运行 `go run ./cmd/update-sign -init -key /path/to/private/update.key`。命令只输出公钥并拒绝覆盖现有文件。后续版本必须沿用同一密钥，丢失后，旧客户端需要手动安装内置新公钥的版本。

### 安装与恢复

控制面板只能发起本机检查、切换开关、请求安装或取消本次更新。应用不接受对端或浏览器指定的下载 URL、可执行文件名和安装路径。更新任务会等待文件收发、中转、浮窗和远程键鼠空闲。进入安装阶段前会重新核对状态并暂停共享，保留原连接偏好。安装失败时尝试恢复原角色。

Mac 校验当前应用位置、标识、版本、双架构和代码签名。由用户拥有且可写的应用包优先原子交换，系统安装的应用可能需要 macOS 管理员确认。Windows 会在原目录暂存新版，等待新进程确认版本后再让旧进程退出。更新包的 Ed25519 签名独立于平台发布者证书。

## 代码地图

| 位置 | 职责 |
| --- | --- |
| [main.go](../main.go) | 绑定系统主线程、连接原生服务、启动仅监听本地回环地址的控制面板 |
| [ui](../ui) | 屏幕布局、设备配对、文件传输、剪贴板和窗口列表 |
| [internal/platform](../internal/platform) | macOS 与 Windows 键鼠桥接、托盘、剪贴板、窗口采集和显示 |
| [internal/layout](../internal/layout) | 屏幕几何、旋转、缩放和跨电脑边缘匹配 |
| [internal/desk](../internal/desk) | 角色、焦点、配置、窗口会话、设备名册和面板接口 |
| [internal/link](../internal/link) | 局域网发现、设备身份、配对、重连和传输通道 |
| [internal/window](../internal/window) | 浮窗帧格式、大小限制、输入事件校验 |
| [internal/update](../internal/update) | 检查 GitHub 版本、验证更新、原位替换与重启 |
| [internal/drop](../internal/drop) | 文件接收确认、分块传输、校验、中转和落盘 |
| [internal/wire](../internal/wire) | 设备、屏幕、输入和消息的公共类型 |

### 屏幕和输入

同一台电脑各屏幕之间的移动由操作系统处理。`internal/desk/router.go` 只将键鼠切换到其他电脑。边缘切换依照主机保存的相对布局，已与本机另一块显示器相接的区段优先留给系统。从控接收主机发来的只读布局和就绪状态。

回切时指针落到接收边缘内侧。Mac 先定位再恢复鼠标关联，Windows 在输入回调结束前恢复位置。常规键鼠模式下，失焦的从控隐藏指针，本地移动鼠标可以恢复。macOS 端会尝试使用可选的私有属性 `SetsCursorInBackground`，系统不支持时使用 Quartz 的隐藏与显示接口，后台效果可能受限。

### 从选中窗口到发送输入

1. Windows 从控允许本次连接共享窗口。拖动标题栏或触发快捷键时，Windows 根据实际鼠标位置选择目标，检查窗口句柄、进程、线程和窗口类。
2. 双端协商功能。两端均为 0.3.3 时，可通过控制通道的 `window-mode` 消息为每个会话选择画面模式。两端均为 0.3.2 或以上时最多同时打开 4 个窗口，配合 0.3.0 或 0.3.1 时使用单窗口模式。重复选择同一个窗口会调出已有浮窗。
3. Windows 使用 `PrintWindow` 获取所选客户区。清晰模式和自动模式的静态画面优先使用 PNG，超出 6 MiB 时回退到 JPEG。游戏流畅模式及自动模式中的快速运动画面使用并行 JPEG。每个窗口的独立通道最多保留一帧未确认画面，传输动态画面时可同时准备下一帧。采集失败不会改为抓取整个桌面。
4. Mac 使用无边框 `NSWindow` 和 `NSTextInputClient` 显示画面，只转发输入法已确认的文字。窗口输入与普通键鼠使用不同通道，切换时需检查控制权、点击顺序和画面版本。
5. 点击后 Windows 尝试激活目标，实际输入前再检查焦点、几何位置与命中窗口。焦点变化或画面过旧会中止该次输入。关闭浮窗只释放会话，断开连接时清除窗口授权。

### 动态画面与帧率

`internal/platform/window_motion.go` 对比相邻画面的采样点。自动模式在运动停止约 550 毫秒后刷新清晰画面。`internal/desk/window_pace.go` 根据采集编码时间和发送至收到确认的时间中较大的值，调整动态帧的最长边与 JPEG 质量。缩放仅影响图片，输入仍使用原窗口坐标。网络拥堵时会丢弃等待超过 50 毫秒的待发动态帧。

前台动态画面的采集目标为 60 FPS。面板只统计 Mac 近一秒收到的画面数，实际显示还涉及解码、合成和刷新。下面的基准测试比较合成的 1080p 像素数据在不同模式下的处理耗时和每帧大小，不覆盖系统抓屏、网络和显示。

```sh
go test -run '^$' -bench '^BenchmarkMovingCapture$' -benchmem ./internal/platform
```

## 本地数据和网络

- 配置目录在 macOS 的 `~/Library/Application Support/OmniKVM` 或 Windows 的 `%APPDATA%\OmniKVM`。
- `identity.pem` 含本机私钥。`paired.json` 保存已配对设备，`options.json` 保存角色、键位、布局和暂停设置。这三项均不应上传。
- 设备发现使用 UDP 46831，设备连接使用 TCP 46832。自动发现不可用时，可在从控输入主机的局域网 IPv4 地址。请在可信局域网使用。
- 设备采用 TLS 1.3 和配对时记录的证书确认对端身份。文件和窗口分别使用独立连接。控制面板使用本机回环地址、会话令牌和请求来源检查。
- 正常退出后会重连已配对设备。「停止共享 / 切换角色」会记住暂停状态。重连后键鼠回到主机，窗口共享需要重新允许。

## 测试与贡献

Go 测试使用模拟屏幕和输入。多机测试使用本机 TCP 或进程内管道，不会给真实应用发送按键。没有图形会话时会跳过原生屏幕枚举。

可选的面板测试使用 Node.js 22 和 jsdom 26.1.0。以下命令将测试依赖保存在忽略提交的 `build/` 目录中。

```sh
npm install --prefix build/ui-test --no-save jsdom@26.1.0
export NODE_PATH="$PWD/build/ui-test/node_modules"
node scripts/tests/multi-window.cjs
node scripts/tests/receive-folder.cjs
node scripts/tests/update.cjs
```

改动跨屏和浮窗逻辑时，建议再用两台实际电脑检查以下场景。

- 保持鼠标在本机多屏之间移动，核对系统原有切换和窗口拖动行为。
- 打开两个同名文档，分别输入不同文字，快速切换后核对输入落点。
- 在 Mac 关闭一个浮窗，确认 Windows 原窗口仍在。再从 Windows 关闭另一个原窗口，确认对应浮窗消失。
- 共享窗口化游戏与文档，分别切换模式。核对动态时的接收帧率、静止后的文字清晰度，以及分辨率变化时的点击位置。
- 测试从控断线、恢复连接以及撤销共享授权。确认不会重放按键或自动重新共享窗口。

欢迎提交可复现的问题和小范围改动。请说明系统版本、设备角色、显示器排列、预期结果和实际结果。请先从截图及日志中移除私人信息。
