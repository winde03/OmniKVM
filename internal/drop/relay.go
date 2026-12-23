package drop

import (
	"encoding/hex"
	"errors"
	"io"
	"net"
	"strings"
	"time"
)

// Relay adds a one-hop routing preface to a dedicated, authenticated bulk
// connection. The trusted host sees plaintext during forwarding but does not
// store it or create a local transfer. Dial always opens a direct link.
type Relay struct {
	LocalID string
	Dial    func(id string) (net.Conn, error)
	Route   func(id string) (via string, ok bool)
	IsHost  func() bool
	Receive func(id string, c net.Conn)
}

const (
	routeMagic        = "OKR1"
	toDevice     byte = 1 // the one ID in the header is a destination
	fromClient   byte = 2 // host-generated, the ID is an authenticated sender
	routeOK      byte = 3
	routeTimeout      = 12 * time.Second
)

var errRoute = errors.New("无法连接文件接收设备，请检查主机和接收设备是否在线")

func validPeer(id string) bool {
	if len(id) != 64 || id != strings.ToLower(id) {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

func (r *Relay) direct(id string) bool {
	if id == r.LocalID || !validPeer(id) {
		return false
	}
	via, ok := r.Route(id)
	return ok && via == id
}

func (r *Relay) DialBulk(id string) (net.Conn, error) {
	if !validPeer(id) || id == r.LocalID {
		return nil, errRoute
	}
	via, ok := r.Route(id)
	if !ok || !r.direct(via) || (via != id && r.IsHost()) {
		return nil, errRoute
	}
	return r.open(via, toDevice, id)
}

func (r *Relay) open(via string, kind byte, id string) (net.Conn, error) {
	c, err := r.Dial(via)
	if err != nil {
		return nil, err
	}
	var h [37]byte
	copy(h[:], routeMagic)
	h[4] = kind
	_, _ = hex.Decode(h[5:], []byte(id)) // id was validated by DialBulk or Bulk
	if err = c.SetDeadline(time.Now().Add(routeTimeout)); err == nil {
		_, err = c.Write(h[:])
	}
	var response [1]byte
	if err == nil {
		_, err = io.ReadFull(c, response[:])
	}
	if err != nil || response[0] != routeOK || c.SetDeadline(time.Time{}) != nil {
		c.Close()
		return nil, errRoute
	}
	return c, nil
}

func routeAck(c net.Conn) bool {
	if c.SetDeadline(time.Now().Add(routeTimeout)) != nil {
		return false
	}
	_, err := c.Write([]byte{routeOK})
	return err == nil && c.SetDeadline(time.Time{}) == nil
}

// Bulk receives id from the authenticated link, never from the caller's
// preface. Only the host can originate the second, terminal forwarding hop.
func (r *Relay) Bulk(id string, c net.Conn) {
	owned := true
	defer func() {
		if owned {
			c.Close()
		}
	}()
	if !r.direct(id) || c.SetDeadline(time.Now().Add(routeTimeout)) != nil {
		return
	}
	var h [37]byte
	if _, err := io.ReadFull(c, h[:]); err != nil || string(h[:4]) != routeMagic {
		return
	}
	target := hex.EncodeToString(h[5:])
	if target == id {
		return
	}
	sender := id
	switch h[4] {
	case toDevice:
		if target != r.LocalID {
			if !r.IsHost() || !r.direct(target) {
				return
			}
			other, err := r.open(target, fromClient, id)
			if err != nil {
				return
			}
			defer other.Close()
			if routeAck(c) {
				bridge(c, other)
			}
			return
		}
	case fromClient:
		// A client has a single directly connected host. Only admit an
		// original sender also listed by that host in the current roster.
		if r.IsHost() || target == r.LocalID {
			return
		}
		via, ok := r.Route(target)
		if !ok || via != id {
			return
		}
		sender = target
	default:
		return
	}
	if r.Receive != nil && routeAck(c) {
		owned = false
		r.Receive(sender, c)
	}
}

// The acknowledgement direction can be silent for the entire upload. Reset
// one timer on activity in either direction instead of timing out one half of
// a healthy long upload. First EOF or failure tears down both streams.
func bridge(a, b net.Conn) {
	stop := func() { a.Close(); b.Close() }
	timer := time.AfterFunc(offerTimeout+idleTimeout, stop)
	defer timer.Stop()
	done := make(chan struct{}, 2)
	copyStream := func(dst, src net.Conn) {
		defer func() { done <- struct{}{} }()
		buf := make([]byte, 64<<10)
		for {
			n, err := src.Read(buf)
			if n > 0 {
				timer.Reset(offerTimeout + idleTimeout)
				if _, writeErr := dst.Write(buf[:n]); writeErr != nil {
					return
				}
			}
			if err != nil {
				return
			}
		}
	}
	go copyStream(a, b)
	go copyStream(b, a)
	<-done
	stop()
	<-done
}
