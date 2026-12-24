package link

import (
	"bytes"
	"crypto/tls"
	"net"
	"slices"
	"testing"
	"time"
)

type packetQueue struct {
	datagram
	packets [][]byte
	addr    *net.UDPAddr
}

func (p *packetQueue) SetReadDeadline(time.Time) error  { return nil }
func (p *packetQueue) SetWriteDeadline(time.Time) error { return nil }
func (p *packetQueue) Write(data []byte) (int, error) {
	p.packets = append(p.packets, bytes.Clone(data))
	return len(data), nil
}
func (p *packetQueue) ReadFromUDP(dst []byte) (int, *net.UDPAddr, error) {
	if len(p.packets) == 0 {
		return 0, nil, net.ErrClosed
	}
	data := p.packets[0]
	p.packets = p.packets[1:]
	return copy(dst, data), p.addr, nil
}

func mediaPair(t *testing.T) (net.Conn, net.Conn) {
	t.Helper()
	windows := make(chan net.Conn, 1)
	host := start(t, t.TempDir(), "host", Hooks{Window: func(_ string, c net.Conn) { windows <- c }})
	client := startOnOS(t, t.TempDir(), "client", "windows", Hooks{})
	pair(t, host, client)
	src, err := client.DialWindow(host.id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { src.Close() })
	waitFor(t, func() bool { return len(windows) > 0 })
	dst := <-windows
	t.Cleanup(func() { dst.Close() })
	return src, dst
}
func TestMediaPacketDelivery(t *testing.T) {
	src, dst := mediaPair(t)
	q := &packetQueue{addr: &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 48000}}
	bound := func(c net.Conn) *mediaSocket {
		b := bindMedia(c.(*stream).Conn.(*tls.Conn).ConnectionState(), q.addr.IP)
		if b == nil {
			t.Fatal("cannot bind to window session")
		}
		b.datagram = q
		return b
	}
	s := &MediaSender{mediaSocket: bound(src), start: time.Now(), seq: 65532}
	r := &MediaReceiver{mediaSocket: bound(dst)}
	send := func(ts uint32, b []byte) {
		t.Helper()
		if err := s.Send(ts, b); err != nil {
			t.Fatal(err)
		}
	}
	read := func(ts uint32, b []byte) {
		t.Helper()
		got, err := r.ReadFrame(ts, len(b))
		if err != nil || !bytes.Equal(got, b) {
			t.Fatalf("frame %d length %d: %v", ts, len(got), err)
		}
	}
	lost := func(ts uint32, n int) {
		t.Helper()
		if got, err := r.ReadFrame(ts, n); err != ErrMediaLost || len(got) != 0 {
			t.Fatal("accepted an incomplete frame")
		}
	}
	b := bytes.Repeat([]byte{0, 0, 0, 1, 0x41, 37}, 850)
	send(100, b)
	if len(q.packets) < 4 || bytes.Contains(q.packets[0], b[:64]) {
		t.Fatal("invalid packetization")
	}
	replay := bytes.Clone(q.packets[0])
	q.packets[1], q.packets[2] = q.packets[2], q.packets[1]
	bad := bytes.Clone(replay)
	bad[len(bad)-1] ^= 1
	q.packets = append([][]byte{bad}, q.packets...)
	read(100, b)
	q.packets = append(q.packets, replay)
	lost(100, fragment)
	send(200, b)
	q.packets = q.packets[:len(q.packets)-1]
	send(300, b)
	lost(200, len(b))
	read(300, b)
	send(400, b)
	q.packets[0][15] ^= 1
	lost(400, len(b))
	large := bytes.Repeat([]byte{99}, MaxDatagramFrame)
	send(500, large)
	slices.Reverse(q.packets)
	read(500, large)
	if s.Send(501, append(large, 1)) == nil || s.Send(0, b) == nil || s.Send(502, nil) == nil {
		t.Fatal("invalid media accepted")
	}
	lost(0, 1)
	lost(600, MaxDatagramFrame+1)
}
func TestMediaLoopback(t *testing.T) {
	src, dst := mediaPair(t)
	if OpenMediaSender(src, 1) != nil || OpenMediaSender(src, 65536) != nil || OpenMediaSender(src, 0) != nil {
		t.Fatal("invalid UDP port")
	}
	r := OpenMediaReceiver(dst)
	if r == nil {
		t.Skip("UDP loopback unavailable")
	}
	defer r.Close()
	s := OpenMediaSender(src, r.Port())
	if s == nil {
		t.Fatal("sender unavailable")
	}
	defer s.Close()
	data := bytes.Repeat([]byte{42}, 8192)
	ts := s.Timestamp()
	if err := s.Send(ts, data); err != nil {
		t.Fatal(err)
	}
	got, err := r.ReadFrame(ts, len(data))
	if err != nil || !bytes.Equal(got, data) {
		t.Fatal("delivery failed", err)
	}
}
