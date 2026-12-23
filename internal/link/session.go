package link

import (
	"context"
	"crypto/tls"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"slices"
	"sync/atomic"
	"time"

	"omnikvm/internal/wire"
)

const (
	pairTimeout = 90 * time.Second
	heartbeat   = 600 * time.Millisecond
	inactivity  = 2500 * time.Millisecond
)

type packet struct {
	Kind    string        `json:"k"`
	Message wire.Message  `json:"m,omitzero"`
	Screens []wire.Screen `json:"s,omitempty"`
	Stamp   int64         `json:"t,omitempty"`
}

type session struct {
	ctx           context.Context
	cancel        context.CancelFunc
	conn          *tls.Conn
	bulkBinding   string
	windowBinding string
	approved      chan struct{}
	out           chan packet
	bytes         atomic.Int64
	// Fields below are guarded by Node.mu.
	peer    Peer
	streams map[*stream]struct{}
}

func validMessage(m wire.Message) bool {
	return len(m.Type) > 0 && len(m.Type) <= 64 && len(m.Event.Kind) <= 32 && len(m.Text) <= maxText && len(m.ID) <= 128 && len(m.From) <= 128 && len(m.To) <= 128 && len(m.Name) <= 1024
}

func validScreens(screens []wire.Screen) bool {
	if len(screens) > 32 {
		return false
	}
	ids := map[string]bool{}
	for _, s := range screens {
		if s.ID == "" || len(s.ID) > 256 || ids[s.ID] || len(s.Name) > 256 || s.X < -1000000 || s.X > 1000000 || s.Y < -1000000 || s.Y > 1000000 || s.W < 1 || s.W > 65536 || s.H < 1 || s.H > 65536 {
			return false
		}
		ids[s.ID] = true
	}
	return true
}

func (n *Node) control(r *run, c *tls.Conn, addr string, a *attempt, finish func(error), remote hello) {
	if a != nil {
		defer func() {
			if finish != nil {
				finish(errors.New("对方未接受连接，请核对主机状态和配对记录"))
			}
		}()
	}
	id := peerID(c)
	n.mu.RLock()
	p, pinned := n.pins[id]
	trusted := pinned && p.LocalRole == r.role
	mine := hello{Kind: "control", Role: r.role, Name: n.local.Name, OS: n.local.OS, Trusted: trusted}
	n.mu.RUnlock()
	if a != nil {
		mine.Manual = a.manual
		if n.loopback {
			mine.Port = r.tcp.Addr().(*net.TCPAddr).Port
		}
		if writeFrame(c, mine) != nil || readFrame(c, &remote, 2048) != nil || remote.Kind != "control" || remote.Role != "host" {
			return
		}
	}
	manual := mine.Manual || remote.Manual
	known := trusted && remote.Trusted
	if !known && !manual {
		return
	}
	if len(remote.Name) > 256 || len(remote.OS) > 32 {
		return
	}
	cs := c.ConnectionState()
	code, err := cs.ExportKeyingMaterial("EXPORTER-OmniKVM-pair-v1", nil, 8)
	if err != nil {
		return
	}
	token, err := cs.ExportKeyingMaterial("EXPORTER-OmniKVM-bulk-v1", nil, 32)
	if err != nil {
		return
	}
	windowToken, err := cs.ExportKeyingMaterial("EXPORTER-OmniKVM-window-v1", nil, 32)
	if err != nil {
		return
	}
	ctx, cancel := context.WithCancel(r.ctx)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { c.NetConn().Close() })
	defer stop()
	peer := Peer{Device: wire.Device{ID: id, Name: remote.Name, OS: remote.OS}, Address: addr, Status: "connecting"}
	if !known {
		peer.Status = "pending"
		peer.Code = fmt.Sprintf("%08d", binary.BigEndian.Uint64(code)%100000000)
	}
	s := &session{
		ctx: ctx, cancel: cancel, conn: c,
		bulkBinding: hex.EncodeToString(token), windowBinding: hex.EncodeToString(windowToken),
		approved: make(chan struct{}), out: make(chan packet, 512),
		peer: peer, streams: make(map[*stream]struct{}),
	}
	n.mu.Lock()
	if n.r != r || r.sessions[id] != nil || len(r.sessions) >= maxSessions || a != nil && a.ctx.Err() != nil || trusted && n.pins[id].LocalRole != r.role {
		n.mu.Unlock()
		return
	}
	r.sessions[id] = s
	n.mu.Unlock()
	defer n.remove(r, s, id)
	if a == nil {
		if writeFrame(c, mine) != nil {
			return
		}
	} else {
		finish(nil)
		finish = nil
	}
	if !known && !s.confirm() {
		return
	}
	_ = c.SetDeadline(time.Now().Add(handshakeTimeout))
	screens := n.Local().Screens
	var theirs []wire.Screen
	if a != nil {
		if writeFrame(c, screens) != nil || readFrame(c, &theirs, smallFrame) != nil {
			return
		}
	} else {
		if readFrame(c, &theirs, smallFrame) != nil || writeFrame(c, screens) != nil {
			return
		}
	}
	if !validScreens(theirs) {
		return
	}
	s.peerFromScreens(n, theirs)
	if !n.activate(r, s, screens) {
		return
	}
	if n.h.Online != nil {
		n.h.Online(s.peer.Device)
	}
	done := make(chan struct{})
	go func() { defer close(done); s.writeLoop() }()
	n.readLoop(s, id)
	s.cancel()
	<-done
}

func (s *session) peerFromScreens(n *Node, screens []wire.Screen) {
	n.mu.Lock()
	s.peer.Screens = screens
	n.mu.Unlock()
}

// A client clicking a discovery row is not evidence of trust. Both sides
// must see the same session-specific code and approve within the timeout.
func (s *session) confirm() bool {
	deadline := time.Now().Add(pairTimeout)
	_ = s.conn.SetDeadline(deadline)
	// Keep reading after the first approval so a peer who already clicked
	// Accept can still cancel the pending request on the other machine.
	confirmed := make(chan bool, 2)
	go func() {
		for _, expected := range []string{"accept", "verified"} {
			var ack string
			ok := readFrame(s.conn, &ack, 128) == nil && ack == expected
			confirmed <- ok
			if !ok {
				return
			}
		}
	}()
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	local := s.approved
	received := 0
	for received < 2 {
		select {
		case <-s.ctx.Done():
			return false
		case <-timer.C:
			return false
		case <-local:
			if writeFrame(s.conn, "accept") != nil {
				return false
			}
			local = nil
		case ok := <-confirmed:
			if !ok {
				return false
			}
			received++
		}
		if received == 1 && local == nil {
			if writeFrame(s.conn, "verified") != nil {
				return false
			}
		}
		if received == 2 && local != nil {
			return false
		}
	}
	return true
}

func (n *Node) activate(r *run, s *session, sent []wire.Screen) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	if s.ctx.Err() != nil || n.r != r {
		return false
	}
	id := s.peer.ID
	prior, exists := n.pins[id]
	if !exists || prior.Address != s.peer.Address || prior.LocalRole != r.role || prior.Device.Name != s.peer.Name || !slices.Equal(prior.Device.Screens, s.peer.Screens) {
		n.pins[id] = pin{r.role, s.peer.Device, s.peer.Address}
		if n.savePinsLocked() != nil {
			if exists {
				n.pins[id] = prior
			} else {
				delete(n.pins, id)
			}
			return false
		}
	}
	s.peer.Status = "online"
	n.live.Store(id, s)
	s.peer.Code = ""
	s.peer.Approved = false
	// The display list may have changed while the opposite side approved.
	if !slices.Equal(n.local.Screens, sent) {
		s.enqueue(packet{Kind: "screens", Screens: n.local.Screens})
	}
	return true
}

func (n *Node) remove(r *run, s *session, id string) {
	s.cancel()
	n.live.CompareAndDelete(id, s)
	s.conn.NetConn().Close()
	n.mu.Lock()
	online := s.peer.Status == "online"
	var streams []*stream
	for b := range s.streams {
		streams = append(streams, b)
	}
	n.mu.Unlock()
	for _, b := range streams {
		b.Close()
	}
	if online && n.h.Offline != nil {
		n.h.Offline(id)
	}
	n.mu.Lock()
	delete(r.sessions, id)
	n.mu.Unlock()
}

func (s *session) enqueue(p packet) bool {
	if s.ctx.Err() != nil {
		return false
	}
	if s.bytes.Add(int64(len(p.Message.Text))) <= 3*maxText {
		select {
		case s.out <- p:
			return true
		default:
		}
	}
	s.cancel()
	return false
}

func (s *session) writeLoop() {
	defer s.cancel()
	ticker := time.NewTicker(heartbeat)
	defer ticker.Stop()
	var buf controlBuffer
	next := packet{Kind: "ping", Stamp: time.Now().UnixNano()}
	for {
		if s.ctx.Err() != nil {
			return
		}
		_ = s.conn.SetWriteDeadline(time.Now().Add(inactivity))
		if buf.write(s.conn, next) != nil {
			return
		}
		s.bytes.Add(-int64(len(next.Message.Text)))
		select {
		case <-s.ctx.Done():
			return
		case <-ticker.C:
			next = packet{Kind: "ping", Stamp: time.Now().UnixNano()}
		case next = <-s.out:
		}
	}
}

func (n *Node) readLoop(s *session, id string) {
	var buf controlBuffer
	var p packet
	for s.ctx.Err() == nil {
		_ = s.conn.SetReadDeadline(time.Now().Add(inactivity))
		if buf.read(s.conn, &p) != nil || s.ctx.Err() != nil {
			return
		}
		switch p.Kind {
		case "ping":
			if !s.enqueue(packet{Kind: "pong", Stamp: p.Stamp}) {
				return
			}
		case "pong":
			elapsed := time.Now().UnixNano() - p.Stamp
			if elapsed > 0 && elapsed < int64(inactivity) {
				n.mu.Lock()
				s.peer.RTT = float64(elapsed) / 1e6
				n.mu.Unlock()
			}
		case "screens":
			if !validScreens(p.Screens) {
				return
			}
			s.peerFromScreens(n, p.Screens)
			if n.h.Online != nil {
				n.h.Online(s.peer.Device)
			}
		case "data":
			if !validMessage(p.Message) {
				return
			}
			if n.h.Receive != nil {
				n.h.Receive(id, p.Message)
			}
		default:
			return
		}
	}
}
