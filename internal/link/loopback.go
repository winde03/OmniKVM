package link

import (
	"context"
	"errors"
	"net"
	"os"
	"sync"
)

// NewLoopback nodes prefer real TCP. Sandboxed test runners may prohibit
// all socket binds, even to localhost. In that case only, substitute
// unbuffered, in-process pipes below TLS. Never used by New.
var testListeners struct {
	sync.Mutex
	next int
	all  map[string]*pipeListener
}

type pipeListener struct {
	addr     *net.TCPAddr
	incoming chan net.Conn
	closed   chan struct{}
}

type pipeConn struct {
	net.Conn
	addr net.Addr
}

func (c pipeConn) RemoteAddr() net.Addr { return c.addr }
func (c pipeConn) LocalAddr() net.Addr  { return c.addr }

func listenLoopback() (net.Listener, error) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err == nil || !errors.Is(err, os.ErrPermission) {
		return ln, err
	}
	testListeners.Lock()
	defer testListeners.Unlock()
	if testListeners.all == nil {
		testListeners.all = make(map[string]*pipeListener)
	}
	for range 30000 {
		testListeners.next = (testListeners.next + 1) % 30000
		addr := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 30000 + testListeners.next}
		if testListeners.all[addr.String()] != nil {
			continue
		}
		l := &pipeListener{addr: addr, incoming: make(chan net.Conn), closed: make(chan struct{})}
		testListeners.all[addr.String()] = l
		return l, nil
	}
	return nil, err
}

func (l *pipeListener) Addr() net.Addr { return l.addr }
func (l *pipeListener) Close() error {
	testListeners.Lock()
	defer testListeners.Unlock()
	if testListeners.all[l.addr.String()] == l {
		delete(testListeners.all, l.addr.String())
		close(l.closed)
	}
	return nil
}
func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case <-l.closed:
		return nil, net.ErrClosed
	case c := <-l.incoming:
		return c, nil
	}
}

func dialLoopback(ctx context.Context, addr string) (net.Conn, error) {
	testListeners.Lock()
	l := testListeners.all[addr]
	testListeners.Unlock()
	if l == nil {
		return (&net.Dialer{}).DialContext(ctx, "tcp4", addr)
	}
	a, b := net.Pipe()
	select {
	case l.incoming <- pipeConn{b, l.addr}:
		return pipeConn{a, l.addr}, nil
	case <-l.closed:
	case <-ctx.Done():
	}
	a.Close()
	b.Close()
	return nil, net.ErrClosed
}
