package platform

import (
	"encoding/base64"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"omnikvm/internal/window"
)

// Self-generated, uniform blue 640x360 video, 8-bit 4:2:0, one IDR and one
// predictive picture. Includes mixed start-code widths and no reordered frames.
var testAccessUnits = map[string][2]string{
	"h264": {"AAAAAWdkAB+ssgFAX/LgIgAAAwACAAADAPEeMGSQAAABaOvDyyLAAAABZYiEBL/+6Mn8yykuZ1CuR5dIp2nHMI9HTDq9Ryj5DaMReURDAAADAAADAAADADAA6AsaXWRAN14AAAMBkgA14S0JqHUFwGoHeKCOoUwgBAAAAwAAAwAAAwAAAwAAAwAFvQ==", "AAAAAUGaOxBD//6qVQAAAwAAAwA6oA=="},
	"hevc": {"AAAAAUABDAH//wFgAAADAJAAAAMAAAMAWpKAkAAAAUIBAQFgAAADAJAAAAMAAAMAWqAFAgFpZZKkkyvAWgIAAAMAAgAAAwB4EAAAAUQBwXK0YkAAAAEoAa9zF69rF+sCAf/lXGg0uQ/qu1FRhHuSW7gDoAzgVIagAAAEdKW9FZAW4K8TgAAAAwAATkCTAzRlAAADAAADAAAZ8IcAAAMAAAMAAAMAAqYAAAMAAAMAAAMAAloLwAAAAwAAAwAAAwAAAwAAAwAAAwAAAwAC5g==", "AAAAAQIB0Al+EMZZiOhmUPsrWCuhSiXgpQgPh+yYdwIShwAuIAABYQAE3A=="},
}

func gameFixture(t *testing.T, codec string, key bool) window.Frame {
	t.Helper()
	index := 1
	if key {
		index = 0
	}
	data, err := base64.StdEncoding.DecodeString(testAccessUnits[codec][index])
	if err != nil {
		t.Fatal(err)
	}
	return window.Frame{StreamInfo: window.StreamInfo{Codec: codec, Keyframe: key, EncWidth: 640, EncHeight: 360},
		Width: 1920, Height: 1080, Revision: 7, Image: data}
}

func TestGameVideoRejectsInvalidPictures(t *testing.T) {
	v := &floatingView{id: 2907, busy: true}
	floatViews.Store(v.id, v)
	defer v.Close()
	for _, codec := range []string{"h264", "hevc"} {
		for _, change := range []func(*window.Frame){
			func(f *window.Frame) { f.Image = f.Image[:3] },
			func(f *window.Frame) { f.Image = []byte{0, 0, 1, 0xff, 1, 2, 3} },
			func(f *window.Frame) { f.EncHeight = 362 },
			func(f *window.Frame) { f.EncWidth = 4098 },
			func(f *window.Frame) { f.Width = 638 },
			func(f *window.Frame) { f.EncWidth = 639 },
			func(f *window.Frame) { f.Keyframe = false },
			func(f *window.Frame) { f.Status = "paused" },
		} {
			first := gameFixture(t, codec, true)
			change(&first)
			v.revision.Store(7)
			if v.PresentVideo(first) || v.revision.Load() != 0 || v.decoder != nil {
				t.Fatalf("accepted invalid %s picture or kept old click target", codec)
			}
		}
		if v.PresentVideo(gameFixture(t, codec, false)) {
			t.Fatal("accepted P picture without reference")
		}
	}
}

func TestGameVideoToolbox(t *testing.T) {
	if testing.Short() {
		t.Skip("native video decoder probe")
	}
	dir := t.TempDir()
	probe := filepath.Join(dir, "probe")
	command := exec.Command("/usr/bin/clang", "-fblocks", "-Wall", "-Werror", "-mmacosx-version-min=12.0",
		"-framework", "AppKit", "-framework", "AVFoundation", "-framework", "CoreMedia",
		"-framework", "Foundation", "-framework", "VideoToolbox", "-framework", "CoreVideo",
		"-framework", "QuartzCore", "testdata/video_darwin.m", "-o", probe)
	if out, err := command.CombinedOutput(); err != nil {
		t.Fatalf("native video test build: %v\n%s", err, out)
	}
	for i, codec := range []string{"h264", "hevc"} {
		t.Run(codec, func(t *testing.T) {
			first, next := gameFixture(t, codec, true), gameFixture(t, codec, false)
			keyFile, deltaFile := filepath.Join(dir, "I"), filepath.Join(dir, "P")
			if err := os.WriteFile(keyFile, first.Image, 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(deltaFile, next.Image, 0600); err != nil {
				t.Fatal(err)
			}
			out, err := exec.Command(probe, codec, keyFile, deltaFile).CombinedOutput()
			var exit *exec.ExitError
			if errors.As(err, &exit) && exit.ExitCode() == 77 {
				t.Skipf("Annex B and CoreMedia metadata passed, hardware unavailable: %s", out)
			}
			if err != nil {
				t.Fatalf("decode: %v\n%s", err, out)
			}
			v := &floatingView{id: uint64(2910 + i), busy: true}
			floatViews.Store(v.id, v)
			defer v.Close()
			for _, f := range []window.Frame{first, next, first, next} {
				if !v.PresentVideo(f) || v.pending == nil || v.pending.sample == nil || v.pending.Revision != 7 ||
					v.pending.Width != 1920 || v.pending.EncWidth != 640 {
					t.Fatal("missing decoded video in render queue")
				}
			}
			v.Present(window.Frame{Status: "paused"})
			if v.pending.sample != nil || v.revision.Load() != 0 || v.decoder != nil || v.PresentVideo(next) {
				t.Fatal("pause did not flush decoded pixels and reference state")
			}
			if !v.PresentVideo(first) {
				t.Fatal("could not resume after pause")
			}
		})
	}
}
