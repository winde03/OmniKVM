package link

import (
	"crypto/tls"
	"encoding/binary"
	"errors"
	"net"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/srtp/v3"
)

// The TLS window connection carries authenticated frame headers, IDRs,
// pause state, and all input. Only disposable delta pictures may go over
// this paired, one-way SRTP path. Each connection owns a fresh context;
// never recreate a sender or reset its sequence numbers on a mode change.
const (
	MaxDatagramFrame = 320 << 10
	fragment         = 1160
	payloadType      = 96 // private Annex B payload, prefixed by a uint16 fragment index
)

var ErrMediaLost = errors.New("视频分片超时")

type datagram interface {
	Close() error
	LocalAddr() net.Addr
	SetWriteDeadline(time.Time) error
	SetReadDeadline(time.Time) error
	Write([]byte) (int, error)
	ReadFromUDP([]byte) (int, *net.UDPAddr, error)
}

type mediaSocket struct {
	datagram
	cipher *srtp.Context
	ssrc   uint32
	peer   net.IP
}
type MediaSender struct {
	*mediaSocket
	seq   uint16
	start time.Time
	last  uint32
}
type MediaReceiver struct {
	*mediaSocket
	ahead []byte
}

// Both endpoints already completed the certificate and live-session checks
// in bindStream. Bind the media key to this exact TLS connection, not just
// to the peer, port, or screen. The secret never traverses the wire.
func mediaContext(c net.Conn, port int) *mediaSocket {
	b, ok := c.(*stream)
	if !ok {
		return nil
	}
	conn, ok := b.Conn.(*tls.Conn)
	if !ok {
		return nil
	}
	local, ok := c.LocalAddr().(*net.TCPAddr)
	if !ok || local.IP.To4() == nil {
		return nil
	}
	peer, ok := c.RemoteAddr().(*net.TCPAddr)
	if !ok || peer.IP.To4() == nil {
		return nil
	}
	bound := bindMedia(conn.ConnectionState(), peer.IP)
	if bound == nil {
		return nil
	}
	addr := &net.UDPAddr{IP: local.IP}
	var sock *net.UDPConn
	var err error
	if port == 0 {
		sock, err = net.ListenUDP("udp4", addr)
		if err == nil {
			_ = sock.SetReadBuffer(2 << 20)
		}
	} else {
		if port < 1024 || port > 65535 {
			return nil
		}
		sock, err = net.DialUDP("udp4", addr, &net.UDPAddr{IP: peer.IP, Port: port})
	}
	if err != nil {
		return nil
	}
	bound.datagram = sock
	return bound
}

func bindMedia(cs tls.ConnectionState, peer net.IP) *mediaSocket {
	material, err := cs.ExportKeyingMaterial("EXPORTER-OmniKVM-Window-SRTP-v1", nil, 32)
	if err != nil {
		return nil
	}
	defer clear(material)
	ctx, err := srtp.CreateContext(material[:16], material[16:28], srtp.ProtectionProfileAeadAes128Gcm, srtp.SRTPReplayProtection(512))
	if err != nil {
		return nil
	}
	return &mediaSocket{cipher: ctx, ssrc: binary.BigEndian.Uint32(material[28:]), peer: peer}
}

func OpenMediaReceiver(c net.Conn) *MediaReceiver {
	if b := mediaContext(c, 0); b != nil {
		return &MediaReceiver{mediaSocket: b}
	}
	return nil
}
func (r *MediaReceiver) Port() int { return r.LocalAddr().(*net.UDPAddr).Port }
func OpenMediaSender(c net.Conn, port int) *MediaSender {
	if port != 0 {
		if b := mediaContext(c, port); b != nil {
			return &MediaSender{mediaSocket: b, start: time.Now()}
		}
	}
	return nil
}
func (s *MediaSender) Timestamp() uint32 {
	t := uint32(time.Since(s.start).Microseconds() * 9 / 100)
	if t == s.last || t == 0 {
		t = s.last + 1
		if t == 0 {
			t = 1
		}
	}
	s.last = t
	return t
}

func (s *MediaSender) Send(stamp uint32, data []byte) error {
	if len(data) == 0 || len(data) > MaxDatagramFrame || stamp == 0 {
		return ErrMediaLost
	}
	s.SetWriteDeadline(time.Now().Add(40 * time.Millisecond))
	var plain [fragment + 14]byte
	var encrypted [fragment + 30]byte
	for offset := 0; offset < len(data); offset += fragment {
		end := min(len(data), offset+fragment)
		h := rtp.Header{Version: 2, PayloadType: payloadType, SequenceNumber: s.seq, Timestamp: stamp, SSRC: s.ssrc, Marker: end == len(data)}
		s.seq++
		if _, err := h.MarshalTo(plain[:]); err != nil {
			return err
		}
		binary.BigEndian.PutUint16(plain[12:], uint16(offset/fragment))
		n := copy(plain[14:], data[offset:end])
		pkt, err := s.cipher.EncryptRTP(encrypted[:0], plain[:14+n], nil)
		if err != nil {
			return err
		}
		if _, err = s.Write(pkt); err != nil {
			return err
		}
	}
	return nil
}

func (r *MediaReceiver) read(buf []byte) ([]byte, error) {
	for {
		n, addr, err := r.ReadFromUDP(buf)
		if err != nil {
			return nil, ErrMediaLost
		}
		if !addr.IP.Equal(r.peer) || n < 31 || n > fragment+30 || buf[0] != 0x80 || buf[1]&127 != payloadType || binary.BigEndian.Uint32(buf[8:]) != r.ssrc {
			continue
		}
		packet, e := r.cipher.DecryptRTP(nil, buf[:n], nil)
		if e == nil && len(packet) > 14 {
			return packet, nil
		}
	}
}

// A missing delta must not block the next IDR. Accept reordering within
// a frame, bound memory by its authenticated size, and request recovery
// on the first missing fragment. No partial frame reaches VideoToolbox.
func (r *MediaReceiver) ReadFrame(stamp uint32, size int) ([]byte, error) {
	if r == nil || stamp == 0 || size <= 0 || size > MaxDatagramFrame {
		return nil, ErrMediaLost
	}
	data := make([]byte, size)
	count := (size + fragment - 1) / fragment
	received := make([]bool, count)
	r.SetReadDeadline(time.Now().Add(45 * time.Millisecond))
	var buf [1500]byte
	for count > 0 {
		packet := r.ahead
		r.ahead = nil
		if packet == nil {
			var err error
			if packet, err = r.read(buf[:]); err != nil {
				return nil, err
			}
		}
		ts := binary.BigEndian.Uint32(packet[4:])
		if ts != stamp {
			if int32(ts-stamp) > 0 {
				r.ahead = packet
				return nil, ErrMediaLost
			}
			continue
		}
		i := int(binary.BigEndian.Uint16(packet[12:]))
		start := i * fragment
		if i >= len(received) || received[i] || len(packet)-14 != min(fragment, size-start) || (packet[1]&128 != 0) != (i+1 == len(received)) {
			return nil, ErrMediaLost
		}
		copy(data[start:], packet[14:])
		received[i] = true
		count--
	}
	return data, nil
}
