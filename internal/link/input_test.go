package link

import (
	"bytes"
	"net"
	"reflect"
	"testing"

	"omnikvm/internal/wire"
)

func inputPacket(e wire.Event) packet {
	return packet{Kind: "data", Message: wire.Message{Type: "input", Event: e}}
}

func TestControlFraming(t *testing.T) {
	cases := []struct {
		p    packet
		size int
	}{
		{inputPacket(wire.Event{Kind: "move", X: -1 << 22, Y: 1 << 22, Map: true}), 12},
		{inputPacket(wire.Event{Kind: "button", Code: 31, Down: true, X: -10, Y: 810}), 12},
		{inputPacket(wire.Event{Kind: "button", Code: 31, X: -10, Y: 810}), 12},
		{inputPacket(wire.Event{Kind: "wheel", X: 82, Y: 123, DX: -32767, DY: 32767, Map: true}), 16},
		{packet{Kind: "data", Message: wire.Message{Type: "roster", Text: `[{"name":"MacBook"}]`}}, 0},
		{inputPacket(wire.Event{Kind: "key", Code: 127, Down: true, Repeat: true, X: 201, Y: -84, Map: true}), 12},
		{packet{Kind: "data", Message: wire.Message{Type: "clip", Text: "abc"}}, 0},
		{inputPacket(wire.Event{Kind: "key", Code: 127, Map: true}), 12},
		{inputPacket(wire.Event{Kind: "release", Map: true}), 4},
		{packet{Kind: "data", Message: wire.Message{Type: "status", Size: 3}}, 0},
		{packet{Kind: "data", Message: wire.Message{Type: "input", ID: "extra", Event: wire.Event{Kind: "move"}}}, 0},
		{packet{Kind: "screens", Screens: []wire.Screen{{ID: "1", W: 1024, H: 900}}}, 0},
		{packet{Kind: "ping", Stamp: 99}, 0},
		{inputPacket(wire.Event{Kind: "move", DX: 4}), 0},
		{inputPacket(wire.Event{Kind: "key", Code: 256}), 0},
		{inputPacket(wire.Event{Kind: "wheel", DY: -32768}), 0},
	}
	var stream bytes.Buffer
	var enc, dec controlBuffer
	for _, tc := range cases {
		start := stream.Len()
		if err := enc.write(&stream, tc.p); err != nil {
			t.Fatal(err)
		}
		raw := stream.Bytes()[start:]
		if tc.size > 0 {
			if len(raw) != tc.size || raw[0]&0x80 == 0 {
				t.Fatalf("framing %v: %x", tc.p, raw)
			}
		} else {
			var original bytes.Buffer
			if err := writeFrame(&original, tc.p); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(raw, original.Bytes()) {
				t.Fatalf("changed JSON: %v", tc.p)
			}
		}
	}
	var p packet
	for _, tc := range cases {
		if err := dec.read(&stream, &p); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(p, tc.p) {
			t.Fatalf("got %+v, want %+v", p, tc.p)
		}
	}
	if stream.Len() != 0 {
		t.Fatal("remaining bytes")
	}
}

func TestCorruptInput(t *testing.T) {
	for _, frame := range [][]byte{
		{0xff, 0, 0, 255},
		{0xff, 0, 0, 0},
		{tagRelease, 0, 0, 0},
		{tagRelease, flagDown, 0, 4},
		{tagMove, 0, 0, 12, 2},
		{tagMove, 8, 0, 12, 0, 0, 0, 0, 0, 0, 0, 0},
		{tagMove, 0, 0, 12, 127, 0, 0, 0, 0, 0, 0, 0},
		{tagKey, 0, 128, 12, 0, 0, 0, 0, 0, 0, 0, 0},
		{tagButton, 0, 32, 12, 0, 0, 0, 0, 0, 0, 0, 0},
		{tagWheel, 0, 0, 16, 0, 0, 0, 0, 0, 0, 0, 0, 128, 0, 32, 0},
	} {
		var buf controlBuffer
		var p packet
		if err := buf.read(bytes.NewReader(frame), &p); err == nil || p.Message.Type != "" {
			t.Fatalf("accepted %x", frame)
		}
	}
}

func TestScanning(t *testing.T) {
	n := Node{}
	if n.Scanning() {
		t.Fatal("stopped")
	}
	n.r = &run{}
	if n.Scanning() {
		t.Fatal("unavailable")
	}
	n.r.udp = &net.UDPConn{}
	if !n.Scanning() {
		t.Fatal("available")
	}
}

// Measures framing alone, without TLS, scheduling, network or native injection.
func BenchmarkMouseFrame(b *testing.B) {
	orig := inputPacket(wire.Event{Kind: "move", X: -1440, Y: 876, Map: true})
	for _, binary := range []bool{true, false} {
		name := "JSON"
		if binary {
			name = "Binary"
		}
		b.Run(name, func(b *testing.B) {
			var stream bytes.Buffer
			stream.Grow(256)
			var enc, dec controlBuffer
			var got packet
			var size int
			b.ReportAllocs()
			for b.Loop() {
				stream.Reset()
				if binary {
					if err := enc.write(&stream, orig); err != nil {
						b.Fatal(err)
					}
					size = stream.Len()
					if err := dec.read(&stream, &got); err != nil {
						b.Fatal(err)
					}
				} else {
					if err := writeFrame(&stream, orig); err != nil {
						b.Fatal(err)
					}
					size = stream.Len()
					got = packet{}
					if err := readFrame(&stream, &got, maxFrame); err != nil {
						b.Fatal(err)
					}
				}
			}
			if got.Message != orig.Message {
				b.Fatal(got)
			}
			b.ReportMetric(float64(size), "bytes/frame")
		})
	}
}
