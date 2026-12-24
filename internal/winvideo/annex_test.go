package winvideo

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func packet(prefix int, nals ...[]byte) []byte {
	var b []byte
	for _, n := range nals {
		if prefix == 0 {
			b = append(b, 0, 0, 0, 1)
		} else {
			nbytes := binary.BigEndian.AppendUint32(nil, uint32(len(n)))
			b = append(b, nbytes[4-prefix:]...)
		}
		b = append(b, n...)
	}
	return b
}

func TestRandomAccess(t *testing.T) {
	for _, hevc := range []bool{false, true} {
		s := bitstream{hevc: hevc}
		params := [][]byte{{0x67, 0x4d, 1}, {0x68, 0x44}}
		intra, delta := []byte{0x65, 2}, []byte{0x41, 3}
		if hevc {
			params = [][]byte{{64, 1, 1}, {66, 1, 2}, {68, 1, 3}}
			intra, delta = []byte{38, 1, 4}, []byte{2, 1, 5}
		}
		if b, k, err := s.normalize(packet(0, delta)); b != nil || k || err != nil {
			t.Fatal("delta before random access")
		}
		if _, _, err := s.normalize(packet(0, intra)); err == nil {
			t.Fatal("undecodable key")
		}
		first := packet(0, append(params, intra)...)
		got, key, err := s.normalize(first)
		if !bytes.Equal(got, first) || !key || err != nil {
			t.Fatal("in-band sets", got, key, err)
		}
		clear(first)
		want := packet(0, append(params, intra)...)
		if !bytes.Equal(got, want) {
			t.Fatal("encoded data aliases COM buffer")
		}
		if got, key, err = s.normalize(packet(4, intra)); err != nil || !key || !bytes.Equal(got, want) {
			t.Fatal("cached sets", got, key, err)
		}
		if got, key, err = s.normalize(packet(0, delta)); err != nil || key || !bytes.Equal(got, packet(0, delta)) {
			t.Fatal("delta", got, key, err)
		}
	}
}

func TestHeaders(t *testing.T) {
	sps, pps, idr := []byte{0x67, 0x42, 3}, []byte{0x68, 2}, []byte{0x65, 5}
	header := append([]byte{1, 0x42, 0, 30, 0xfd, 0xe1}, packet(2, sps)...)
	header = append(append(header, 1), packet(2, pps)...)
	s := bitstream{}
	if err := s.configure(header); err != nil {
		t.Fatal(err)
	}
	data, key, err := s.normalize(packet(2, idr))
	if err != nil || !key || !bytes.Equal(data, packet(0, sps, pps, idr)) {
		t.Fatal("avcC", data, key, err)
	}
	s = bitstream{hevc: true}
	params := [][]byte{{64, 1, 7}, {66, 1, 8}, {68, 1, 9}}
	header = make([]byte, 23)
	header[0], header[21], header[22] = 1, 3, 3
	for i, n := range params {
		header = append(header, byte(32+i), 0, 1)
		header = append(header, packet(2, n)...)
	}
	if err := s.configure(header); err != nil {
		t.Fatal(err)
	}
	idr = []byte{40, 1, 12}
	data, key, err = s.normalize(packet(4, idr))
	if err != nil || !key || !bytes.Equal(data, packet(0, append(params, idr)...)) {
		t.Fatal("hvcC", data, key, err)
	}
	if err := s.configure(header[:len(header)-1]); err == nil {
		t.Fatal("truncated configuration accepted")
	}
}

func TestFraming(t *testing.T) {
	s := bitstream{}
	b := []byte{0, 0, 1, 0x67, 4, 0, 0, 0, 1, 0x68, 5, 0, 0, 1, 0x65, 6}
	data, key, err := s.normalize(b)
	if err != nil || !key || !bytes.Equal(data, packet(0, []byte{0x67, 4}, []byte{0x68, 5}, []byte{0x65, 6})) {
		t.Fatal("mixed Annex B", err)
	}
	for _, b := range [][]byte{nil, {1, 2, 3}, {0, 0, 1}, {0, 0, 0, 10, 0x65}, {0, 0, 1, 0x81, 2}, bytes.Repeat([]byte{0, 0, 1, 0x41}, 2049)} {
		if _, _, err := s.normalize(b); err == nil {
			t.Fatal("invalid unit accepted")
		}
	}
}

func FuzzBitstream(f *testing.F) {
	f.Add(false, []byte{0, 0, 1, 0x67, 1}, []byte{0, 0, 1, 0x65, 5})
	f.Add(true, []byte{1, 8, 3}, []byte{0, 0, 1, 0x26, 1})
	f.Fuzz(func(t *testing.T, hevc bool, header, data []byte) {
		s := bitstream{hevc: hevc}
		_ = s.configure(header)
		out, key, err := s.normalize(data)
		if err == nil && len(out) > 0 && (!key || len(out) > maxAU || !bytes.HasPrefix(out, []byte{0, 0, 0, 1})) {
			t.Fatal("invalid first AU")
		}
	})
}

func TestDeclaredLengthOverlapsStartCode(t *testing.T) {
	for _, size := range []int{256, 257, 511} {
		nal := bytes.Repeat([]byte{0x41}, size)
		got, err := splitNAL(packet(4, nal), 4)
		if err != nil || len(got) != 1 || !bytes.Equal(got[0], nal) {
			t.Fatalf("length %d read as a start code", size)
		}
	}
}
