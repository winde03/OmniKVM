package link

import (
	"encoding/binary"
	"errors"
	"io"

	"omnikvm/internal/wire"
)

// High-bit headers are reserved for native input on the paired control
// connection. Ordinary JSON lengths are bounded by maxFrame (< 2^31).
//
//	kind   flags   code   frame bytes  [ x:i32 y:i32 ] [ dx:i16 dy:i16 ]
//
// All numbers are big-endian. Each direction has its own reusable buffer.
// No batching: a key-up or a release stays ordered with moves and messages.
type controlBuffer [16]byte

const (
	tagMove byte = 0x81 + iota
	tagKey
	tagButton
	tagRelease
	tagWheel
)
const (
	flagDown byte = 1 << iota
	flagRepeat
	flagMap
)

var errInput = errors.New("无效的输入数据帧")

// Validate before narrowing integer fields and after decoding a binary frame.
// Noncanonical outbound messages retain the original JSON representation.
func inputTag(e wire.Event) byte {
	if e.X < -1<<22 || e.X > 1<<22 || e.Y < -1<<22 || e.Y > 1<<22 {
		return 0
	}
	if e.Kind != "wheel" && (e.DX != 0 || e.DY != 0) {
		return 0
	}
	if e.Kind != "key" && e.Kind != "button" && (e.Code != 0 || e.Down || e.Repeat) {
		return 0
	}
	switch e.Kind {
	case "move":
		return tagMove
	case "key":
		if e.Code >= 0 && e.Code <= 127 && (!e.Repeat || e.Down) {
			return tagKey
		}
	case "button":
		if e.Code >= 0 && e.Code <= 31 && !e.Repeat {
			return tagButton
		}
	case "release":
		if e.X == 0 && e.Y == 0 {
			return tagRelease
		}
	case "wheel":
		if e.DX >= -32767 && e.DX <= 32767 && e.DY >= -32767 && e.DY <= 32767 {
			return tagWheel
		}
	}
	return 0
}

func inputSize(tag byte) byte {
	switch tag {
	case tagRelease:
		return 4
	case tagMove, tagKey, tagButton:
		return 12
	case tagWheel:
		return 16
	default:
		return 0
	}
}

func (b *controlBuffer) write(w io.Writer, p packet) error {
	m := p.Message
	tag := inputTag(m.Event)
	if tag == 0 || p.Kind != "data" || m.Type != "input" || m.Text != "" || m.ID != "" || m.From != "" || m.To != "" || m.Name != "" || m.Size != 0 || p.Stamp != 0 || p.Screens != nil {
		return writeFrame(w, p)
	}
	e := m.Event
	n := inputSize(tag)
	b[0], b[1], b[2], b[3] = tag, 0, byte(e.Code), n
	if e.Down {
		b[1] |= flagDown
	}
	if e.Repeat {
		b[1] |= flagRepeat
	}
	if e.Map {
		b[1] |= flagMap
	}
	if n >= 12 {
		binary.BigEndian.PutUint32(b[4:8], uint32(e.X))
		binary.BigEndian.PutUint32(b[8:12], uint32(e.Y))
	}
	if n == 16 {
		binary.BigEndian.PutUint16(b[12:14], uint16(e.DX))
		binary.BigEndian.PutUint16(b[14:16], uint16(e.DY))
	}
	written, err := w.Write(b[:n])
	if err == nil && written != int(n) {
		return io.ErrShortWrite
	}
	return err
}

func (b *controlBuffer) read(r io.Reader, p *packet) error {
	*p = packet{}
	if _, err := io.ReadFull(r, b[:4]); err != nil {
		return err
	}
	if b[0]&0x80 == 0 {
		return readJSONBody(r, p, maxFrame, binary.BigEndian.Uint32(b[:4]))
	}
	tag, flags, n := b[0], b[1], b[3]
	if n == 0 || inputSize(tag) != n || flags&^(flagDown|flagRepeat|flagMap) != 0 {
		return errInput
	}
	if _, err := io.ReadFull(r, b[4:n]); err != nil {
		return err
	}
	kinds := [...]string{"move", "key", "button", "release", "wheel"}
	e := wire.Event{Kind: kinds[tag-tagMove], Code: int(b[2]), Down: flags&flagDown != 0, Repeat: flags&flagRepeat != 0, Map: flags&flagMap != 0}
	if n >= 12 {
		e.X = int(int32(binary.BigEndian.Uint32(b[4:8])))
		e.Y = int(int32(binary.BigEndian.Uint32(b[8:12])))
	}
	if n == 16 {
		e.DX = int(int16(binary.BigEndian.Uint16(b[12:14])))
		e.DY = int(int16(binary.BigEndian.Uint16(b[14:16])))
	}
	if inputTag(e) != tag {
		return errInput
	}
	*p = packet{Kind: "data", Message: wire.Message{Type: "input", Event: e}}
	return nil
}
