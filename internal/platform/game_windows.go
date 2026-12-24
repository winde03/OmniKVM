package platform

import (
	"omnikvm/internal/wincapture"
	"omnikvm/internal/window"
	"omnikvm/internal/winvideo"
	"runtime"
	"time"
)

type gameRequest struct {
	w, h     int
	revision uint64
	profile  window.Profile
	reply    chan picture
}
type gameWorker struct {
	requests chan gameRequest
	done     chan struct{}
}
type gameCapture struct {
	still                         picture
	src                           *sharedWindow
	revision                      uint64
	config                        window.Game
	capture                       *wincapture.Capture
	encoder                       *winvideo.Encoder
	codec, reason                 string
	w, h                          int
	nv12                          []byte
	xs                            []int
	refresh                       uint64
	started, lastInput, lastVideo time.Time
	hasPixels, hasKey             bool
}

// All WGC, D3D and Media Foundation work for a window runs in one MTA.
// The desktop and input hooks never wait for driver teardown.
func (s *sharedWindow) stopGameLocked() {
	if s.worker != nil {
		close(s.worker.done)
		s.worker = nil
	}
}
func (s *sharedWindow) gameLocked() *gameWorker {
	if s.worker == nil {
		s.worker = &gameWorker{requests: make(chan gameRequest), done: make(chan struct{})}
		go s.worker.run(s)
	}
	return s.worker
}
func (w *gameWorker) run(s *sharedWindow) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	ole := systemLibrary("ole32.dll")
	hr, _, _ := ole.NewProc("CoInitializeEx").Call(0, 0)
	if int32(hr) >= 0 {
		defer ole.NewProc("CoUninitialize").Call()
	}
	g := &gameCapture{src: s}
	defer g.close()
	for {
		select {
		case <-w.done:
			return
		case r := <-w.requests:
			if !s.stillGame(r) {
				r.reply <- picture{waiting: true}
				continue
			}
			if g.revision != r.revision || g.config != r.profile.Game {
				g.close()
				*g = gameCapture{src: s, revision: r.revision, config: r.profile.Game, started: time.Now()}
				g.w, g.h = g.config.Dimensions(r.w, r.h)
				if int32(hr) >= 0 {
					g.capture, _ = wincapture.New(s.hwnd)
					if !r.profile.DisableVideo && s.stillGame(r) {
						g.openEncoder()
					}
				} else {
					g.reason = "Windows COM 初始化失败"
				}
			}
			if !s.stillGame(r) {
				r.reply <- picture{waiting: true}
				continue
			}
			r.reply <- g.frame(r)
		}
	}
}
func (s *sharedWindow) stillGame(r gameRequest) bool {
	s.mu.Lock()
	current := !s.closed && s.revision == r.revision && s.status == "" && s.profile.Game == r.profile.Game
	multi := s.multi
	s.mu.Unlock()
	return current && s.canPreview(multi)
}
func (g *gameCapture) close() {
	if g.capture != nil {
		g.capture.Close()
		g.capture = nil
	}
	if g.encoder != nil {
		g.encoder.Close()
		g.encoder = nil
	}
}
func (g *gameCapture) openEncoder() {
	if g.w < 64 || g.h < 64 {
		g.reason = "窗口过小"
		return
	}
	codecs := []string{g.config.Codec}
	if g.config.Codec == "auto" {
		codecs = []string{"h264", "hevc"}
	}
	for _, codec := range codecs {
		enc, err := winvideo.New(codec, g.w, g.h, g.config.FPS, g.config.Mbps)
		if err != nil {
			continue
		}
		g.encoder, g.codec = enc, codec
		g.nv12 = make([]byte, g.w*g.h*3/2)
		g.xs = make([]int, g.w)
		return
	}
	g.reason = "未找到可用的硬件编码器"
}
func (g *gameCapture) frame(r gameRequest) picture {
	if g.capture != nil {
		buf, err := g.capture.Frame(r.w, r.h)
		if err == nil && len(buf) > 0 {
			return g.encode(buf, r, "WGC")
		}
		if err == nil {
			// A static window might not produce another WGC frame. Feed the
			// encoder during startup and refresh the remote input lease on idle.
			if g.hasPixels && g.encoder != nil {
				if g.hasKey && time.Since(g.lastInput) < 500*time.Millisecond && g.refresh == r.profile.Refresh {
					return picture{waiting: true}
				}
				p := g.compress(r, "WGC")
				if g.encoder != nil {
					return p
				}
			}
			if len(g.still.data) > 0 {
				return g.still
			}
			if time.Since(g.started) < 750*time.Millisecond {
				return picture{waiting: true}
			}
		}
		g.capture.Close()
		g.capture = nil
	}
	select {
	case printSlot <- struct{}{}:
		defer func() { <-printSlot }()
	case <-time.After(750 * time.Millisecond):
		return picture{waiting: true}
	}
	if !g.src.stillGame(r) {
		return picture{waiting: true}
	}
	return g.src.withBitmap(r.w, r.h, r.revision, func(buf []byte) picture { return g.encode(buf, r, "PrintWindow") })
}
func (g *gameCapture) encode(buf []byte, r gameRequest, capture string) picture {
	if g.encoder != nil {
		if !gameNV12(g.nv12, buf, r.w, r.h, g.w, g.h, g.xs) {
			g.hasPixels = false
			g.hasKey = false
			return picture{blank: true}
		}
		g.hasPixels = true
		if p := g.compress(r, capture); g.encoder != nil {
			return p
		}
	}
	// No video hardware available. Stay with this exact window, including
	// for GPU-only games that PrintWindow cannot see. Never capture a desktop.
	p := r.profile
	if p.DisableVideo {
		g.reason = "Mac 硬件解码不可用"
	}
	p.LongEdge = min(1920, max(g.w, g.h))
	p.Quality = 88
	if capture == "WGC" {
		buf = append([]byte(nil), buf...)
	}
	out := encodePixels(buf, r.w, r.h, g.still, false, p, time.Now())
	out.info = window.StreamInfo{Capture: capture, Fallback: g.reason}
	g.still = out
	return out
}
func (g *gameCapture) compress(r gameRequest, capture string) picture {
	start := time.Now()
	if g.lastVideo.IsZero() {
		g.lastVideo = start
	}
	if g.refresh != r.profile.Refresh {
		g.hasKey = false
		g.lastVideo = start
	}
	data, key, err := g.encoder.Encode(g.nv12, g.lastInput.IsZero() || g.refresh != r.profile.Refresh)
	g.lastInput = start
	g.refresh = r.profile.Refresh
	if err == nil && len(data) > 0 && len(data) <= window.MaxFrame && (key || g.hasKey) {
		g.hasKey = true
		g.lastVideo = time.Now()
		return picture{motion: true, data: data, info: window.StreamInfo{Codec: g.codec, Keyframe: key, EncWidth: g.w, EncHeight: g.h, Capture: capture, EncodeUS: int(time.Since(start).Microseconds())}}
	}
	if len(data) > window.MaxFrame {
		g.hasKey = false
	}
	if err == nil && time.Since(g.lastVideo) < 1200*time.Millisecond {
		return picture{waiting: true}
	}
	g.encoder.Close()
	g.encoder = nil
	g.reason = "硬件编码未能输出有效画面"
	return picture{}
}
