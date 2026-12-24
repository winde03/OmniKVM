package desk

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"omnikvm/internal/drop"
	"omnikvm/internal/layout"
	"omnikvm/internal/link"
	"omnikvm/internal/wire"
	"sort"
	"strconv"
	"strings"
	"time"
)

type peerState struct {
	link.Peer
	Ready bool `json:"ready"`
	Clip  bool `json:"clip"`
}
type state struct {
	Update      *updateStatus    `json:"update,omitempty"`
	Window      *windowStatus    `json:"window,omitempty"`
	Scan        bool             `json:"scan"`
	FilePeers   []filePeer       `json:"filePeers"`
	Local       wire.Device      `json:"local"`
	IPs         []string         `json:"ips"`
	Role        string           `json:"role"`
	Running     bool             `json:"running"`
	InputStatus wire.InputStatus `json:"inputStatus,omitempty"`
	Ready       bool             `json:"ready"`
	Active      string           `json:"active"`
	Peers       []peerState      `json:"peers"`
	HostID      string           `json:"hostId"`
	DeskDevices []deskDevice     `json:"deskDevices"`
	Tiles       []layout.Tile    `json:"tiles"`
	Settings    Settings         `json:"settings"`
	ReceiveDir  string           `json:"receiveDir"`
	Transfers   []drop.Transfer  `json:"transfers"`
	Notice      string           `json:"notice"`
	ClipInfo    string           `json:"clipInfo"`
}

func localIPs() []string {
	ips := []string{}
	ifaces, _ := net.Interfaces()
	for _, i := range ifaces {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagLoopback != 0 || i.Flags&net.FlagBroadcast == 0 {
			continue
		}
		addrs, _ := i.Addrs()
		for _, addr := range addrs {
			n, ok := addr.(*net.IPNet)
			if ok && n.IP.To4() != nil && (n.IP.IsPrivate() || n.IP.IsLinkLocalUnicast()) {
				ips = append(ips, n.IP.String())
			}
		}
	}
	sort.Strings(ips)
	return ips
}
func (a *App) snapshot() state {
	var ips []string
	if !a.loopback {
		ips = localIPs()
	} else {
		ips = []string{"127.0.0.1"}
	}
	peers := a.node.Snapshot()
	scan := a.node.Scanning()
	transfers := a.drops.List()
	a.mu.Lock()
	defer a.mu.Unlock()
	st := state{
		Window: a.windowInfo(), Scan: scan, FilePeers: a.recipients(), Local: a.local, IPs: ips,
		Role: a.prefs.Role, Running: a.running, Ready: a.ready(), InputStatus: a.inputStatus, Active: a.router.current(),
		Peers: make([]peerState, 0, len(peers)), Tiles: a.tiles, Settings: a.prefs.Settings,
		ReceiveDir: a.folder, Transfers: transfers, ClipInfo: a.clipInfo, Notice: a.resumeError,
	}
	if a.updates != nil {
		status := a.updates.status
		st.Update = &status
	}
	if a.running && a.prefs.Role == "host" {
		st.HostID, st.DeskDevices = a.local.ID, a.hostDevices()
	} else if v := a.mirror; v != nil {
		st.HostID, st.DeskDevices = v.Devices[0].ID, v.Devices
		st.Tiles, st.Settings.Clamp, st.Active = v.Tiles, v.Clamp, v.Active
	}
	if a.running && !scan && !a.loopback {
		st.Notice = "自动发现暂时不可用。已配对设备会按上次地址重连，也可以在从控手动输入主机的局域网 IPv4 地址。"
	}
	for _, p := range peers {
		if st.Window != nil && st.Window.Game != nil {
			for i := range st.Window.Sessions {
				row := &st.Window.Sessions[i]
				if row.Stats == nil {
					continue
				}
				for _, s := range a.windows.sessions {
					if s.panelID == row.ID && p.ID == s.peer {
						row.Stats.RTTUS = int(p.RTT * 1000)
					}
				}
			}
		}
		st.Peers = append(st.Peers, peerState{Peer: p, Ready: a.flags[p.ID]&readyFlag != 0, Clip: a.flags[p.ID]&clipFlag != 0})
	}
	return st
}

func (a *App) Serve(assets fs.FS) (string, func(), error) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return "", nil, err
	}
	host := ln.Addr().String()
	secret := rand.Text() + rand.Text()
	srv := &http.Server{Handler: a.handler(assets, host, secret), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 32 << 10}
	go srv.Serve(ln)
	return "http://" + host + "/#" + secret, func() { _ = srv.Close() }, nil
}

func fail(w http.ResponseWriter, code int, err error) {
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
}
func (a *App) handler(assets fs.FS, host, secret string) http.Handler {
	static := http.FileServer(http.FS(assets))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self'; base-uri 'none'; frame-ancestors 'none'; object-src 'none'; form-action 'none'")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		if r.Host != host || (r.Header.Get("Origin") != "" && r.Header.Get("Origin") != "http://"+host) {
			http.Error(w, "Forbidden", 403)
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/api/") {
			if r.Method != "GET" && r.Method != "HEAD" {
				http.Error(w, "Method not allowed", 405)
				return
			}
			// Keep the embedded UI independent of the Windows registry's
			// MIME associations, especially with "nosniff" enabled.
			switch r.URL.Path {
			case "/app.js":
				h.Set("Content-Type", "text/javascript; charset=utf-8")
			case "/style.css":
				h.Set("Content-Type", "text/css; charset=utf-8")
			case "/mac.svg", "/win.svg":
				h.Set("Content-Type", "image/svg+xml")
			}
			static.ServeHTTP(w, r)
			return
		}
		h.Set("Content-Type", "application/json; charset=utf-8")
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+secret)) != 1 {
			fail(w, 403, errors.New("请从 OmniKVM 重新打开控制面板"))
			return
		}
		var err error
		switch {
		case r.URL.Path == "/api/state" && r.Method == "GET":
			// Preserve the normal status cadence, but finish the outstanding
			// request immediately on a handoff. Never wait under a lock.
			if q := r.URL.Query(); q.Has("focus") {
				if changed := a.watchPanel(q.Get("focus")); changed != nil {
					select {
					case <-changed:
					case <-time.After(950 * time.Millisecond):
					case <-a.quit:
						return
					case <-r.Context().Done():
						return
					}
				}
			}
			_ = json.NewEncoder(w).Encode(a.snapshot())
			return
		case r.URL.Path == "/api/action" && r.Method == "POST":
			_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(5 * time.Second))
			var v action
			d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
			if d.Decode(&v) != nil || d.Decode(&struct{}{}) != io.EOF {
				fail(w, 400, errors.New("参数格式有误"))
				return
			}
			err = a.act(v)
		case r.URL.Path == "/api/send" && r.Method == "POST":
			q := r.URL.Query()
			size := r.ContentLength
			if q.Has("size") {
				n, e := strconv.ParseInt(q.Get("size"), 10, 64)
				if e != nil || (size >= 0 && n != size) {
					fail(w, 400, errors.New("文件大小不匹配"))
					return
				}
				size = n
			}
			if size < 0 || size > drop.MaxSize {
				fail(w, 400, errors.New("无法确定文件大小或超过 100 GiB"))
				return
			}
			// Read directly from the WebView's raw File body. No multipart buffers
			// or staging copies. Limit to exactly the advertised byte count.
			if !a.beginTransfer() {
				fail(w, 400, errors.New("请先连接设备"))
				return
			}
			defer a.endTransfer()
			err = a.drops.Send(r.Context(), q.Get("peer"), q.Get("name"), size, io.LimitReader(&uploadReader{r.Body, http.NewResponseController(w)}, size))
		default:
			fail(w, 404, errors.New("接口不存在"))
			return
		}
		if err != nil {
			fail(w, 400, err)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]bool{"ok": true})
	})
}

// Bound idle upload reads without imposing an overall file-transfer time.
type uploadReader struct {
	io.Reader
	ctl *http.ResponseController
}

func (u *uploadReader) Read(buf []byte) (int, error) {
	_ = u.ctl.SetReadDeadline(time.Now().Add(30 * time.Second))
	return u.Reader.Read(buf)
}
