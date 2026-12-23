package window

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/jpeg"
	"testing"
)

func TestWindowWire(t *testing.T) {
	var b bytes.Buffer
	if err := WriteHello(&b, Hello{Serial: 1, Title: "  测试\n\u202e窗口 "}); err != nil {
		t.Fatal(err)
	}
	h, err := ReadHello(&b)
	if err != nil || h.Title != "测试窗口" || h.Serial != 1 {
		t.Fatalf("invalid title: %v %v", h, err)
	}
	var raw bytes.Buffer
	if err := jpeg.Encode(&raw, image.NewRGBA(image.Rect(0, 0, 100, 40)), nil); err != nil {
		t.Fatal(err)
	}
	f := Frame{Width: 200, Height: 80, Image: raw.Bytes(), Revision: 4, Hint: "请重新点击输入框"}
	if err := WriteFrame(&b, f); err != nil {
		t.Fatal(err)
	}
	if err := WriteFrame(&b, Frame{Status: "桌面已暂停"}); err != nil {
		t.Fatal(err)
	}
	out, err := ReadFrame(&b)
	if err != nil || out.Width != f.Width || out.Height != f.Height || out.Hint != f.Hint || !bytes.Equal(out.Image, f.Image) {
		t.Fatal("JPEG mismatch")
	}
	out, err = ReadFrame(&b)
	if err != nil || out.Status != "桌面已暂停" || len(out.Image) != 0 {
		t.Fatal("unexpected image during pause")
	}
	for _, i := range []Input{{Kind: "text", Text: "回复👌", Revision: 4}, {Kind: "release"}, {Kind: "key", Code: 36, Revision: 4}, {Kind: "key", Code: 8, Mods: 2, Revision: 4}, {Kind: "ack"}} {
		if err := WriteInput(&b, i); err != nil {
			t.Fatal(err)
		}
		if got, err := ReadInput(&b); err != nil || got != i {
			t.Fatalf("got %+v %v", got, err)
		}
	}
}
func TestWindowBounds(t *testing.T) {
	for _, bad := range []Input{
		{Kind: "down", Code: 0}, {Kind: "up", Code: 3, Revision: 1}, {Kind: "hover", X: -1, Revision: 1}, {Kind: "wheel", DX: 32768, Revision: 1},
		{Kind: "text", Text: "文本\r\n", Revision: 1}, {Kind: "text", Text: "\x00", Revision: 1}, {Kind: "key", Code: 48, Mods: 4, Revision: 1},
		{Kind: "key", Code: 53, Mods: 2, Revision: 1}, {Kind: "key", Code: 55, Revision: 1}, {Kind: "send", Revision: 1}, {Kind: "ack", Code: 10}} {
		var b bytes.Buffer
		if err := writeJSON(&b, bad); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadInput(&b); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
	for _, h := range []header{{Status: "暂停", Hint: "不应与暂停同时出现"}, {Hint: "\u202e提示", Width: 1, Height: 1, Size: 1, Revision: 1}, {Size: MaxFrame + 1, Width: 10, Height: 10, Revision: 1}, {Size: 32, Status: "暂停"}, {Width: 20, Height: 40, Size: 4, Revision: 1}, {Width: -10, Height: 10, Size: 1, Revision: 1}} {
		var b bytes.Buffer
		writeJSON(&b, h)
		b.WriteString("abcd")
		if _, err := ReadFrame(&b); err == nil {
			t.Fatal("bad frame accepted")
		}
	}
	var b bytes.Buffer
	binary.Write(&b, binary.BigEndian, uint32(0xffffffff))
	if _, err := ReadHello(&b); err == nil {
		t.Fatal("oversized hello")
	}
}
