# OmniKVM 开发说明

[项目首页](../README.md) · [安装与配对](../OmniKVM-安装指南.md) · [English](../README.en.md)

## 在 Mac 上构建

完整构建使用 macOS、Xcode 与命令行工具、Swift、Go 1.25 或更新版本、Python 3。RTP 和 SRTP 使用 Pion，首次构建需能下载 go.mod 中的依赖。许可声明见 [THIRD_PARTY_NOTICES.txt](../ui/THIRD_PARTY_NOTICES.txt)，并随两端程序嵌入。原生桥接依赖 macOS SDK 或 Windows 系统接口。界面文件随程序嵌入，无需前端打包服务。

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

发布目录为 `dist/OmniKVM-0.4.1/`。验包脚本要求目录里只有上述两个文件，其他归档请放在目录外。脚本会核对 Windows PE 架构、GUI 子系统、Mac 安装位置、两种 Mac 可执行文件的架构、应用签名和嵌入的界面。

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
OMNIKVM_TEST_GITHUB=0.4.1 go test -run '^TestGitHubReleaseFixture$' -count=1 -v ./internal/update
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
| [internal/wincapture](../internal/wincapture) | Windows Graphics Capture 和 D3D11 客户区裁剪 |
| [internal/winvideo](../internal/winvideo) | Media Foundation 异步硬件编码器和 Annex B 格式转换 |
| [internal/window](../internal/window) | 浮窗帧格式、大小限制、输入事件校验 |
| [internal/update](../internal/update) | 检查 GitHub 版本、验证更新、原位替换与重启 |
| [internal/drop](../internal/drop) | 文件接收确认、分块传输、校验、中转和落盘 |
| [internal/wire](../internal/wire) | 设备、屏幕、输入和消息的公共类型 |

### 屏幕和输入

同一台电脑各屏幕之间的移动由操作系统处理。`internal/desk/router.go` 只将键鼠切换到其他电脑。边缘切换依照主机保存的相对布局，已与本机另一块显示器相接的区段优先留给系统。从控接收主机发来的只读布局和就绪状态。

回切时指针落到接收边缘内侧。Mac 先定位再恢复鼠标关联，Windows 在输入回调结束前恢复位置。常规键鼠模式下，失焦的从控隐藏指针，本地移动鼠标可以恢复。macOS 端会尝试使用可选的私有属性 `SetsCursorInBackground`，系统不支持时使用 Quartz 的隐藏与显示接口，后台效果可能受限。

### 从选中窗口到发送输入

1. Windows 从控允许本次连接共享窗口。拖动标题栏或触发快捷键时，Windows 根据实际鼠标位置选择目标，检查窗口句柄、进程、线程和窗口类。
2. 两端从 0.3.2 起可同时共享最多 4 个窗口，从 0.3.3 起可逐窗切换模式。从 0.4.0 起，双方协商新能力后才能使用游戏串流和后台定向输入。旧对端沿用原图像协议和前台输入。
3. Mac 的无边框 NSWindow 按原窗口客户区坐标换算输入位置，NSTextInputClient 只发送输入法确认的文字。输入跟随最后一次点击。窗口通道校验点击顺序、画面版本和有效时间，普通跨屏时暂停浮窗输入。
4. 前台且未被遮挡时沿用 SendInput。后台或点击位置被遮挡时，Windows 在选中的 HWND 内查找子控件，再次核对 PID、GUI 线程、窗口类、层级、桌面、焦点和坐标。由本机生成固定的 PostMessage 消息，仅允许鼠标、已提交的 Unicode 文字和部分无修饰键的按键。对端不能指定 HWND 或系统消息编号。一次拖动沿用按下时的投递方式。焦点或目标变化时停止输入，等待用户重新点击。
5. 消息入队不保证目标程序会处理。只接受 Raw Input 的游戏、组合快捷键和独立弹窗可能需要切回前台。浮窗关闭只释放对应会话，断开连接时清除授权。

### 游戏按键

从 0.4.1 开始，两端通过 gameKeysFlag 协商游戏键盘能力。Mac 仅在选中的浮窗获得焦点并收到游戏点击后处理物理按键。「游戏流畅」默认启用，也可以在浮窗的 Option 右键菜单切换。切换编码、码率或回退为 JPEG 保留键盘模式。旧对端继续收到原有的文字和编辑键消息。

游戏点击及后续的 `game-key-down`、`game-key-up` 按序通过浮窗 TLS 通道发送。两端使用相同的物理键位白名单。Windows 核对窗口身份、画面版本和输入归属。前台使用 SendInput，方向键保留 E0 扩展位。后台只对已确认的 HWND 投递 WM_KEYDOWN 或 WM_KEYUP。按键状态独立于普通跨屏控制，重复按下和没有对应按下的松开不会重复投递。失焦、切换输入、目标变化和断线会清理属于该浮窗的按键。

在 Mac 运行 `go test -race -run 'TestGameKey' ./internal/platform ./internal/window ./internal/desk`。原生测试用合成 NSEvent 驱动浮窗处理逻辑，另有模拟按键、扫描码、双端会话及版本兼容测试。仍须用真实 Windows 游戏确认应用对系统模拟按键的处理。

### 游戏串流

- Mac 的「设备」页可以保存游戏默认值，或把参数应用到指定浮窗。默认 1920 像素长边、60 FPS、35 Mbps，优先 H.264。可选 HEVC、30/60/90/120 FPS、10–150 Mbps、原生或 720p 至 4K。尺寸保持比例，按偶数取整，不放大，长边上限 4096，短边上限 2160。画质设置不改变鼠标坐标系。
- 每个游戏窗口有独立的 Windows MTA 工作线程。Windows Graphics Capture 仅绑定所选窗口并用 D3D11 读取客户区。采集不可用时尝试 PrintWindow，不抓取整个桌面。CPU 并行缩放并转换为 BT.709 NV12，Media Foundation 枚举硬件 MFT 编码。此路径仍包括 GPU 读回和内存复制。
- TLS 1.3 窗口连接承载画面头、关键帧、输入、控制和大于 320 KiB 的增量帧。首次解码成功后，Mac 尝试开启临时 UDP 端口。其他增量帧优先使用 SRTP，采用 AES-128-GCM，密钥材料从该窗口的 TLS 会话导出。自定义 RTP 负载类型 96 使用 90 kHz 时间戳、两字节分片序号和最多 1160 字节的 Annex B 数据。每个窗口最多保留三帧未确认视频。分片缺失时丢弃不完整帧，请求关键帧，并在该窗口剩余会话里改用 TLS。
- Mac 按序解码，要求 VideoToolbox 实际启用硬件加速。使用 IOSurface 和 AVSampleBufferDisplayLayer 显示，等待绘制时保留最新的已解码画面。硬编或硬解不可用时回退到 JPEG，长边最高 1920，面板显示原因。实际码率、帧率和可用编码受驱动、设备、游戏渲染和网络限制。
- 「清晰」和「自动」静态画面优先 PNG，超过 6 MiB 时尝试 JPEG。「自动」在画面快速变化时使用并行 JPEG，通过采集与发送耗时调整质量，运动结束约 550 毫秒后恢复清晰图像。图片通道只保留一帧未确认图片。

面板统计 Mac 最近一秒接收并交给显示逻辑的帧数。编码、解码和网络往返时间分别统计，无法代表完整输入到显示的延迟。以下基准测试使用合成图像，仅测量 CPU 图像处理。

```sh
go test -run '^$' -bench '^Benchmark(MovingCapture|VideoNV12)$' -benchmem ./internal/platform
```

在已安装图形驱动的 Windows x64 电脑上使用 PowerShell 测试硬件编码器。把 h264 换成 hevc 可以测试另一种编码。测试仅使用合成画面。

```powershell
$env:OMNIKVM_TEST_MFT = "h264"
go test -run '^TestHardwareMFT$' -count=1 -v ./internal/winvideo
```

Mac 上运行 `go test -run '^TestGameVideoToolbox$' -count=1 -v ./internal/platform`。若系统无法创建硬件解码会话，测试会标记为跳过。此时只能确认格式解析，仍需在可用的图形会话中验证解码和显示。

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
node scripts/tests/game.cjs
```

改动跨屏和浮窗逻辑时，建议再用两台实际电脑检查以下场景。

- 保持鼠标在本机多屏之间移动，核对系统原有切换和窗口拖动行为。
- 同一应用打开两个同名文档，在 Windows 用另一个窗口遮挡它们。依次在两个 Mac 浮窗中点击、输入、拖动和滚动。核对遮挡窗口没有收到输入，并检查焦点改变后不会误发。
- 在 Mac 关闭一个浮窗，确认 Windows 原窗口仍在。再从 Windows 关闭另一个原窗口，确认对应浮窗消失。
- 在前台游戏中长按方向键，交替按下 W、Shift、空格和鼠标左右键。按住 W 时切换到另一个浮窗，确认游戏停止移动且新窗口没有收到多余按键。
- 共享窗口化游戏与文档，分别切换模式。核对动态时的接收帧率、静止后的文字清晰度，以及分辨率变化时的点击位置。
- 测试从控断线、恢复连接以及撤销共享授权。确认不会重放按键或自动重新共享窗口。

欢迎提交可复现的问题和小范围改动。请说明系统版本、设备角色、显示器排列、预期结果和实际结果。请先从截图及日志中移除私人信息。
