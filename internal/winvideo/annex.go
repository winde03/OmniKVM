// Package winvideo adapts hardware Media Foundation encoders. The bitstream
// normalizer has no OS dependencies so it can also be tested on the viewer.
package winvideo

import (
	"bytes"
	"encoding/binary"
	"errors"
)

const maxAU = 6 << 20

var badNAL = errors.New("硬件编码器输出格式无效")

// Each encoder owns this cache. Parameter sets from the previous window,
// resolution or encoder must never be spliced into a new stream.
type bitstream struct {
	hevc       bool
	lengthSize int
	params     [3][]byte // VPS (HEVC only), SPS, PPS
	started    bool
}

func (s *bitstream) kind(n []byte) int {
	if len(n) == 0 || n[0]&0x80 != 0 {
		return -1
	}
	if s.hevc {
		if len(n) < 2 || n[1]&7 == 0 {
			return -1
		}
		return int(n[0]>>1) & 63
	}
	return int(n[0] & 31)
}

func (s *bitstream) paramIndex(k int) int {
	if s.hevc {
		if k >= 32 && k <= 34 {
			return k - 32
		}
	} else if k == 7 || k == 8 {
		return k - 6
	}
	return -1
}

var startCode = []byte{0, 0, 1}

// Both 3- and 4-byte Annex B start codes occur in one hardware sample.
func splitNAL(b []byte, lengthSize int) ([][]byte, error) {
	if len(b) == 0 || len(b) > maxAU {
		return nil, badNAL
	}
	start := bytes.Index(b, startCode)
	annex := start >= 0 && start <= 3 && len(bytes.Trim(b[:start], "\x00")) == 0
	// A four-byte length of 256..511 also starts with 00 00 01.
	// Prefer the advertised length field when it parses the entire AU.
	if annex && lengthSize > 0 {
		if units, err := parseNAL(b, lengthSize, false); err == nil {
			return units, nil
		}
	}
	if annex {
		b = b[start+3:]
	} else if lengthSize == 0 {
		lengthSize = 4
	}
	return parseNAL(b, lengthSize, annex)
}

func parseNAL(b []byte, lengthSize int, annex bool) ([][]byte, error) {
	var units [][]byte
	for len(b) > 0 {
		if len(units) >= 2048 {
			return nil, badNAL
		}
		var n []byte
		if annex {
			i := bytes.Index(b, startCode)
			if i < 0 {
				n, b = b, nil
			} else {
				n, b = b[:i], b[i+3:]
			}
			n = bytes.TrimRight(n, "\x00")
		} else {
			if lengthSize < 1 || lengthSize > 4 || len(b) < lengthSize {
				return nil, badNAL
			}
			var size uint32
			for _, v := range b[:lengthSize] {
				size = size<<8 | uint32(v)
			}
			b = b[lengthSize:]
			if size > uint32(len(b)) {
				return nil, badNAL
			}
			n, b = b[:size], b[size:]
		}
		if len(n) == 0 {
			return nil, badNAL
		}
		units = append(units, n)
	}
	if len(units) == 0 {
		return nil, badNAL
	}
	return units, nil
}

// Some drivers expose the sequence header as avcC/hvcC rather than
// elementary-stream bytes. Configuration-record NAL sizes are always 16-bit.
func (s *bitstream) configure(b []byte) error {
	if len(b) == 0 || len(b) > 256<<10 {
		return badNAL
	}
	tmp := *s
	save := func(n []byte) error {
		k := s.kind(n)
		if k < 0 || len(n) > 65535 {
			return badNAL
		}
		if i := s.paramIndex(k); i >= 0 {
			tmp.params[i] = bytes.Clone(n)
		}
		return nil
	}
	if b[0] == 1 {
		groups := 2
		if s.hevc {
			if len(b) < 23 {
				return badNAL
			}
			tmp.lengthSize, groups, b = int(b[21]&3)+1, int(b[22]), b[23:]
		} else {
			if len(b) < 6 {
				return badNAL
			}
			tmp.lengthSize, b = int(b[4]&3)+1, b[5:]
		}
		for i := 0; i < groups; i++ {
			if len(b) < 1 {
				return badNAL
			}
			count := int(b[0])
			if s.hevc {
				if len(b) < 3 {
					return badNAL
				}
				count, b = int(binary.BigEndian.Uint16(b[1:])), b[3:]
			} else {
				if i == 0 {
					count &= 31
				}
				b = b[1:]
			}
			for j := 0; j < count; j++ {
				if len(b) < 2 {
					return badNAL
				}
				size := int(binary.BigEndian.Uint16(b))
				b = b[2:]
				if size > len(b) || save(b[:size]) != nil {
					return badNAL
				}
				b = b[size:]
			}
		}
	} else {
		units, err := splitNAL(b, 4)
		if err != nil {
			return err
		}
		for _, n := range units {
			if err := save(n); err != nil {
				return err
			}
		}
	}
	*s = tmp
	return nil
}

// Emit Annex B access units in decode order. A random access point always
// carries its parameter sets, even if the driver supplied them out of band.
func (s *bitstream) normalize(b []byte) ([]byte, bool, error) {
	units, err := splitNAL(b, s.lengthSize)
	if err != nil {
		return nil, false, err
	}
	key, picture := false, false
	payload := units[:0]
	for _, n := range units {
		k := s.kind(n)
		if k < 0 {
			return nil, false, badNAL
		}
		if i := s.paramIndex(k); i >= 0 {
			if len(n) > 65535 {
				return nil, false, badNAL
			}
			s.params[i] = bytes.Clone(n)
			continue
		}
		if s.hevc {
			picture = picture || k <= 31
			key = key || k >= 16 && k <= 21
			if k == 35 {
				continue
			} // access unit delimiter
		} else {
			picture = picture || k >= 1 && k <= 5
			key = key || k == 5
			if k == 9 {
				continue
			}
		}
		payload = append(payload, n)
	}
	if !picture || (!s.started && !key) {
		return nil, false, nil
	}
	size := 0
	var sets [][]byte
	if key {
		sets = s.params[:]
		if !s.hevc {
			sets = sets[1:]
		}
		for _, n := range sets {
			if len(n) == 0 {
				return nil, false, errors.New("硬件编码器未提供视频参数集")
			}
			size += 4 + len(n)
		}
	}
	for _, n := range payload {
		size += 4 + len(n)
	}
	if size > maxAU {
		return nil, false, errors.New("视频帧过大，请降低码率")
	}
	out := make([]byte, 0, size)
	for _, list := range [][][]byte{sets, payload} {
		for _, n := range list {
			out = append(out, 0, 0, 0, 1)
			out = append(out, n...)
		}
	}
	s.started = true
	return out, key, nil
}
