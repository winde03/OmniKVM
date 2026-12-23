// Package drop sends files on a dedicated authenticated link. A link carries
// one file, never keyboard/mouse events. Only an explicit local Accept permits
// the receiver to create a file.
package drop

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"slices"
	"sync"
	"time"
)

const (
	MaxSize      = 100 << 30
	maxActive    = 4
	maxHistory   = 50
	offerTimeout = 2 * time.Minute
	idleTimeout  = 30 * time.Second
)

var (
	errCancelled = errors.New("传输已取消")
	errInactive  = errors.New("传输已结束或不存在")
	errBusy      = errors.New("最多同时传输 4 个文件")
	errTimeout   = errors.New("等待接收超时")
)

type Transfer struct {
	ID        string `json:"id"`
	Peer      string `json:"peer"`
	Name      string `json:"name"`
	Direction string `json:"direction"`
	Status    string `json:"status"`
	Error     string `json:"error"`
	Size      int64  `json:"size"`
	Done      int64  `json:"done"`
}

type entry struct {
	Transfer
	conn     net.Conn
	accept   chan struct{}
	cancel   chan struct{}
	finished chan struct{}
}

type Manager struct {
	dir     string
	dial    func(string) (net.Conn, error)
	mu      sync.Mutex
	active  []*entry   // stable offer order across UI polls, at most maxActive
	history []Transfer // most recent first
}

func New(dir string, dial func(string) (net.Conn, error)) *Manager {
	return &Manager{dir: dir, dial: dial}
}

func (m *Manager) List() []Transfer {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Transfer, 0, len(m.active)+len(m.history))
	for _, e := range m.active {
		// A slot may be reserved while reading an unverified header.
		if e.Status != "" {
			out = append(out, e.Transfer)
		}
	}
	return append(out, m.history...)
}

func (m *Manager) reserve(t Transfer, c net.Conn) (*entry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.active) >= maxActive {
		return nil, errBusy
	}
	t.ID = rand.Text()
	e := &entry{Transfer: t, conn: c, accept: make(chan struct{}), cancel: make(chan struct{}), finished: make(chan struct{})}
	m.active = append(m.active, e)
	return e, nil
}

// finish is the single owner of the terminal result for each worker.
// Cancellation can race with EOF, which must not replace a user's decision.
func (m *Manager) finish(e *entry, err error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := slices.Index(m.active, e)
	m.active = slices.Delete(m.active, i, i+1)
	defer close(e.finished)
	if e.Name == "" {
		return err // Unverified header.
	}
	switch {
	case e.Status == "cancelled" || errors.Is(err, errCancelled) || errors.Is(err, context.Canceled):
		e.Status = "cancelled"
		err = errCancelled
	case err != nil:
		e.Status = "failed"
		e.Error = err.Error()
	default:
		e.Status = "done"
	}
	if len(m.history) < maxHistory {
		m.history = append(m.history, Transfer{})
	}
	copy(m.history[1:], m.history)
	m.history[0] = e.Transfer
	return err
}

// lookup is called with m.mu held.
func (m *Manager) lookup(id string) *entry {
	for _, e := range m.active {
		if e.ID == id {
			return e
		}
	}
	return nil
}

func (m *Manager) Accept(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	e := m.lookup(id)
	if e == nil || e.Direction != "receive" || e.Status != "pending" {
		return errInactive
	}
	e.Status = "transferring"
	close(e.accept)
	return nil
}

func (m *Manager) Cancel(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	e := m.lookup(id)
	if e == nil || e.Status == "done" || e.Status == "cancelled" {
		return errInactive
	}
	abort(e)
	return nil
}

// abort is called with m.mu held. Interrupt blocked network I/O without
// waiting for TLS close_notify or competing with the worker for Close.
func abort(e *entry) {
	if e.Status == "done" || e.Status == "cancelled" {
		return
	}
	if e.Status != "" {
		e.Status = "cancelled"
	}
	select {
	case <-e.cancel:
		return
	default:
		close(e.cancel)
	}
	if e.conn != nil {
		_ = e.conn.SetDeadline(time.Now())
		go e.conn.Close()
	}
}

func (m *Manager) CancelPeer(peer string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range m.active {
		if e.Peer == peer {
			abort(e)
		}
	}
}

// Stop cancels active work. It is safe to reuse the manager after stopping.
// Give receive workers a chance to clean up on app quit. Do not wait on the
// upload handler's reader, which is owned by the local HTTP server.
func (m *Manager) Stop() {
	m.mu.Lock()
	var cleanup []chan struct{}
	for _, e := range m.active {
		abort(e)
		if e.Direction == "receive" {
			cleanup = append(cleanup, e.finished)
		}
	}
	m.mu.Unlock()
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	for _, done := range cleanup {
		select {
		case <-done:
		case <-timer.C:
			return
		}
	}
}

func (m *Manager) Send(ctx context.Context, peer, name string, size int64, r io.Reader) (err error) {
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = validate(name, size); err != nil {
		return err
	}
	if peer == "" || r == nil || m.dial == nil {
		return errors.New("请选择在线设备和文件")
	}
	e, err := m.reserve(Transfer{Peer: peer, Name: name, Direction: "send", Status: "pending", Size: size}, nil)
	if err != nil {
		return err
	}
	defer func() { err = m.finish(e, err) }()
	stop := context.AfterFunc(ctx, func() { _ = m.Cancel(e.ID) })
	defer stop()
	c, err := m.dial(peer)
	if err != nil {
		return err
	}
	defer c.Close()
	m.mu.Lock()
	e.conn = c
	cancelled := e.Status == "cancelled"
	m.mu.Unlock()
	if cancelled {
		return errCancelled
	}
	return m.sendFile(e, r)
}

// Bulk is invoked only by an authenticated peer's link handler and owns c.
func (m *Manager) Bulk(peer string, c net.Conn) {
	defer c.Close()
	if peer == "" {
		return
	}
	e, err := m.reserve(Transfer{Peer: peer, Direction: "receive"}, c)
	if err != nil {
		_ = c.SetWriteDeadline(time.Now().Add(2 * time.Second))
		_, _ = c.Write([]byte{busy})
		return
	}
	_ = m.finish(e, m.receiveFile(e))
}
