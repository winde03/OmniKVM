package drop

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"time"
)

// One stream: ready, [magic | size (u64) | byte length (u16) | UTF-8 name],
// accepted, start, size bytes of content, SHA-256, committed. No path or file
// attributes cross the wire. The digest is verified before the final name exists.
const (
	magic          = "OKF1"
	ready     byte = 1
	accepted  byte = 2
	start     byte = 3
	committed byte = 4
	busy      byte = 5
	rejected  byte = 6
)

var errProtocol = errors.New("文件传输协议错误")

func signal(c net.Conn, b byte) error {
	if err := c.SetWriteDeadline(time.Now().Add(idleTimeout)); err != nil {
		return err
	}
	_, err := c.Write([]byte{b})
	return err
}

func expect(c net.Conn, want byte, timeout time.Duration) error {
	if err := c.SetReadDeadline(time.Now().Add(timeout)); err != nil {
		return err
	}
	var b [1]byte
	if _, err := io.ReadFull(c, b[:]); err != nil {
		if errors.Is(err, io.EOF) && (want == accepted || want == start) {
			return errCancelled
		}
		return err
	}
	switch b[0] {
	case want:
		return nil
	case busy:
		return errors.New("对方正在传输多个文件，请稍后再试")
	case rejected:
		return errors.New("对方无法保存文件，请检查磁盘空间和接收目录")
	default:
		return errProtocol
	}
}

func (m *Manager) sendFile(e *entry, r io.Reader) error {
	c := e.conn
	if err := expect(c, ready, idleTimeout); err != nil {
		return err
	}
	header := make([]byte, 14+len(e.Name))
	copy(header, magic)
	binary.BigEndian.PutUint64(header[4:], uint64(e.Size))
	binary.BigEndian.PutUint16(header[12:], uint16(len(e.Name)))
	copy(header[14:], e.Name)
	if err := c.SetWriteDeadline(time.Now().Add(idleTimeout)); err != nil {
		return err
	}
	if _, err := c.Write(header); err != nil {
		return err
	}
	if err := expect(c, accepted, offerTimeout+idleTimeout); err != nil {
		return err
	}
	m.mu.Lock()
	if e.Status == "cancelled" {
		m.mu.Unlock()
		return errCancelled
	}
	e.Status = "transferring"
	m.mu.Unlock()
	if err := signal(c, start); err != nil {
		return err
	}
	digest, err := m.copyFile(e, c, r)
	if err != nil {
		return err
	}
	if err = c.SetWriteDeadline(time.Now().Add(idleTimeout)); err != nil {
		return err
	}
	if _, err = c.Write(digest); err != nil {
		return err
	}
	if err = expect(c, committed, idleTimeout); err != nil {
		return fmt.Errorf("未收到保存确认，请核对接收目录（%w）", err)
	}
	return nil
}

func readHeader(c net.Conn) (string, int64, error) {
	var h [14]byte
	if err := c.SetReadDeadline(time.Now().Add(idleTimeout)); err != nil {
		return "", 0, err
	}
	if _, err := io.ReadFull(c, h[:]); err != nil {
		return "", 0, err
	}
	n := binary.BigEndian.Uint16(h[12:])
	if string(h[:4]) != magic || n == 0 || n > maxNameBytes {
		return "", 0, errProtocol
	}
	name := make([]byte, n)
	if _, err := io.ReadFull(c, name); err != nil {
		return "", 0, err
	}
	size := int64(binary.BigEndian.Uint64(h[4:]))
	return string(name), size, validate(string(name), size)
}

func (m *Manager) receiveFile(e *entry) error {
	c := e.conn
	if err := signal(c, ready); err != nil {
		return err
	}
	name, size, err := readHeader(c)
	if err != nil {
		return err
	}
	m.mu.Lock()
	select {
	case <-e.cancel:
		m.mu.Unlock()
		return errCancelled
	default:
		e.Name, e.Size, e.Status = name, size, "pending"
	}
	m.mu.Unlock()
	// During the human confirmation window, a read detects sender cancellation
	// immediately. It may not consume file contents until we have accepted.
	begin := make(chan error, 1)
	go func() { begin <- expect(c, start, offerTimeout+idleTimeout) }()
	timer := time.NewTimer(offerTimeout)
	defer timer.Stop()
	select {
	case <-e.cancel:
		return errCancelled
	case err = <-begin:
		if err == nil {
			return errProtocol
		}
		return err
	case <-timer.C:
		return errTimeout
	case <-e.accept:
	}

	if err = os.MkdirAll(m.dir, 0700); err != nil {
		_ = signal(c, rejected)
		return err
	}
	root, err := os.OpenRoot(m.dir)
	if err != nil {
		_ = signal(c, rejected)
		return err
	}
	defer root.Close()
	tmp := ".omnikvm-" + e.ID + ".part"
	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		_ = signal(c, rejected)
		return err
	}
	defer root.Remove(tmp)
	defer f.Close()
	if err = signal(c, accepted); err != nil {
		return err
	}
	timer.Reset(idleTimeout)
	select {
	case <-e.cancel:
		return errCancelled
	case <-timer.C:
		return errors.New("对方未开始传输")
	case err = <-begin:
		if err != nil {
			return err
		}
	}
	digest, err := m.copyFile(e, f, c)
	if err != nil {
		return err
	}
	if err = c.SetReadDeadline(time.Now().Add(idleTimeout)); err != nil {
		return err
	}
	var want [sha256.Size]byte
	if _, err = io.ReadFull(c, want[:]); err != nil {
		return err
	}
	if !bytes.Equal(want[:], digest) {
		return errors.New("文件校验失败，已丢弃未完成文件")
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}

	// The final publication is mutually exclusive with cancellation.
	m.mu.Lock()
	if e.Status == "cancelled" {
		m.mu.Unlock()
		return errCancelled
	}
	final, err := publish(root, tmp, name)
	if err == nil {
		e.Name, e.Status = final, "done"
	}
	m.mu.Unlock()
	if err != nil {
		_ = signal(c, rejected)
		return err
	}
	// A lost acknowledgement cannot undo the completed local transfer.
	_ = signal(c, committed)
	return nil
}

// The same fixed-size buffer is reused for the whole stream. Progress is
// counted only after each chunk is fully written; total bytes are 64-bit.
func (m *Manager) copyFile(e *entry, w io.Writer, r io.Reader) ([]byte, error) {
	h := sha256.New()
	buf := make([]byte, 256<<10)
	for remaining := e.Size; remaining > 0; {
		select {
		case <-e.cancel:
			return nil, errCancelled
		default:
		}
		chunk := buf[:min(int64(len(buf)), remaining)]
		if err := e.conn.SetDeadline(time.Now().Add(idleTimeout)); err != nil {
			return nil, err
		}
		if _, err := io.ReadFull(r, chunk); err != nil {
			return nil, err
		}
		if n, err := w.Write(chunk); err != nil {
			return nil, err
		} else if n != len(chunk) {
			return nil, io.ErrShortWrite
		}
		_, _ = h.Write(chunk)
		remaining -= int64(len(chunk))
		m.mu.Lock()
		e.Done = e.Size - remaining
		m.mu.Unlock()
	}
	return h.Sum(nil), nil
}
