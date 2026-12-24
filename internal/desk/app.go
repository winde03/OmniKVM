package desk

import (
	"crypto/rand"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"omnikvm/internal/drop"
	"omnikvm/internal/layout"
	"omnikvm/internal/link"
	"omnikvm/internal/update"
	"omnikvm/internal/window"
	"omnikvm/internal/wire"
)

// Native services are replaceable so fully paired sessions can be exercised
// without observing or synthesizing input on the computer running the tests.
type Native struct {
	QuitForUpdate    func()
	Window           WindowNative
	Screens          func() []wire.Screen
	InputStatus      func(host bool) wire.InputStatus
	Request          func(reveal bool)
	Enable           func(bool)
	Remote           func(bool, int, int)
	IdleCursor       func(bool)
	Inject           func(wire.Event)
	ClipboardVersion func() uint64
	ReadText         func() (string, bool)
	WriteText        func(string) bool
	OpenDir          func(string) error
}

type App struct {
	updates            *updater
	upgrading          bool // guarded by ops
	transfers          int  // guarded by mu
	windows            windowManager
	pointerX, pointerY int
	ops                sync.Mutex // serialize lifecycle and preference changes, never in hooks
	mu                 sync.Mutex
	dir, folder        string
	native             Native
	node               *link.Node
	drops              *drop.Manager
	router             router
	prefs              preferences
	local              wire.Device
	running            bool
	inputStatus        wire.InputStatus
	resumeError        string
	online             map[string]wire.Device
	relayed            map[string]filePeer
	flags              map[string]int64
	tiles              []layout.Tile
	mirror             *deskView
	viewChanged        chan struct{}
	clips              chan clipMessage
	clipEpoch          uint64
	clipInfo           string
	inputOpen          bool
	cursorIdle         bool
	quit               chan struct{}
	closeOnce          sync.Once
	loopback           bool
}

const (
	readyFlag int64 = 1 << iota
	clipFlag
	windowFlag
	allowWindowFlag
	multiWindowFlag
	motionWindowFlag
	gameWindowFlag
	gameKeysFlag
)

func New(dir, folder string, device wire.Device, native Native) (*App, error) {
	return newApp(dir, folder, device, native, false)
}
func newApp(dir, folder string, device wire.Device, native Native, loopback bool) (*App, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	p, err := readConfig(dir)
	if err != nil {
		return nil, err
	}
	a := &App{
		prefs: p, dir: dir, folder: folder, native: native, loopback: loopback,
		online: make(map[string]wire.Device), flags: make(map[string]int64),
		clips: make(chan clipMessage, 4), quit: make(chan struct{}),
	}
	if !loopback && update.Version != "" && native.QuitForUpdate != nil {
		a.updates = newUpdater(update.Version, !p.DisableUpdates, update.NewClient())
	}
	device.Screens = native.Screens()
	factory := link.New
	if loopback {
		factory = link.NewLoopback
	}
	relay := &drop.Relay{Route: a.fileRoute, IsHost: a.isHost}
	node, err := factory(dir, device, link.Hooks{Online: a.onConnect, Offline: a.onDisconnect, Receive: a.receive, Bulk: a.trackBulk(relay.Bulk), Window: a.acceptWindow})
	if err != nil {
		return nil, err
	}
	a.node = node
	a.local = node.Local()
	relay.Dial = node.DialBulk
	relay.LocalID = a.local.ID
	a.drops = drop.New(folder, relay.DialBulk)
	relay.Receive = a.drops.Bulk
	a.router.hostID = a.local.ID
	a.router.remote = native.Remote
	a.router.send = node.Send
	// Read permissions only once a role has been selected.
	a.rebuild()
	go a.watch()
	go a.shareFocus()
	go a.clipboard()
	return a, nil
}

func (a *App) Capture(e wire.Event) bool { return a.router.capture(e) }

func (a *App) Close() {
	a.closeOnce.Do(func() {
		close(a.quit)
		var done chan struct{}
		a.mu.Lock()
		if a.updates != nil {
			a.updates.cancelLocked()
			done = a.updates.installDone
		}
		a.mu.Unlock()
		if done != nil {
			<-done
		}
		a.ops.Lock()
		defer a.ops.Unlock()
		a.stop()
	})
}

// Resume runs once the desktop has installed its input callbacks and
// session notifications. A fresh install waits for an explicit role choice.
// Only the transport decides when a previously approved peer is online.
func (a *App) Resume() {
	a.ops.Lock()
	defer a.ops.Unlock()
	select {
	case <-a.quit:
		return
	default:
	}
	a.scheduleUpdates()
	if a.upgrading || a.running || a.prefs.Paused || a.prefs.Role == "" {
		return
	}
	if err := a.start(a.prefs.Role); err != nil {
		a.mu.Lock()
		a.resumeError = "未能恢复上次共享。" + err.Error()
		a.mu.Unlock()
	}
}

// Caller holds a.ops. Node.Start launches its workers asynchronously. Hold
// a.mu until the new role is committed, so a fast reconnect cannot arrive
// before we are ready for it. Never wait for Node.Stop with a.mu held.
func (a *App) start(role string) error {
	if role != "client" && role != "host" {
		return errors.New("请选择主机或从控")
	}
	if a.running {
		return errors.New("请先停止当前共享")
	}
	status := a.native.InputStatus(role == "host")
	a.mu.Lock()
	if err := a.node.Start(role); err != nil {
		a.mu.Unlock()
		return fmt.Errorf("无法启动局域网共享，请检查网络权限或端口占用（%w）", err)
	}
	p := a.prefs
	if p.Role != role || p.Paused {
		p.Role, p.Paused = role, false
		if err := p.save(a.dir); err != nil {
			a.mu.Unlock()
			a.node.Stop()
			return fmt.Errorf("无法保存共享设置（%w）", err)
		}
		a.prefs = p
	}
	a.resumeError = ""
	a.inputStatus = status
	a.running = true
	a.clipEpoch++
	a.rebuild()
	a.mu.Unlock()
	return nil
}

// Stopping by choice must persist. Closing the application or losing a
// connection must leave the saved startup preference alone.
func (a *App) pause() error {
	a.stop()
	a.mu.Lock()
	a.prefs.Paused = true
	a.resumeError = ""
	p := a.prefs
	a.mu.Unlock()
	if err := p.save(a.dir); err != nil {
		return fmt.Errorf("共享已停止，但未能保存此状态。下次打开时可能自动连接（%w）", err)
	}
	return nil
}

func (a *App) stop() {
	a.mu.Lock()
	a.running = false
	a.inputStatus = ""
	a.clipEpoch++
	a.clipInfo = ""
	a.revokeWindow()
	for id := range a.online {
		a.router.allowWindow(id, false)
	}
	clear(a.online)
	clear(a.relayed)
	a.mirror = nil
	a.wakePanel()
	clear(a.flags)
	a.release()
	a.rebuild()
	a.mu.Unlock()
	a.drops.Stop()
	a.node.Stop()
}

func (a *App) ready() bool {
	return a.running && a.inputStatus == wire.InputReady
}

// Called under a.mu. Node.Send only enqueues frames.
func (a *App) status(id string) {
	var flags int64
	if a.ready() {
		flags |= readyFlag
	}
	if a.canWindow(id) {
		flags |= windowFlag | multiWindowFlag | motionWindowFlag | gameWindowFlag | gameKeysFlag
		if a.windows.allowed == id {
			flags |= allowWindowFlag
		}
	}
	if a.prefs.Settings.Clip {
		flags |= clipFlag
	}
	a.node.Send(id, wire.Message{Type: "status", Size: flags})
}
func (a *App) release() {
	a.windows.drag = nil
	if a.inputOpen {
		a.native.Inject(wire.Event{Kind: "release"})
		a.inputOpen = false
		if a.windows.returned != nil {
			close(a.windows.returned)
			a.windows.returned = nil
		}
		a.restoreDrop()
	}
}

// Called under a.mu. Only hide a receiver's pointer while a ready host
// owns the shared mouse. Native code can reveal it on local mouse movement,
// so avoid re-hiding on unrelated settings updates or status messages.
func (a *App) syncCursor() {
	idle := false
	if a.running && a.ready() && a.prefs.Role == "client" && !a.inputOpen && len(a.local.Screens) != 0 {
		for id, host := range a.online {
			if a.flags[id]&readyFlag != 0 && len(host.Screens) != 0 {
				idle = true
				break
			}
		}
	}
	// The receiver's one-pixel parking window must not cover hit
	// tests at a real client coordinate during interactive sharing.
	if a.windows.streaming() {
		idle = false
	}
	if idle != a.cursorIdle {
		a.cursorIdle = idle
		if a.native.IdleCursor != nil {
			a.native.IdleCursor(idle)
		}
	}
}

func (a *App) onConnect(d wire.Device) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.running {
		return
	}
	if _, found := a.online[d.ID]; !found && a.local.OS == "windows" && a.prefs.Role == "client" && d.OS == "darwin" {
		a.windows.grant = rand.Text()
	}
	a.online[d.ID] = d
	a.status(d.ID)
	a.publishRoster()
	a.rebuild()
}
func (a *App) onDisconnect(id string) {
	a.mu.Lock()
	delete(a.online, id)
	a.router.allowWindow(id, false)
	a.revokePeerWindows(id)
	clear(a.relayed)
	a.mirror = nil
	a.wakePanel()
	a.publishRoster()
	delete(a.flags, id)
	a.release()
	a.rebuild()
	a.mu.Unlock()
	a.drops.CancelPeer(id)
}
func (a *App) receive(id string, m wire.Message) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.running {
		return
	}
	if _, ok := a.online[id]; !ok {
		return
	}
	switch m.Type {
	case "desk", "focus":
		a.acceptView(id, m)
	case "roster":
		a.acceptRoster(id, m.Text)
	case "window-drop", "window-pick", "window-ready", "window-full", "window-accept", "window-reject", "window-detach", "window-mode", "window-game":
		a.windowMessage(id, m)
	case "status":
		flags := m.Size & (clipFlag | readyFlag | windowFlag | allowWindowFlag | multiWindowFlag | motionWindowFlag | gameWindowFlag | gameKeysFlag)
		good := a.canWindow(id) && flags&(readyFlag|windowFlag) == readyFlag|windowFlag
		allow := good && a.prefs.Role == "host" && flags&allowWindowFlag != 0
		a.router.allowWindow(id, allow)
		old := a.flags[id]
		// A permission prompt presented in one mode must not grant a
		// different scope if the peer's advertised capabilities change.
		if a.local.OS == "windows" && a.prefs.Role == "client" && (old^flags)&(multiWindowFlag|gameKeysFlag) != 0 {
			a.windows.grant = rand.Text()
		}
		if !good || (a.prefs.Role == "host" && !allow) || (old^flags)&(multiWindowFlag|gameKeysFlag) != 0 {
			a.revokePeerWindows(id)
		}
		a.flags[id] = flags
		if old&clipFlag == 0 && flags&clipFlag != 0 {
			a.clipEpoch++
		}
		if old&readyFlag != flags&readyFlag {
			if flags&readyFlag == 0 {
				a.release()
			}
			a.rebuild()
		}
	case "input":
		if a.prefs.Role != "client" || !a.ready() || !validInput(m.Event) {
			return
		}
		if m.Event.Kind == "release" {
			a.release()
			a.syncCursor()
			return
		}
		if a.flags[id]&readyFlag == 0 {
			return
		}
		if m.Event.Kind == "move" && !a.inputOpen {
			a.pauseAllWindows()
			a.inputOpen = true
			a.syncCursor()
		}
		if a.inputOpen {
			a.trackWindowInput(id, m.Event)
			a.native.Inject(mapInput(m.Event, a.online[id].OS, a.local.OS))
			if m.Event.Kind == "button" && m.Event.Code == 0 && !m.Event.Down {
				a.restoreDrop()
			}
		}
	case "clip":
		if a.prefs.Settings.Clip && a.flags[id]&clipFlag != 0 && validText(m.Text) {
			select {
			case a.clips <- clipMessage{id, m.Text, a.clipEpoch}:
			default:
			}
		}
	}
}

func compareDevices(a, b wire.Device) int {
	if a.OS != b.OS {
		return strings.Compare(b.OS, a.OS)
	}
	return strings.Compare(a.ID, b.ID)
}

func (a *App) build(p preferences) []layout.Tile {
	if p.Role != "host" {
		return layout.Build(a.local, nil, nil)
	}
	var devices []wire.Device
	if a.running {
		for _, d := range a.online {
			devices = append(devices, d)
		}
		slices.SortFunc(devices, compareDevices)
	}
	return layout.Build(a.local, devices, p.Positions)
}

// Only activate the tap when an explicitly paired receiver can take input.
func (a *App) rebuild() {
	a.tiles = a.build(a.prefs)
	usable := make([]layout.Tile, 0, len(a.tiles))
	hasRemote := false
	for _, t := range a.tiles {
		if t.Device == a.local.ID {
			usable = append(usable, t)
		} else if a.flags[t.Device]&readyFlag != 0 {
			usable = append(usable, t)
			hasRemote = true
		}
	}
	host := a.running && a.prefs.Role == "host" && hasRemote && len(a.local.Screens) > 0
	a.router.configure(usable, host && a.ready(), a.prefs.Settings)
	// When an authorized tap could not start, keep only its retry loop
	// alive. Do not route input or advertise readiness until it recovers.
	a.native.Enable(host && (a.ready() || a.inputStatus == wire.InputCapture))
	a.syncCursor()
	a.publishDesk()
}

func (a *App) watch() {
	ticker := time.NewTicker(1500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-a.quit:
			return
		case <-ticker.C:
			a.refresh()
		}
	}
}
func (a *App) refresh() {
	a.ops.Lock()
	defer a.ops.Unlock()
	a.refreshLocked()
}

// Both the periodic check and the explicit recheck run with a.ops held.
func (a *App) refreshLocked() {
	screens := a.native.Screens()
	var status wire.InputStatus
	if a.running {
		status = a.native.InputStatus(a.prefs.Role == "host")
	}
	a.mu.Lock()
	changed := !slices.Equal(a.local.Screens, screens)
	if changed {
		a.local.Screens = screens
	}
	if status != a.inputStatus {
		a.clipEpoch++
		a.inputStatus = status
		if !a.ready() {
			a.revokeWindow()
			a.release()
		}
		for id := range a.online {
			a.status(id)
		}
		a.rebuild()
	} else if changed {
		a.rebuild()
	}
	a.mu.Unlock()
	if changed {
		a.node.UpdateScreens(screens)
	}
}

type action struct {
	Game    window.Game `json:"game"`
	Action  string      `json:"action"`
	Mode    string      `json:"mode"`
	Role    string      `json:"role"`
	ID      string      `json:"id"`
	Code    string      `json:"code"`
	Address string      `json:"address"`
	Device  string      `json:"device"`
	Screen  string      `json:"screen"`
	Key     string      `json:"key"`
	Value   bool        `json:"value"`
	layout.Placement
}

// The destination is the same immutable path passed to drop.New. Never use
// a path from an incoming transfer or from the web view. Launching Explorer
// can take time, so do not hold the lifecycle lock across a shell request.
func (a *App) openReceiveDir() error {
	select {
	case <-a.quit:
		return errors.New("程序正在关闭")
	default:
	}
	if !filepath.IsAbs(a.folder) {
		return errors.New("接收目录无效，请检查本机用户目录")
	}
	if err := os.MkdirAll(a.folder, 0700); err != nil {
		return fmt.Errorf("无法创建接收目录，请检查目录权限或同名文件（%w）", err)
	}
	if a.native.OpenDir == nil {
		return errors.New("请复制下方的接收路径，手动打开文件夹")
	}
	if err := a.native.OpenDir(a.folder); err != nil {
		return fmt.Errorf("无法打开接收目录，请尝试复制路径手动打开（%w）", err)
	}
	return nil
}

func (a *App) act(v action) error {
	if v.Action == "folder" {
		return a.openReceiveDir()
	}
	if v.Action == "return" {
		a.router.reset()
		return nil
	}
	a.ops.Lock()
	defer a.ops.Unlock()
	select {
	case <-a.quit:
		return errors.New("程序正在关闭")
	default:
	}
	if a.upgrading {
		return errors.New("正在安装更新")
	}
	switch v.Action {
	case "update-auto", "update-check", "update-install", "update-cancel":
		return a.updateAction(v)
	case "start":
		return a.start(v.Role)
	case "stop":
		return a.pause()
	case "access", "reveal", "recheck":
		if !a.running {
			return errors.New("请先选择主机或从控")
		}
		a.refreshLocked()
		if v.Action != "recheck" && a.inputStatus == wire.InputAccessibility {
			a.native.Request(v.Action == "reveal")
		}
		return nil
	case "window-allow":
		return a.setWindowAllowed(v.Value, v.ID, v.Code)
	case "window-stop":
		return a.stopWindows(v.ID)
	case "window-game":
		return a.gameSettings(v)
	case "window-mode":
		return a.setWindowMode(v.ID, v.Mode)
	case "window-raise":
		return a.raiseWindow(v.ID)
	case "connect":
		return a.node.Connect(strings.TrimSpace(v.Address))
	case "approve":
		if v.Code == "" {
			return errors.New("请重新核对配对码")
		}
		return a.node.ApproveCode(v.ID, v.Code)
	case "forget":
		return a.node.Forget(v.ID)
	case "accept":
		return a.drops.Accept(v.ID)
	case "cancel":
		return a.drops.Cancel(v.ID)
	}
	p := a.prefs
	switch v.Action {
	case "setting":
		switch v.Key {
		case "clip":
			p.Settings.Clip = v.Value
		case "map":
			p.Settings.Map = v.Value
		case "clamp":
			p.Settings.Clamp = v.Value
		default:
			return errors.New("未知设置")
		}
	case "place":
		if err := a.place(&p, v); err != nil {
			return err
		}
	case "reset":
		if !a.running || p.Role != "host" {
			return errors.New("请在主机上恢复布局")
		}
		p.Positions = map[string]layout.Placement{}
	default:
		return errors.New("无效操作")
	}
	if err := p.save(a.dir); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	clipChanged := a.prefs.Settings.Clip != p.Settings.Clip
	a.prefs = p
	if clipChanged {
		a.clipEpoch++
		a.clipInfo = ""
		for id := range a.online {
			a.status(id)
		}
	}
	a.rebuild()
	return nil
}

func (a *App) place(p *preferences, v action) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.running || a.prefs.Role != "host" {
		return errors.New("请在主机上排列屏幕")
	}
	if v.X < -1000000 || v.X > 1000000 || v.Y < -1000000 || v.Y > 1000000 || v.Rotation < 0 || v.Rotation > 270 || v.Rotation%90 != 0 || v.Scale < 25 || v.Scale > 400 {
		return errors.New("请检查位置、角度与缩放范围")
	}
	p.Positions = maps.Clone(p.Positions)
	found := false
	for _, t := range a.tiles {
		key := t.Device + "/" + t.Screen.ID
		if t.Device == v.Device && t.Screen.ID == v.Screen {
			if t.Device == a.local.ID && (v.Rotation != t.Rotation || v.Scale != t.Scale) {
				return errors.New("本机屏幕的方向和缩放跟随系统设置")
			}
			p.Positions[key] = v.Placement
			found = true
		} else if t.Device != a.local.ID {
			// Freeze auto-placed peers when a display moves. Untouched
			// host displays continue to follow the OS.
			p.Positions[key] = layout.Placement{X: t.X, Y: t.Y, Rotation: t.Rotation, Scale: t.Scale}
		}
	}
	if !found {
		return errors.New("屏幕已离线")
	}
	tiles := a.build(*p)
	for i, t := range tiles {
		if t.Device != v.Device || t.Screen.ID != v.Screen {
			continue
		}
		for j, b := range tiles {
			if i != j && t.X < b.X+b.W && t.X+t.W > b.X && t.Y < b.Y+b.H && t.Y+t.H > b.Y {
				return errors.New("屏幕不能重叠，请将屏幕移到空白处后再调整")
			}
		}
	}
	return nil
}

type clipMessage struct {
	peer, text string
	epoch      uint64
}

func validText(text string) bool {
	return text != "" && len(text) <= 1<<20 && utf8.ValidString(text) && !strings.ContainsRune(text, 0)
}
func (a *App) clipPeers() ([]string, uint64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	var ids []string
	if a.running && a.prefs.Settings.Clip {
		for id, flags := range a.flags {
			if flags&clipFlag != 0 {
				ids = append(ids, id)
			}
		}
	}
	return ids, a.clipEpoch
}
func (a *App) broadcastClip(ids []string, m clipMessage) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.running || a.clipEpoch != m.epoch {
		return
	}
	for _, id := range ids {
		if id != m.peer && a.flags[id]&clipFlag != 0 {
			a.node.Send(id, wire.Message{Type: "clip", Text: m.text})
		}
	}
	verb := "已发送"
	if m.peer != "" {
		verb = "已接收"
	}
	a.clipInfo = fmt.Sprintf("%s · %s · %d 字节", verb, time.Now().Format("15:04:05"), len(m.text))
}

// Observe only an OS change counter while opted in. Read text only after a
// new copy, never on session start or during the first poll after unlocking.
// A successful remote write advances our counter and cannot echo back.
func (a *App) clipboard() {
	var seen, version uint64
	t := time.NewTicker(90 * time.Millisecond)
	defer t.Stop()
	for {
		var incoming clipMessage
		select {
		case <-a.quit:
			return
		case incoming = <-a.clips:
		case <-t.C:
		}
		ids, epoch := a.clipPeers()
		if len(ids) == 0 {
			version = 0
			continue
		}
		if incoming.peer != "" {
			if incoming.epoch == epoch && slices.Contains(ids, incoming.peer) && a.native.WriteText(incoming.text) {
				version = a.native.ClipboardVersion()
				seen = epoch
				a.broadcastClip(ids, incoming)
			}
			continue
		}
		now := a.native.ClipboardVersion()
		if now == 0 || version == 0 || seen != epoch || now == version {
			version = now
			seen = epoch
			continue
		}
		text, ok := a.native.ReadText()
		if now != a.native.ClipboardVersion() {
			continue
		}
		version = now
		if ok && validText(text) {
			a.broadcastClip(ids, clipMessage{text: text, epoch: epoch})
		}
	}
}
