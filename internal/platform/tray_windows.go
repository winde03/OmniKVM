package platform

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"omnikvm/internal/wire"
)

func utf16Ptr(s string) *uint16 {
	p, _ := syscall.UTF16PtrFromString(s)
	return p
}

func shellOpen(path string) bool {
	p := utf16Ptr(path)
	if p == nil {
		return false
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if hr, _, _ := ole.NewProc("CoInitializeEx").Call(0, 2); int32(hr) >= 0 {
		defer ole.NewProc("CoUninitialize").Call()
	}
	ok, _, _ := shell32.NewProc("ShellExecuteW").Call(0, 0, uintptr(unsafe.Pointer(p)), 0, 0, 1)
	return ok > 32
}

func showUI(url string) {
	// Launch an installed Edge directly. Fall back to the registered HTTP
	// handler without passing URLs or paths through cmd.exe.
	for _, variable := range []string{"ProgramFiles(x86)", "ProgramFiles", "LOCALAPPDATA"} {
		dir := os.Getenv(variable)
		if !filepath.IsAbs(dir) {
			continue
		}
		edge := filepath.Join(dir, "Microsoft", "Edge", "Application", "msedge.exe")
		cmd := exec.Command(edge, "--app="+url, "--window-size=1150,760")
		if err := cmd.Start(); err == nil {
			_ = cmd.Process.Release()
			return
		}
	}
	if !shellOpen(url) {
		message("无法打开控制面板。请安装 Microsoft Edge 或设置默认浏览器。")
	}
}

func message(s string) {
	user32.NewProc("MessageBoxW").Call(0,
		uintptr(unsafe.Pointer(utf16Ptr(s))), uintptr(unsafe.Pointer(utf16Ptr("OmniKVM"))), 0x30)
}

type windowClass struct {
	size, style                        uint32
	proc                               uintptr
	classExtra, windowExtra            int32
	instance, icon, cursor, background uintptr
	menu, name                         *uint16
	smallIcon                          uintptr
}
type point struct{ x, y int32 }
type windowMessage struct {
	window  uintptr
	msg     uint32
	w, l    uintptr
	time    uint32
	pos     point
	private uint32
}
type notifyIcon struct {
	size                uint32
	window              uintptr
	id, flags, callback uint32
	icon                uintptr
	tip                 [128]uint16
	state, mask         uint32
	info                [256]uint16
	timeout             uint32
	title               [64]uint16
	infoFlags           uint32
	guid                [16]byte
	balloon             uintptr
}

const (
	trayEvent         = 0x8000 + 105
	reopenEvent       = trayEvent + 1
	windowSignalEvent = syncHost + 1
	trayClass         = "OmniKVM.Receiver.Tray.v1"
)

var (
	ole                = systemLibrary("ole32.dll")
	owner              atomic.Uintptr
	sessionUnavailable atomic.Bool
	defWindowProc      = user32.NewProc("DefWindowProcW")
	destroyWindow      = user32.NewProc("DestroyWindow")
	postMessage        = user32.NewProc("PostMessageW")
	shellNotifyIcon    = shell32.NewProc("Shell_NotifyIconW")
	findWindow         = user32.NewProc("FindWindowW")
)

func reopen() bool {
	existing, _, _ := findWindow.Call(uintptr(unsafe.Pointer(utf16Ptr(trayClass))), 0)
	if existing == 0 {
		return false
	}
	postMessage.Call(existing, reopenEvent, 0, 0)
	return true
}

// Reserve the name before network/config initialization. Keep the primary
// handle until process exit. A user can double-click again before Run starts.
func SecondInstance() bool { return checkSecondInstance() }

var checkSecondInstance = sync.OnceValue(func() bool {
	name := utf16Ptr("Local\\OmniKVM.Receiver.v1")
	h, _, err := kernel32.NewProc("CreateMutexW").Call(0, 0, uintptr(unsafe.Pointer(name)))
	if h == 0 {
		return reopen()
	}
	if err != syscall.ERROR_ALREADY_EXISTS {
		return false
	}
	defer syscall.CloseHandle(syscall.Handle(h))
	for i := 0; i < 30; i++ {
		if reopen() {
			return true
		}
		time.Sleep(100 * time.Millisecond)
	}
	return true
})

type windowStop struct{ stop func() }

var windowAction atomic.Pointer[windowStop]

// Tray notifications and the local stop action run on the tray thread.
// Never transfer native window handles or private titles in notifications.
func WindowSignal(active bool, stop func()) {
	if active {
		windowAction.Store(&windowStop{stop})
	} else {
		windowAction.Store(nil)
	}
	if hwnd := owner.Load(); hwnd != 0 {
		postMessage.Call(hwnd, windowSignalEvent, 0, 0)
	}
}

func stopFloating() {
	if action := windowAction.Load(); action != nil && action.stop != nil {
		go action.stop()
	}
}

func trayMenu(hwnd uintptr) uint32 {
	menu, _, _ := user32.NewProc("CreatePopupMenu").Call()
	if menu == 0 {
		return 0
	}
	defer user32.NewProc("DestroyMenu").Call(menu)
	item := user32.NewProc("AppendMenuW")
	item.Call(menu, 0, 1, uintptr(unsafe.Pointer(utf16Ptr("打开 OmniKVM"))))
	if windowAction.Load() != nil {
		item.Call(menu, 0, 3, uintptr(unsafe.Pointer(utf16Ptr("停止向 Mac 共享窗口"))))
	}
	item.Call(menu, 0x800, 0, 0)
	item.Call(menu, 0, 2, uintptr(unsafe.Pointer(utf16Ptr("退出"))))
	var pt point
	user32.NewProc("GetCursorPos").Call(uintptr(unsafe.Pointer(&pt)))
	user32.NewProc("SetForegroundWindow").Call(hwnd)
	command, _, _ := user32.NewProc("TrackPopupMenu").Call(menu, 0x100|2, uintptr(pt.x), uintptr(pt.y), 0, hwnd, 0)
	postMessage.Call(hwnd, 0, 0, 0)
	return uint32(command)
}

// Run keeps a hidden top-level window on the main thread for notification area
// events, session shutdown and ownership of text written to the clipboard.
func Run(url string, capture Capture, started, quit func()) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if quit != nil {
		defer quit()
	}
	defer Inject(wire.Event{Kind: "release"})
	class := utf16Ptr(trayClass)
	if reopen() {
		return
	}
	instance, _, _ := kernel32.NewProc("GetModuleHandleW").Call(0)
	loadIcon := user32.NewProc("LoadIconW")
	icon, _, _ := loadIcon.Call(instance, 1)
	if icon == 0 {
		icon, _, _ = loadIcon.Call(0, 32512)
	}
	restart, _, _ := user32.NewProc("RegisterWindowMessageW").Call(uintptr(unsafe.Pointer(utf16Ptr("TaskbarCreated"))))
	tray := notifyIcon{id: 1, flags: 1 | 2 | 4, callback: trayEvent, icon: icon}
	tray.size = uint32(unsafe.Sizeof(tray))
	copy(tray.tip[:], syscall.StringToUTF16("OmniKVM · 双击打开，右键退出"))
	notify := func(action uintptr) bool {
		ok, _, _ := shellNotifyIcon.Call(action, uintptr(unsafe.Pointer(&tray)))
		return ok != 0
	}
	var inputHost hostInput
	var locked, disconnected, subscribed bool
	wts := systemLibrary("wtsapi32.dll")
	cb := syscall.NewCallback(func(hwnd, msg, w, l uintptr) uintptr {
		switch msg {
		case windowSignalEvent:
			clear(tray.tip[:])
			if windowAction.Load() != nil {
				copy(tray.tip[:], syscall.StringToUTF16("OmniKVM · 正在向 Mac 共享窗口，右键可停止"))
				tray.flags |= 0x10
				copy(tray.title[:], syscall.StringToUTF16("OmniKVM · 窗口共享中"))
				copy(tray.info[:], syscall.StringToUTF16("Mac 可以查看和操作当前窗口。右键单击托盘图标可停止共享。"))
				tray.infoFlags = 1
			} else {
				copy(tray.tip[:], syscall.StringToUTF16("OmniKVM · 双击打开，右键退出"))
			}
			notify(1)
			tray.flags &^= 0x10
			clear(tray.info[:])
			clear(tray.title[:])
			return 0
		case syncHost:
			inputHost.sync()
			return 0
		case 0xff: // WM_INPUT. Let DefWindowProc clean up the notification.
			inputHost.unpark()
		case 0x84: // WM_NCHITTEST
			// An incoming handoff or a local click can race the hide
			// request. Let the underlying application receive that click.
			if inputHost.parked && (idlePoint.Load() != inputHost.idleSeen || mouseButtonDown()) {
				inputHost.unpark()
				return ^uintptr(0) // HTTRANSPARENT
			}
		case 0x20: // WM_SETCURSOR
			if inputHost.away || inputHost.parked {
				setCursor.Call(0)
				return 1
			}
		case 0x312: // WM_HOTKEY
			if w == returnHotKey {
				inputHost.cancel()
				return 0
			}
		case 0x113: // WM_TIMER
			if w == guardTimer {
				inputHost.guard()
				return 0
			}
		case trayEvent:
			switch uint32(l) {
			case 0x203: // WM_LBUTTONDBLCLK
				go showUI(url)
			case 0x205, 0x7b: // WM_RBUTTONUP / WM_CONTEXTMENU
				switch trayMenu(hwnd) {
				case 1:
					go showUI(url)
				case 3:
					stopFloating()
				case 2:
					destroyWindow.Call(hwnd)
				}
			}
			return 0
		case reopenEvent:
			inputHost.unpark()
			inputHost.cancel()
			go showUI(url)
			return 0
		case 0x7e: // WM_DISPLAYCHANGE
			inputHost.stop()
			readDesktop()
			wakeHost()
		case 0x218: // WM_POWERBROADCAST
			if w == 4 {
				stopFloating()
				inputHost.suspended = true
				inputHost.stop()
				Inject(wire.Event{Kind: "release"})
			} else if w == 7 || w == 0x12 {
				inputHost.suspended = false
				wakeHost()
			}
			return 1
		case 0x2b1: // WM_WTSSESSION_CHANGE
			switch w {
			case 2, 4, 6: // disconnect, sign out
				disconnected = true
			case 1, 3, 5: // reconnect, sign in
				disconnected = false
			case 7, 8: // lock, unlock
				locked = w == 7
			default:
				return 0
			}
			inputHost.stop()
			sessionUnavailable.Store(true)
			Inject(wire.Event{Kind: "release"})
			if disconnected || locked {
				stopFloating()
			}
			sessionUnavailable.Store(disconnected || locked)
			wakeHost()
			return 0
		case 0x11: // WM_QUERYENDSESSION
			return 1
		case 0x16: // WM_ENDSESSION
			if w != 0 {
				Inject(wire.Event{Kind: "release"})
				destroyWindow.Call(hwnd)
			}
			return 0
		case 0x10: // WM_CLOSE
			destroyWindow.Call(hwnd)
			return 0
		case 0x02: // WM_DESTROY
			inputHost.stop()
			if subscribed {
				wts.NewProc("WTSUnRegisterSessionNotification").Call(hwnd)
			}
			sessionUnavailable.Store(true)
			owner.Store(0)
			notify(2)
			user32.NewProc("PostQuitMessage").Call(0)
			return 0
		default:
			if restart != 0 && msg == restart && tray.window != 0 {
				notify(0)
				return 0
			}
		}
		result, _, _ := defWindowProc.Call(hwnd, msg, w, l)
		return result
	})
	wc := windowClass{instance: instance, name: class, proc: cb, icon: icon}
	wc.size = uint32(unsafe.Sizeof(wc))
	if atom, _, _ := user32.NewProc("RegisterClassExW").Call(uintptr(unsafe.Pointer(&wc))); atom == 0 {
		message("无法注册 Windows 托盘窗口。")
		return
	}
	defer user32.NewProc("UnregisterClassW").Call(uintptr(unsafe.Pointer(class)), instance)
	hwnd, _, _ := user32.NewProc("CreateWindowExW").Call(0x08080080, uintptr(unsafe.Pointer(class)),
		uintptr(unsafe.Pointer(utf16Ptr("OmniKVM"))), 0x80000000, 0, 0, 0, 0, 0, 0, instance, 0)
	if hwnd == 0 {
		message("无法创建 Windows 托盘窗口。")
		return
	}
	tray.window = hwnd
	if !notify(0) {
		destroyWindow.Call(hwnd)
		message("无法显示系统托盘图标，请确认 Windows 资源管理器已运行。")
		return
	}
	inputHost.init(hwnd, instance, capture)
	owner.Store(hwnd)
	wakeHost()
	if register := wts.NewProc("WTSRegisterSessionNotification"); register.Find() == nil {
		if ok, _, _ := register.Call(hwnd, 0); ok != 0 {
			subscribed = true
		}
	}
	if started != nil {
		started()
	}
	go showUI(url)
	getMessage := user32.NewProc("GetMessageW")
	translate := user32.NewProc("TranslateMessage")
	dispatch := user32.NewProc("DispatchMessageW")
	var m windowMessage
	for {
		n, _, _ := getMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(n) <= 0 {
			break
		}
		translate.Call(uintptr(unsafe.Pointer(&m)))
		dispatch.Call(uintptr(unsafe.Pointer(&m)))
	}
	if owner.Load() != 0 {
		destroyWindow.Call(hwnd)
	}
}

// ShowError reports startup failures when no console is attached.
func ShowError(s string) { message(s) }

// QuitForUpdate posts WM_CLOSE to the tray thread. Its ordinary destruction
// path releases held inputs and the single-instance mutex at process exit.
func QuitForUpdate() {
	if hwnd := owner.Load(); hwnd != 0 {
		postMessage.Call(hwnd, 0x10, 0, 0)
	}
}
