package window

import (
	"bytes"
	"testing"
)

func TestGameKeysWire(t *testing.T) {
	var buf bytes.Buffer
	for _, kind := range []string{"game-key-down", "game-key-up"} {
		for code, scan := range map[int]uint16{123: 0x14b, 124: 0x14d, 125: 0x150, 126: 0x148, 13: 0x11, 0: 0x1e, 1: 0x1f, 2: 0x20, 49: 0x39, 36: 0x1c, 56: 0x2a, 60: 0x36, 59: 0x1d, 62: 0x11d, 18: 2, 122: 0x3b, 111: 0x58, 83: 0x4f, 76: 0x11c} {
			i := Input{Kind: kind, Code: code, Revision: 37}
			if err := WriteInput(&buf, i); err != nil {
				t.Fatal(i, err)
			}
			got, err := ReadInput(&buf)
			if err != nil || got != i || !got.IsGameKey() || WindowsScan(got.Code) != scan {
				t.Fatal(got, err)
			}
		}
	}
	click := Input{Kind: "down", Game: true, Code: 0, X: 35, Y: 18, Revision: 41, Order: 4}
	if err := WriteInput(&buf, click); err != nil {
		t.Fatal(err)
	}
	if got, err := ReadInput(&buf); got != click || err != nil {
		t.Fatal(got, err)
	}
	for _, bad := range []Input{
		{Kind: "game-key-down", Code: 13}, {Kind: "game-key-up", Revision: 1, Mods: 1},
		{Kind: "game-key-down", Revision: 1, Order: 4}, {Kind: "game-key-up", Revision: 1, Text: "W"},
		{Kind: "game-key-down", Revision: 1, X: 1}, {Kind: "game-key-up", Revision: 1, Game: true},
		{Kind: "down", Revision: 1, Game: true, Mods: 1}, {Kind: "text", Revision: 1, Text: "a", Game: true},
		{Kind: "game-key", Revision: 1}, {Kind: "key", Revision: 1, Code: 13},
	} {
		if bad.Valid() {
			t.Fatalf("invalid message accepted: %+v", bad)
		}
	}
	for _, code := range []int{-1, 52, 54, 55, 57, 58, 61, 63, 71, 127, 128, 9000} {
		if GameKey(code) || (Input{Kind: "game-key-down", Code: code, Revision: 1}).Valid() {
			t.Fatal("reserved or unrecognized code", code)
		}
	}
}
