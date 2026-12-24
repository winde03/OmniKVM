package desk

import (
	"encoding/json"
	"errors"
	"net"
	"time"

	"omnikvm/internal/link"
	"omnikvm/internal/window"
	"omnikvm/internal/wire"
)

type gameStats struct {
	Codec     string  `json:"codec"`
	Capture   string  `json:"capture"`
	Transport string  `json:"transport"`
	Width     int     `json:"width"`
	Height    int     `json:"height"`
	EncodeUS  int     `json:"encodeUs"`
	DecodeUS  int     `json:"decodeUs"`
	Fallback  string  `json:"fallback"`
	Mbps      float64 `json:"mbps"`
	RTTUS     int     `json:"rttUs"`
}
type gameSession struct {
	enabled bool
	keys    bool // negotiated for the lifetime of this window
	config  window.Game
	stats   gameStats
	disable bool
	refresh uint64
	port    int
	lost    int
	since   time.Time
	bytes   int
}

func gameOffer(g window.Game) string {
	b, _ := json.Marshal(g)
	return string(b)
}
func readGame(s string) (window.Game, bool) {
	var g window.Game
	if len(s) > 180 || json.Unmarshal([]byte(s), &g) != nil || !g.Valid() {
		return window.Game{}, false
	}
	return g, true
}
func (a *App) gameSettings(v action) error {
	if !v.Game.Valid() {
		return errors.New("请选择有效的编码、画质、帧率和码率")
	}
	a.mu.Lock()
	w := a.windowInfo()
	if !a.ready() || w == nil || w.Game == nil || !w.Allowed {
		a.mu.Unlock()
		return errors.New("请将两端升级至 0.4.0 并允许共享窗口")
	}
	var target *windowSession
	if v.ID != "" {
		for _, s := range a.windows.sessions {
			if s.panelID == v.ID && s.view != nil && s.game.enabled {
				target = s
				break
			}
		}
		if target == nil {
			a.mu.Unlock()
			return errors.New("该浮窗已关闭")
		}
	}
	p := a.prefs
	a.mu.Unlock()
	p.Game, p.GameStart = v.Game, v.Value
	if err := p.save(a.dir); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.prefs = p
	if target != nil {
		if !a.windows.live(target) || !a.node.Send(target.peer, wire.Message{Type: "window-game", Size: target.serial, Text: gameOffer(v.Game)}) {
			return errors.New("默认设置已保存，当前浮窗已断开")
		}
		target.changeMode(window.Smooth)
		target.game.config = v.Game
		target.game.stats = gameStats{}
		target.game.since, target.game.bytes = time.Time{}, 0
	}
	return nil
}

func (a *App) recordGame(s *windowSession, f window.Frame, decode time.Duration) {
	now := time.Now()
	a.mu.Lock()
	defer a.mu.Unlock()
	g := &s.game
	if !g.enabled {
		return
	}
	st := &g.stats
	if f.Status != "" {
		*st = gameStats{}
		g.bytes = 0
		g.since = time.Time{}
		return
	}
	if g.since.IsZero() {
		g.since = now
	}
	g.bytes += len(f.Image)
	if elapsed := now.Sub(g.since); elapsed >= time.Second {
		st.Mbps = float64(g.bytes) * 8 / elapsed.Seconds() / 1e6
		g.bytes = 0
		g.since = now
	}
	st.Codec, st.Capture = f.Codec, f.Capture
	st.Width, st.Height = f.EncWidth, f.EncHeight
	st.Fallback = f.Fallback
	if f.Codec == "" {
		st.Codec = "jpeg"
		if len(f.Image) > 0 && f.Image[0] == 137 {
			st.Codec = "png"
		}
		st.Transport = "TLS"
	} else if f.Stamp != 0 {
		st.Transport = "SRTP"
	} else if !f.Keyframe || st.Transport == "" {
		st.Transport = "TLS"
	}
	if f.Codec != "" && g.lost != 0 && f.Stamp == 0 {
		st.Transport = "TLS"
		st.Fallback = "UDP 视频分片丢失，本窗口已改用加密 TCP"
	}
	st.EncodeUS, st.DecodeUS = f.EncodeUS, int(decode.Microseconds())
}

// Up to three complete video frames may be outstanding on a fast link.
// The separate image protocol still allows only one unacknowledged frame.
// Damaged delta pictures force an IDR, then the stream uses reliable TLS.
type gameFlight struct {
	pending chan struct{}
	sender  *link.MediaSender
	tried   bool
}

func (q *gameFlight) close() {
	if q.sender != nil {
		q.sender.Close()
	}
}
func (q *gameFlight) send(c net.Conn, f window.Frame, port int, done <-chan struct{}) error {
	select {
	case q.pending <- struct{}{}:
	case <-done:
		return net.ErrClosed
	case <-time.After(3 * time.Second):
		return errFrameAck
	}
	if port != 0 && !q.tried {
		q.tried = true
		q.sender = link.OpenMediaSender(c, port)
	}
	if q.sender != nil && port != 0 && !f.Keyframe && len(f.Image) <= link.MaxDatagramFrame {
		f.Stamp = q.sender.Timestamp()
	}
	c.SetWriteDeadline(time.Now().Add(3 * time.Second))
	if err := window.WriteFrame(c, f); err != nil {
		return err
	}
	if f.Stamp != 0 {
		if err := q.sender.Send(f.Stamp, f.Image); err != nil {
			q.sender.Close()
			q.sender = nil
		}
	}
	return nil
}
func (a *App) videoFeedback(s *windowSession, q *gameFlight, i window.Input) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.windows.live(s) || !s.game.enabled {
		return false
	}
	if i.Kind == "video-port" {
		if s.game.port != 0 {
			return false
		}
		s.game.port = i.Code
		return true
	}
	select {
	case <-q.pending:
	default:
		return false
	}
	if i.Kind == "video-lost" {
		s.game.refresh++
		s.game.lost++
	}
	if i.Kind == "video-error" {
		s.game.disable = true
	}
	return true
}

// The native view can also switch input independently from its context
// menu. Do not reset that choice on a bitrate change or codec fallback.
func (s *windowSession) configureKeys() {
	if view, ok := s.view.(interface{ SetGameKeys(bool) }); ok && s.game.keys {
		view.SetGameKeys(s.mode == window.Smooth)
	}
}
func (s *windowSession) changeMode(mode window.Mode) {
	wasGame := s.mode == window.Smooth
	s.mode = mode
	if wasGame != (mode == window.Smooth) {
		s.configureKeys()
	}
}
