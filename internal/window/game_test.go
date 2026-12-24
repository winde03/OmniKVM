package window

import (
	"bytes"
	"errors"
	"testing"
)

func TestVideoDimensions(t *testing.T) {
	for _, v := range []struct{ edge, w, h, tw, th int }{
		{1920, 3440, 1440, 1920, 802}, {0, 8192, 4320, 4096, 2160}, {3840, 1440, 2560, 1440, 2560},
		{2560, 801, 601, 800, 600}, {0, 4320, 4320, 2160, 2160}, {1280, 2160, 3840, 720, 1280},
	} {
		g := DefaultGame()
		g.Edge = v.edge
		if w, h := g.Dimensions(v.w, v.h); !g.Valid() || w != v.tw || h != v.th {
			t.Errorf("%+v got %dx%d", v, w, h)
		}
	}
	for _, g := range []Game{{"av1", 1920, 60, 35}, {"auto", 111, 60, 20}, {"hevc", 1280, 90, 151}, {"h264", 0, 120, 9}, {"auto", 0, 0, 40}} {
		if g.Valid() {
			t.Errorf("invalid %+v", g)
		}
	}
}
func TestVideoWire(t *testing.T) {
	var b bytes.Buffer
	f := Frame{Width: 1920, Height: 1080, Revision: 12, Image: []byte{0, 0, 1, 0x65, 23}, StreamInfo: StreamInfo{Codec: "h264", Capture: "WGC", Keyframe: true, EncWidth: 1280, EncHeight: 720}}
	if err := WriteFrame(&b, f); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadFrame(bytes.NewReader(b.Bytes())); err == nil {
		t.Fatal("legacy read")
	}
	if _, err := ReadStream(bytes.NewReader(b.Bytes()[:b.Len()-1]), true, nil); err == nil {
		t.Fatal("partial data accepted")
	}
	got, err := ReadStream(&b, true, nil)
	if err != nil || got.StreamInfo != f.StreamInfo || !bytes.Equal(got.Image, f.Image) {
		t.Fatal(got, err)
	}
	f.Stamp = 10
	if WriteFrame(&b, f) == nil {
		t.Fatal("UDP keyframe")
	}
	f.Keyframe = false
	f.Codec = "hevc"
	if WriteFrame(&b, f) != nil || WriteFrame(&b, Frame{Status: "已暂停"}) != nil {
		t.Fatal("write")
	}
	drop := errors.New("loss")
	if _, err := ReadStream(&b, true, func(stamp uint32, size int) ([]byte, error) {
		if stamp != 10 || size != len(f.Image) {
			t.Fatal("metadata")
		}
		return nil, drop
	}); !errors.Is(err, drop) {
		t.Fatal(err)
	}
	if got, err := ReadFrame(&b); err != nil || got.Status != "已暂停" {
		t.Fatal("TLS desynchronized", err)
	}
	for _, d := range []int{0, 1, 919, 1922, 8192} {
		f.EncWidth = d
		if WriteFrame(&b, f) == nil {
			t.Fatal("invalid size", d)
		}
	}
	for _, i := range []Input{{Kind: "video-port", Code: 0}, {Kind: "video-port", Code: 65536}, {Kind: "video-ack", Text: "x"}, {Kind: "video-error", Code: 1}} {
		if i.Valid() {
			t.Fatal("invalid feedback")
		}
	}
}
