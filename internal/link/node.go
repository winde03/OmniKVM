// Package link implements a local-only KVM transport. Discovery is a hint,
// not authorization. Input is sent over one persistent TLS stream per peer;
// files and shared windows use separate, mutually authenticated connections.
package link

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"omnikvm/internal/wire"
)

const (
	discoveryPort = 46831
	controlPort   = 46832
	maxSessions   = 24
	maxStreams    = 8
	maxText       = 1 << 20
)

type Hooks struct {
	Online  func(wire.Device)
	Offline func(id string)
	Receive func(id string, m wire.Message)
	Bulk    func(id string, c net.Conn)
	Window  func(id string, c net.Conn)
}

type Peer struct {
	wire.Device
	Address  string  `json:"address"`
	Status   string  `json:"status"`
	Code     string  `json:"code"`
	Approved bool    `json:"approved"`
	Paired   bool    `json:"paired"`
	RTT      float64 `json:"rtt"`
}

type Node struct {
	mu        sync.RWMutex
	live      sync.Map // string -> *session. Keep the input path independent of discovery and disk.
	lifecycle sync.Mutex
	local     wire.Device
	id        string
	cert      tls.Certificate
	path      string
	pins      map[string]pin
	h         Hooks
	loopback  bool
	r         *run
	lastRole  string
}

type run struct {
	role     string
	ctx      context.Context
	cancel   context.CancelFunc
	tcp      net.Listener
	udp      *net.UDPConn
	sessions map[string]*session
	nearby   map[string]seenPeer
	dialing  *attempt
	tasks    sync.WaitGroup
}

type attempt struct {
	addr, expected string
	manual         bool
	ctx            context.Context
	cancel         context.CancelFunc
}

func New(dir string, local wire.Device, h Hooks) (*Node, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	cert, err := loadIdentity(dir)
	if err != nil {
		return nil, err
	}
	local.ID = fingerprint(cert.Certificate[0])
	local.Screens = slices.Clone(local.Screens)
	n := &Node{id: local.ID, local: local, cert: cert, path: filepath.Join(dir, "paired.json"), pins: make(map[string]pin), h: h}
	if err = n.loadPins(); err != nil {
		return nil, err
	}
	return n, nil
}

// NewLoopback is for integration tests: ephemeral ports, no LAN sockets,
// no discovery and no non-loopback destinations.
func NewLoopback(dir string, local wire.Device, h Hooks) (*Node, error) {
	n, err := New(dir, local, h)
	if err == nil {
		n.loopback = true
	}
	return n, err
}

func (n *Node) Local() wire.Device {
	n.mu.RLock()
	defer n.mu.RUnlock()
	d := n.local
	d.Screens = slices.Clone(d.Screens)
	return d
}

func validRole(role string) bool { return role == "host" || role == "client" }

func (n *Node) Start(role string) error {
	if !validRole(role) {
		return errors.New("请选择主机或从控")
	}
	n.lifecycle.Lock()
	defer n.lifecycle.Unlock()
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.r != nil {
		if n.r.role == role {
			return nil
		}
		return errors.New("请先停止当前连接")
	}
	var tcp net.Listener
	var err error
	if n.loopback {
		tcp, err = listenLoopback()
	} else {
		tcp, err = net.Listen("tcp4", "0.0.0.0:"+strconv.Itoa(controlPort))
	}
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	r := &run{ctx: ctx, cancel: cancel, role: role, tcp: tcp, sessions: make(map[string]*session), nearby: make(map[string]seenPeer)}
	n.r = r
	n.lastRole = role
	if !n.loopback {
		// Manual connect and pinned reconnect remain usable if UDP is blocked.
		r.udp, _ = net.ListenUDP("udp4", &net.UDPAddr{Port: discoveryPort})
		if r.udp != nil {
			r.tasks.Add(2)
			go n.announce(r)
			go n.scan(r)
		}
	}
	r.tasks.Add(1)
	go n.accept(r)
	if role == "client" {
		r.tasks.Add(1)
		go n.reconnect(r)
	}
	return nil
}

func (n *Node) Addr() string {
	n.mu.RLock()
	defer n.mu.RUnlock()
	if n.r == nil {
		return ""
	}
	return n.r.tcp.Addr().String()
}

// Stop closes all sockets and waits for control callbacks. It must be
// called outside the callbacks and without locks they might acquire.
func (n *Node) Stop() {
	n.lifecycle.Lock()
	defer n.lifecycle.Unlock()
	n.mu.Lock()
	r := n.r
	n.r = nil
	n.mu.Unlock()
	if r == nil {
		return
	}
	r.cancel()
	r.tcp.Close()
	if r.udp != nil {
		r.udp.Close()
	}
	r.tasks.Wait()
}

func (n *Node) UpdateScreens(screens []wire.Screen) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if slices.Equal(n.local.Screens, screens) {
		return
	}
	n.local.Screens = slices.Clone(screens)
	if n.r != nil {
		for _, s := range n.r.sessions {
			if s.peer.Status == "online" {
				s.enqueue(packet{Kind: "screens", Screens: n.local.Screens})
			}
		}
	}
}

func (n *Node) Snapshot() []Peer {
	n.mu.RLock()
	defer n.mu.RUnlock()
	peers := make(map[string]Peer)
	for id, p := range n.pins {
		if p.LocalRole == n.lastRole {
			peers[id] = Peer{Device: p.Device, Address: p.Address, Status: "offline"}
		}
	}
	if r := n.r; r != nil {
		for id, seen := range r.nearby {
			if time.Since(seen.at) > discoveryTTL {
				continue
			}
			if p, ok := peers[id]; ok {
				p.Address = seen.Address
				peers[id] = p
			} else {
				peers[id] = seen.Peer
			}
		}
		if a := r.dialing; a != nil {
			for id, p := range peers {
				if p.Address == a.addr {
					p.Status = "connecting"
					peers[id] = p
				}
			}
		}
		for id, s := range r.sessions {
			if s.ctx.Err() == nil {
				peers[id] = s.peer
			}
		}
	}
	out := make([]Peer, 0, len(peers))
	for _, p := range peers {
		pin, known := n.pins[p.ID]
		p.Paired = known && pin.LocalRole == n.lastRole
		p.Screens = slices.Clone(p.Screens)
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name == out[j].Name {
			return out[i].ID < out[j].ID
		}
		return out[i].Name < out[j].Name
	})
	return out
}

func (n *Node) Approve(id string) error { return n.ApproveCode(id, "") }

// ApproveCode guards against stale UI state if a session was replaced.
func (n *Node) ApproveCode(id, code string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.r != nil {
		s := n.r.sessions[id]
		if s != nil && s.ctx.Err() == nil && s.peer.Status == "pending" {
			if code != "" && code != s.peer.Code {
				return errors.New("配对码已更新，请重新核对")
			}
			if !s.peer.Approved {
				s.peer.Approved = true
				close(s.approved)
			}
			return nil
		}
	}
	return errors.New("配对请求已失效，请重新连接")
}

func (n *Node) Forget(id string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if r := n.r; r != nil {
		if a := r.dialing; a != nil && (a.expected == id || a.expected == "") {
			a.cancel()
		}
		if s := r.sessions[id]; s != nil {
			s.cancel()
		}
		delete(r.nearby, id)
	}
	if _, ok := n.pins[id]; ok {
		delete(n.pins, id)
		return n.savePinsLocked()
	}
	return nil
}

// Send never waits for network I/O. A blocked peer is disconnected rather
// than silently dropping key-up events or replaying stale input later.
func (n *Node) Send(id string, m wire.Message) bool {
	if !validMessage(m) {
		return false
	}
	s, ok := n.live.Load(id)
	return ok && s.(*session).enqueue(packet{Kind: "data", Message: m})
}

func (n *Node) dialAddr(address string) (string, error) {
	address = strings.TrimSpace(address)
	if n.loopback {
		host, port, err := net.SplitHostPort(address)
		parsed, pe := strconv.Atoi(port)
		if err != nil || host != "127.0.0.1" || pe != nil || parsed < 1 || parsed > 65535 {
			return "", errors.New("需要本地测试地址")
		}
		return address, nil
	}
	if !lan(net.ParseIP(address)) {
		return "", errors.New("请输入局域网 IPv4 地址")
	}
	return net.JoinHostPort(address, strconv.Itoa(controlPort)), nil
}

func (n *Node) Connect(address string) error {
	return n.connect(strings.TrimSpace(address), true, nil)
}

func (n *Node) connect(address string, manual bool, only *run) error {
	n.mu.Lock()
	r := n.r
	if r == nil || r.role != "client" || only != nil && only != r {
		n.mu.Unlock()
		return errors.New("请先选择从控")
	}
	if len(r.sessions) > 0 || r.dialing != nil && (!manual || r.dialing.manual) {
		n.mu.Unlock()
		return errors.New("已连接或正在连接主机")
	}
	var expected string
	for id, p := range n.pins {
		if p.LocalRole == "client" {
			expected = id
			if !manual {
				address = p.Address
				if seen, ok := r.nearby[id]; ok && time.Since(seen.at) < discoveryTTL {
					address = seen.Address
				}
			}
			break
		}
	}
	if !manual && expected == "" {
		n.mu.Unlock()
		return nil
	}
	target, err := n.dialAddr(address)
	if err != nil {
		n.mu.Unlock()
		return err
	}
	// A manual address may supersede a stale DHCP address that is timing out.
	if r.dialing != nil {
		r.dialing.cancel()
	}
	ctx, cancel := context.WithCancel(r.ctx)
	a := &attempt{addr: address, expected: expected, manual: manual, ctx: ctx, cancel: cancel}
	r.dialing = a
	r.tasks.Add(1)
	n.mu.Unlock()
	result := make(chan error, 1)
	go func() {
		defer r.tasks.Done()
		defer cancel()
		finish := func(err error) {
			n.mu.Lock()
			if r.dialing == a {
				r.dialing = nil
			}
			n.mu.Unlock()
			result <- err
		}
		c, err := n.dial(ctx, target, expected)
		if err != nil {
			finish(err)
			return
		}
		defer c.NetConn().Close()
		stop := context.AfterFunc(ctx, func() { c.NetConn().Close() })
		defer stop()
		n.control(r, c, address, a, finish, hello{})
	}()
	return <-result
}

func (n *Node) reconnect(r *run) {
	defer r.tasks.Done()
	for {
		_ = n.connect("", false, r)
		select {
		case <-time.After(2 * time.Second):
		case <-r.ctx.Done():
			return
		}
	}
}
