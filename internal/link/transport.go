package link

import (
	"context"
	"crypto/tls"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strconv"
	"sync"
	"time"
)

const (
	dialTimeout      = 3 * time.Second
	handshakeTimeout = 5 * time.Second
	smallFrame       = 32 << 10
	maxFrame         = 8 << 20
)

type hello struct {
	Kind, Role, Name, OS string
	Trusted, Manual      bool
	Port                 int
	Binding              string
}

func readFrame(r io.Reader, v any, max int) error {
	var header [4]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return err
	}
	return readJSONBody(r, v, max, binary.BigEndian.Uint32(header[:]))
}

func readJSONBody(r io.Reader, v any, max int, size uint32) error {
	if size < 2 || size > uint32(max) {
		return errors.New("无效的数据长度")
	}
	b := make([]byte, int(size))
	if _, err := io.ReadFull(r, b); err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

func writeFrame(w io.Writer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(b) > maxFrame {
		return errors.New("数据过大")
	}
	data := make([]byte, 4+len(b))
	binary.BigEndian.PutUint32(data, uint32(len(b)))
	copy(data[4:], b)
	_, err = w.Write(data)
	return err
}

func (n *Node) dial(ctx context.Context, addr, expected string) (*tls.Conn, error) {
	timeout, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	var raw net.Conn
	var err error
	if n.loopback {
		raw, err = dialLoopback(timeout, addr)
	} else {
		raw, err = (&net.Dialer{}).DialContext(timeout, "tcp4", addr)
	}
	if err != nil {
		return nil, err
	}
	if tcp, ok := raw.(*net.TCPConn); ok {
		_ = tcp.SetNoDelay(true)
	}
	c := tls.Client(raw, n.config(expected))
	_ = c.SetDeadline(time.Now().Add(handshakeTimeout))
	if err = c.HandshakeContext(timeout); err != nil {
		raw.Close()
		return nil, err
	}
	return c, nil
}

func (n *Node) accept(r *run) {
	defer r.tasks.Done()
	slots := make(chan struct{}, 48)
	for {
		raw, err := r.tcp.Accept()
		if err != nil {
			select {
			case <-r.ctx.Done():
				return
			case <-time.After(100 * time.Millisecond):
			}
			continue
		}
		ip := raw.RemoteAddr().(*net.TCPAddr).IP
		if !lan(ip) && !(n.loopback && ip.IsLoopback()) {
			raw.Close()
			continue
		}
		select {
		case slots <- struct{}{}:
		default:
			raw.Close()
			continue
		}
		if tcp, ok := raw.(*net.TCPConn); ok {
			_ = tcp.SetNoDelay(true)
		}
		r.tasks.Add(1)
		go func() {
			defer r.tasks.Done()
			defer func() { <-slots }()
			stop := context.AfterFunc(r.ctx, func() { raw.Close() })
			defer stop()
			owned := false
			defer func() {
				if !owned {
					raw.Close()
				}
			}()
			c := tls.Server(raw, n.config(""))
			_ = c.SetDeadline(time.Now().Add(handshakeTimeout))
			if c.HandshakeContext(r.ctx) != nil {
				return
			}
			var h hello
			if readFrame(c, &h, 2048) != nil {
				return
			}
			switch h.Kind {
			case "bulk", "window":
				owned = n.acceptStream(r, c, h)
			case "control":
				if r.role != "host" || h.Role != "client" {
					return
				}
				addr := ip.String()
				if n.loopback {
					if h.Port < 1 || h.Port > 65535 {
						return
					}
					addr = net.JoinHostPort(addr, strconv.Itoa(h.Port))
				}
				n.control(r, c, addr, nil, nil, h)
			}
		}()
	}
}

func peerID(c *tls.Conn) string { return fingerprint(c.ConnectionState().PeerCertificates[0].Raw) }

// A stream is valid only on its original live control session. The exporter
// binding is checked over the second, mutually authenticated TLS connection.
type stream struct {
	net.Conn
	raw  net.Conn
	mu   *sync.RWMutex
	s    *session
	once sync.Once
}

func (b *stream) Close() error {
	var err error
	b.once.Do(func() {
		err = b.raw.Close()
		b.mu.Lock()
		delete(b.s.streams, b)
		b.mu.Unlock()
	})
	return err
}

// Use only the role and OS exchanged on the live control connection.
// The window source dials the viewer. File transfers can start at either end.
// Caller holds n.mu for reading or writing.
func (n *Node) streamKey(r *run, s *session, kind string, incoming bool) string {
	switch kind {
	case "bulk":
		return s.bulkBinding
	case "window":
		if incoming && r.role == "host" && n.local.OS == "darwin" && s.peer.OS == "windows" ||
			!incoming && r.role == "client" && n.local.OS == "windows" && s.peer.OS == "darwin" {
			return s.windowBinding
		}
	}
	return ""
}

func (n *Node) bindStream(r *run, c *tls.Conn, h hello, incoming bool) *stream {
	id := peerID(c)
	n.mu.Lock()
	defer n.mu.Unlock()
	s := r.sessions[id]
	if n.r != r || s == nil || s.ctx.Err() != nil || s.peer.Status != "online" || len(s.streams) >= maxStreams {
		return nil
	}
	if h.Binding == "" || h.Binding != n.streamKey(r, s, h.Kind, incoming) {
		return nil
	}
	b := &stream{Conn: c, raw: c.NetConn(), s: s, mu: &n.mu}
	s.streams[b] = struct{}{}
	return b
}

func (n *Node) acceptStream(r *run, c *tls.Conn, h hello) bool {
	handle := n.h.Bulk
	if h.Kind == "window" {
		handle = n.h.Window
	}
	if handle == nil {
		return false
	}
	b := n.bindStream(r, c, h, true)
	if b == nil {
		return false
	}
	if writeFrame(c, "ready") != nil || c.SetDeadline(time.Time{}) != nil {
		b.Close()
		return false
	}
	go handle(peerID(c), b)
	return true
}

func (n *Node) DialBulk(id string) (net.Conn, error) {
	return n.dialStream(id, "bulk", "文件")
}

// DialWindow opens one bidirectional connection for a window's frames and
// interactions. It cannot fall back to a file stream on older versions.
func (n *Node) DialWindow(id string) (net.Conn, error) {
	return n.dialStream(id, "window", "窗口")
}

func (n *Node) dialStream(id, kind, name string) (net.Conn, error) {
	n.mu.RLock()
	r := n.r
	if r == nil || r.sessions[id] == nil || r.sessions[id].peer.Status != "online" || r.sessions[id].ctx.Err() != nil {
		n.mu.RUnlock()
		return nil, errors.New("设备不在线")
	}
	s := r.sessions[id]
	address := s.peer.Address
	h := hello{Kind: kind, Binding: n.streamKey(r, s, kind, false)}
	n.mu.RUnlock()
	if h.Binding == "" {
		return nil, errors.New("仅支持将 Windows 从控的窗口拖到 Mac 主机")
	}
	addr, err := n.dialAddr(address)
	if err != nil {
		return nil, err
	}
	c, err := n.dial(s.ctx, addr, id)
	if err != nil {
		return nil, err
	}
	b := n.bindStream(r, c, h, false)
	if b == nil {
		c.NetConn().Close()
		return nil, errors.New(name + "通道已满或连接已断开")
	}
	var ack string
	if writeFrame(c, h) != nil || readFrame(c, &ack, 128) != nil || ack != "ready" || c.SetDeadline(time.Time{}) != nil {
		b.Close()
		return nil, errors.New("无法打开" + name + "通道")
	}
	return b, nil
}
