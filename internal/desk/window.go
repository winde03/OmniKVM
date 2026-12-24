package desk

import (
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"omnikvm/internal/window"
	"omnikvm/internal/wire"
)

// Reserve space on the paired connection for transfers even with several
// 4K previews open. A legacy pair still negotiates one foreground window.
const maxSharedWindows = 4

type WindowNative struct {
	Begin  func(x, y int) window.Drag
	At     func(x, y int) window.Source
	Show   func(title string, x, y int, send func(window.Input) bool) window.View
	Signal func(active bool, stop func())
}

type windowEntry struct {
	Game  *window.Game `json:"game,omitempty"`
	Stats *gameStats   `json:"stats,omitempty"`
	Mode  window.Mode  `json:"mode,omitempty"`
	FPS   *int         `json:"fps,omitempty"`
	ID    string       `json:"id"`
	Title string       `json:"title"`
}

type windowStatus struct {
	GameKeys  bool          `json:"gameKeys,omitempty"`
	Game      *window.Game  `json:"game,omitempty"`
	GameStart bool          `json:"gameStart"`
	Grant     string        `json:"grant,omitempty"`
	Supported bool          `json:"supported"`
	Allowed   bool          `json:"allowed"`
	Active    bool          `json:"active"`
	Title     string        `json:"title,omitempty"`
	Notice    string        `json:"notice,omitempty"`
	Multi     bool          `json:"multi"`
	Limit     int           `json:"limit"`
	Sessions  []windowEntry `json:"sessions"`
}

type windowManager struct {
	grant, allowed, notice string
	drag                   window.Drag
	restore                window.Source
	// The router's serial is monotonic over all drops on a single host.
	// Also check the authenticated peer and the exact session pointer.
	sessions  map[int64]*windowSession
	input     *windowSession
	returned  chan struct{} // only allocated if a click overtakes KVM release
	nextClick atomic.Uint64 // Mac AppKit order, before the per-window queues
	lastClick uint64        // Windows rejects a delayed click from another stream
	activate  sync.Mutex    // serialize foreground requests outside the app lock
}

type windowSession struct {
	game                              gameSession
	mode                              window.Mode // protected by App.mu
	frames                            receivedFrames
	peer, panelID                     string
	serial                            int64
	x, y                              int
	title                             string
	source                            window.Source
	view                              window.View
	conn                              net.Conn
	done                              chan struct{}
	opening, lossless, multi, blocked bool
	revision, nativeRevision          uint64
	w, h                              int
	lastFrame                         time.Time
	feedback                          string
}

func (w *windowManager) find(peer string, serial int64) *windowSession {
	if s := w.sessions[serial]; s != nil && s.peer == peer {
		return s
	}
	return nil
}
func (w *windowManager) live(s *windowSession) bool { return s != nil && w.sessions[s.serial] == s }
func (w *windowManager) streaming() bool {
	for _, s := range w.sessions {
		if s.source != nil && s.conn != nil {
			return true
		}
	}
	return false
}
func (a *App) canWindow(id string) bool {
	peer, ok := a.online[id]
	if !a.running || !ok {
		return false
	}
	if a.prefs.Role == "host" {
		return a.local.OS == "darwin" && peer.OS == "windows" && a.native.Window.Show != nil
	}
	return a.local.OS == "windows" && peer.OS == "darwin" && a.native.Window.Begin != nil && a.native.Window.At != nil
}

func (a *App) windowInfo() *windowStatus {
	var st *windowStatus
	for id := range a.online {
		if !a.canWindow(id) {
			continue
		}
		if st == nil {
			st = &windowStatus{Notice: a.windows.notice, Grant: a.windows.grant, Limit: 1, Sessions: []windowEntry{}}
		}
		if a.flags[id]&windowFlag == 0 {
			continue
		}
		st.Supported = true
		if a.prefs.Role == "host" && a.flags[id]&(multiWindowFlag|motionWindowFlag|gameWindowFlag) == (multiWindowFlag|motionWindowFlag|gameWindowFlag) {
			config := a.prefs.Game
			st.Game = &config
			st.GameKeys = a.flags[id]&gameKeysFlag != 0
			st.GameStart = a.prefs.GameStart
		}
		if a.flags[id]&multiWindowFlag != 0 {
			st.Multi = true
			st.Limit = maxSharedWindows
		}
		if a.prefs.Role == "client" && a.windows.allowed == id || a.prefs.Role == "host" && a.flags[id]&allowWindowFlag != 0 {
			st.Allowed = true
		}
	}
	if st == nil {
		return nil
	}
	serials := make([]int64, 0, len(a.windows.sessions))
	for serial, s := range a.windows.sessions {
		if s.conn != nil {
			serials = append(serials, serial)
		}
	}
	slices.Sort(serials)
	for _, serial := range serials {
		s := a.windows.sessions[serial]
		st.Active, st.Title = true, s.title
		entry := windowEntry{ID: s.panelID, Title: s.title}
		if s.mode.Valid() && s.view != nil {
			fps := s.frames.count(time.Now())
			entry.Mode, entry.FPS = s.mode, &fps
			if s.game.enabled {
				config, stats := s.game.config, s.game.stats
				entry.Game = &config
				if stats.Codec != "" {
					entry.Stats = &stats
				}
			}
		}
		st.Sessions = append(st.Sessions, entry)
	}
	return st
}
func (a *App) setWindowAllowed(enabled bool, peer, grant string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.prefs.Role != "client" || a.local.OS != "windows" {
		return errors.New("请在 Windows 从控开启窗口共享")
	}
	if !enabled {
		a.revokeWindow()
		return nil
	}
	for id := range a.online {
		if peer == id && grant != "" && a.windows.grant == grant && a.ready() && a.canWindow(id) && a.flags[id]&(readyFlag|windowFlag) == readyFlag|windowFlag {
			a.windows.allowed = id
			a.windows.notice = ""
			a.status(id)
			return nil
		}
	}
	return errors.New("请先连接已就绪的新版 Mac 主机")
}
func (a *App) revokeWindow() {
	peer := a.windows.allowed
	if a.local.OS == "windows" {
		a.windows.grant = rand.Text()
	}
	a.windows.allowed = ""
	a.windows.drag = nil
	a.windows.lastClick = 0
	if src := a.windows.restore; src != nil {
		src.Close()
		a.windows.restore = nil
	}
	a.endWindows("")
	if _, online := a.online[peer]; online && a.running {
		a.status(peer)
	}
}

func (a *App) revokePeerWindows(id string) {
	if a.windows.allowed == id {
		a.revokeWindow()
	} else {
		a.endWindows(id)
	}
}

// All local stop paths dispose the stream, never the Windows application.
// The panel ID changes on each open so a stale stop cannot affect a new view.
func (a *App) stopWindows(id string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if id == "" {
		a.endWindows("")
		return nil
	}
	for _, s := range a.windows.sessions {
		if s.panelID == id {
			a.endWindow(s, "")
			return nil
		}
	}
	return errors.New("这个浮窗已关闭")
}
func (a *App) raiseWindow(id string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, s := range a.windows.sessions {
		if id != "" && s.panelID == id {
			if view, ok := s.view.(interface{ Raise() }); ok {
				view.Raise()
				return nil
			}
		}
	}
	return errors.New("这个浮窗已关闭")
}

func (a *App) endWindows(peer string) {
	for _, s := range a.windows.sessions {
		if peer == "" || s.peer == peer {
			a.endWindow(s, "")
		}
	}
	if peer == "" {
		a.windows.notice = ""
	}
}
func (a *App) endWindow(s *windowSession, notice string) {
	if !a.windows.live(s) {
		return
	}
	delete(a.windows.sessions, s.serial)
	if a.windows.input == s {
		a.windows.input = nil
	}
	a.windows.notice = notice
	close(s.done)
	if s.source != nil {
		if s.conn != nil && !a.windows.streaming() && a.native.Window.Signal != nil {
			a.native.Window.Signal(false, nil)
		}
		s.source.Close()
		a.syncCursor()
	}
	if s.view != nil {
		// The picture stream reader might still be waiting for a handoff
		// or a foreground request. Cancel that session on the independent
		// control connection as well. This is never a native window command.
		if s.multi && a.canWindow(s.peer) {
			a.node.Send(s.peer, wire.Message{Type: "window-detach", Size: s.serial})
		}
		s.view.Close()
	}
	if s.conn != nil {
		go s.conn.Close()
	}
}
func (a *App) finishWindow(s *windowSession, notice string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.endWindow(s, notice)
}
func (a *App) startWindow(s *windowSession) bool {
	w := &a.windows
	if s.serial <= 0 || w.sessions[s.serial] != nil {
		return false
	}
	if !s.multi {
		a.endWindows(s.peer)
	}
	if len(w.sessions) >= maxSharedWindows {
		w.notice = fmt.Sprintf("最多同时共享 %d 个窗口，请先关闭一个浮窗。", maxSharedWindows)
		return false
	}
	if w.sessions == nil {
		w.sessions = make(map[int64]*windowSession)
	}
	w.notice = ""
	s.done = make(chan struct{})
	s.panelID = rand.Text()
	w.sessions[s.serial] = s
	go func() {
		select {
		case <-s.done:
		case <-time.After(8 * time.Second):
			a.mu.Lock()
			defer a.mu.Unlock()
			if s.conn == nil {
				a.endWindow(s, "打开浮窗超时，请重新拖动。")
			}
		}
	}()
	return true
}

// A duplicate drop creates no capture connection. Restore the drag position
// after delivering the real mouse-up, then discard only the temporary source.
func (a *App) discardDrop(src window.Source, drag bool) {
	if !drag {
		src.Close()
		return
	}
	if prev := a.windows.restore; prev != nil {
		prev.Close()
	}
	a.windows.restore = src
}
func (a *App) restoreDrop() {
	src := a.windows.restore
	if src == nil {
		return
	}
	a.windows.restore = nil
	go func() {
		defer src.Close()
		if r, ok := src.(interface{ RestoreDrop() }); ok {
			r.RestoreDrop()
		}
	}()
}

func (a *App) windowMessage(id string, m wire.Message) {
	if !a.ready() || !a.canWindow(id) || a.flags[id]&(readyFlag|windowFlag) != readyFlag|windowFlag || m.Size <= 0 {
		return
	}
	multi := a.flags[id]&multiWindowFlag != 0
	w := &a.windows
	if a.prefs.Role == "host" {
		if (m.Type != "window-ready" && m.Type != "window-full") || a.flags[id]&allowWindowFlag == 0 {
			return
		}
		x, y, ok := a.router.takeWindow(id, m.Size)
		if !ok {
			a.node.Send(id, wire.Message{Type: "window-reject", Size: m.Size})
			return
		}
		if multi && m.Type == "window-full" {
			w.notice = fmt.Sprintf("最多同时共享 %d 个窗口，请先关闭一个浮窗。", maxSharedWindows)
			return
		}
		if multi && m.ID != "" {
			old, err := strconv.ParseInt(m.ID, 10, 64)
			if prev := w.find(id, old); err == nil && prev != nil && prev.multi {
				if v, ok := prev.view.(interface{ Raise() }); ok {
					v.Raise()
				}
				w.notice = ""
			}
			return
		}
		s := &windowSession{peer: id, serial: m.Size, x: x, y: y, multi: multi}
		if multi && a.flags[id]&motionWindowFlag != 0 {
			s.mode = window.Auto
		}
		if !a.startWindow(s) {
			a.node.Send(id, wire.Message{Type: "window-reject", Size: m.Size})
			return
		}
		accept := wire.Message{Type: "window-accept", Size: m.Size, Text: "png-v1"}
		if s.mode.Valid() && a.flags[id]&gameWindowFlag != 0 {
			s.game.enabled = true
			s.game.keys = a.flags[id]&gameKeysFlag != 0
			s.game.config = a.prefs.Game
			if a.prefs.GameStart {
				s.mode = window.Smooth
			}
			accept.Name, accept.ID = gameOffer(s.game.config), string(s.mode)
		}
		if !a.node.Send(id, accept) {
			a.endWindow(s, "窗口连接已断开。")
		}
		return
	}
	if w.allowed != id {
		return
	}
	switch m.Type {
	case "window-game":
		s := w.find(id, m.Size)
		g, ok := readGame(m.Text)
		if ok && s != nil && s.source != nil && s.conn != nil && s.game.enabled && a.flags[id]&gameWindowFlag != 0 {
			s.game.config = g
			s.mode = window.Smooth
			s.game.disable = false
			s.game.refresh++
		}
	case "window-mode":
		s := w.find(id, m.Size)
		mode := window.Mode(m.Text)
		if s != nil && s.source != nil && s.conn != nil && s.mode.Valid() && mode.Valid() && multi && a.flags[id]&motionWindowFlag != 0 {
			s.mode = mode
			s.game.disable = false
			s.game.refresh++
		}
	case "window-detach":
		if s := w.find(id, m.Size); s != nil && s.multi && s.source != nil {
			a.endWindow(s, "")
		}
	case "window-drop", "window-pick":
		if !a.inputOpen || m.Event.X != a.pointerX || m.Event.Y != a.pointerY || w.sessions[m.Size] != nil {
			return
		}
		var src window.Source
		drag := m.Type == "window-drop"
		if drag {
			if w.drag != nil {
				src = w.drag.Drop(m.Event.X, m.Event.Y)
			}
		} else if w.drag == nil {
			src = a.native.Window.At(m.Event.X, m.Event.Y)
		}
		if src == nil {
			return
		}
		if multi {
			if same, ok := src.(interface{ SameWindow(window.Source) bool }); ok {
				for _, prev := range w.sessions {
					if prev.peer == id && prev.source != nil && same.SameWindow(prev.source) {
						a.discardDrop(src, drag)
						w.notice = ""
						a.node.Send(id, wire.Message{Type: "window-ready", Size: m.Size, ID: strconv.FormatInt(prev.serial, 10)})
						return
					}
				}
			}
		}
		s := &windowSession{peer: id, serial: m.Size, source: src, multi: multi}
		if !a.startWindow(s) {
			a.discardDrop(src, drag)
			a.node.Send(id, wire.Message{Type: "window-full", Size: m.Size})
			return
		}
		if !a.node.Send(id, wire.Message{Type: "window-ready", Size: m.Size}) {
			a.endWindow(s, "窗口连接已断开。")
		}
	case "window-accept", "window-reject":
		s := w.find(id, m.Size)
		if s == nil || s.opening || s.source == nil {
			return
		}
		if m.Type == "window-reject" || a.inputOpen || s.multi != multi {
			a.endWindow(s, "")
			return
		}
		s.lossless = m.Text == "png-v1"
		if multi && s.lossless && a.flags[id]&motionWindowFlag != 0 {
			s.mode = window.Auto
		}
		if s.mode.Valid() && a.flags[id]&gameWindowFlag != 0 {
			if g, ok := readGame(m.Name); ok && (m.ID == "auto" || m.ID == "smooth") {
				s.game.enabled = true
				s.game.keys = a.flags[id]&gameKeysFlag != 0
				s.game.config = g
				s.mode = window.Mode(m.ID)
				if src, ok := s.source.(interface{ SetDirected(bool) }); ok {
					src.SetDirected(true)
				}
			}
		}
		if src, ok := s.source.(interface{ SetMulti(bool) }); ok {
			src.SetMulti(s.multi)
		}
		s.opening = true
		go a.streamWindow(s)
	}
}
func (a *App) trackWindowInput(id string, e wire.Event) {
	if e.Kind == "move" {
		a.pointerX, a.pointerY = e.X, e.Y
	}
	if a.windows.allowed != id || e.Kind != "button" || e.Code != 0 {
		return
	}
	a.windows.drag = nil
	if e.Down && e.X == a.pointerX && e.Y == a.pointerY {
		a.windows.drag = a.native.Window.Begin(e.X, e.Y)
	}
}

func (a *App) pauseWindow(s *windowSession) {
	if s != nil && s.source != nil && s.conn != nil {
		if a.windows.input == s {
			a.windows.input = nil
		}
		s.source.Apply(window.Input{Kind: "release"})
		s.blocked = true
		s.feedback = ""
		s.nativeRevision = 0
		s.revision++
	}
}

func (a *App) pauseAllWindows() {
	for _, s := range a.windows.sessions {
		a.pauseWindow(s)
	}
}
