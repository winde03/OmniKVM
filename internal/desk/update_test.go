package desk

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"omnikvm/internal/wire"
)

type updateStub struct {
	latest    string
	downloads atomic.Int32
	stall     bool
	finished  chan struct{}
}

func (s *updateStub) Latest(context.Context, string) (string, error) { return s.latest, nil }
func (s *updateStub) Download(ctx context.Context, v, dir string, notify func(int)) (string, string, error) {
	s.downloads.Add(1)
	notify(61)
	if s.stall {
		<-ctx.Done()
		notify(90)
		close(s.finished)
		return "", "", ctx.Err()
	}
	p := filepath.Join(dir, "verified")
	notify(100)
	return p, "checksum", os.WriteFile(p, []byte("new"), 0600)
}
func withUpdates(t *testing.T, s *updateStub, auto bool, install func(string, string, string) error) *machine {
	m := testMachine(t, "Mac", "darwin", wire.Screen{ID: "display", W: 1280, H: 720})
	m.App.mu.Lock()
	m.updates = newUpdater("0.3.4", auto, s)
	m.updates.install = install
	m.updates.countdown = 0
	m.native.QuitForUpdate = func() { t.Error("unexpected quit") }
	m.App.mu.Unlock()
	return m
}

func TestUpdateManualAndRestore(t *testing.T) {
	source := &updateStub{latest: "0.3.5"}
	var called atomic.Bool
	m := withUpdates(t, source, true, func(path, v, hash string) error {
		data, err := os.ReadFile(path)
		if err != nil || string(data) != "new" || v != "0.3.5" || hash != "checksum" {
			t.Error("unexpected installer input")
		}
		called.Store(true)
		return errors.New("取消安装")
	})
	m.must(t, action{Action: "start", Role: "host"})
	m.must(t, action{Action: "setting", Key: "clip", Value: true})
	m.must(t, action{Action: "update-auto", Value: false})
	m.must(t, action{Action: "update-check"})
	waitFor(t, "manual check", func() bool { return m.snapshot().Update.Phase == "available" })
	if source.downloads.Load() != 0 || called.Load() {
		t.Fatal("manual check started an install")
	}
	m.must(t, action{Action: "update-install"})
	waitFor(t, "failed install", func() bool { return m.snapshot().Update.Phase == "error" })
	st := m.snapshot()
	config, err := readConfig(m.dir)
	if err != nil || !config.DisableUpdates || !config.Settings.Clip || config.Paused || !called.Load() || !st.Running || st.Role != "host" || st.Update.Message != "取消安装" {
		t.Fatal("lost preferences or did not resume", st.Update, err)
	}
}

func TestUpdateCancelTransfer(t *testing.T) {
	src := &updateStub{latest: "0.3.5", stall: true, finished: make(chan struct{})}
	m := withUpdates(t, src, true, func(string, string, string) error { t.Error("cancelled download installed"); return nil })
	m.must(t, action{Action: "update-check"})
	waitFor(t, "downloading", func() bool { return m.snapshot().Update.Progress == 61 })
	if m.act(action{Action: "update-install"}) == nil {
		t.Fatal("overlapping jobs allowed")
	}
	m.must(t, action{Action: "update-cancel"})
	select {
	case <-src.finished:
	case <-time.After(time.Second):
		t.Fatal("request did not cancel")
	}
	if st := m.snapshot().Update; st.Phase != "available" || st.Progress != 0 || !st.Auto || src.downloads.Load() != 1 {
		t.Fatal("stale progress", st)
	}
}

func TestUpdateBusyResetsCountdown(t *testing.T) {
	a := &App{updates: newUpdater("0.3.4", true, nil)}
	now := time.Now()
	var deadline time.Time
	check := func(d time.Duration, want string) {
		t.Helper()
		if a.updateReadyLocked(&deadline, now.Add(d)) || !strings.Contains(a.updates.status.Message, want) {
			t.Fatal(want, a.updates.status.Message)
		}
	}
	check(0, "10 秒")
	a.transfers = 1
	check(9*time.Second, "文件")
	a.transfers = 0
	check(10*time.Second, "10 秒")
	a.windows.sessions = map[int64]*windowSession{1: {}}
	check(19*time.Second, "浮窗")
	a.windows.sessions = nil
	a.router.active = "win"
	check(29*time.Second, "键鼠")
	a.router.active = ""
	a.inputOpen = true
	check(45*time.Second, "键鼠")
	a.inputOpen = false
	check(60*time.Second, "10 秒")
	if !a.updateReadyLocked(&deadline, now.Add(70*time.Second)) {
		t.Fatal("idle countdown did not complete")
	}
}

func TestUpdateAutoWaitAndQuit(t *testing.T) {
	src := &updateStub{latest: "0.3.5"}
	installing, finish, quit := make(chan struct{}), make(chan struct{}), make(chan struct{})
	m := withUpdates(t, src, false, func(string, string, string) error {
		close(installing)
		<-finish
		return nil
	})
	m.native.QuitForUpdate = func() { close(quit) }
	m.must(t, action{Action: "start", Role: "host"})
	if !m.beginTransfer() {
		t.Fatal("did not start transfer")
	}
	m.must(t, action{Action: "update-auto", Value: true})
	waitFor(t, "busy", func() bool { return strings.Contains(m.snapshot().Update.Message, "文件") })
	if !m.snapshot().Running {
		t.Fatal("transfer interrupted")
	}
	m.endTransfer()
	select {
	case <-installing:
	case <-time.After(2 * time.Second):
		t.Fatal("did not install")
	}
	if m.beginTransfer() || m.snapshot().Update.Phase != "installing" {
		close(finish)
		t.Fatal("new transfer admitted")
	}
	done := make(chan struct{})
	go func() { m.Close(); close(done) }()
	<-m.quit
	select {
	case <-done:
		close(finish)
		t.Fatal("quit during swap")
	case <-time.After(20 * time.Millisecond):
	}
	close(finish)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("shutdown stuck")
	}
	select {
	case <-quit:
	case <-time.After(2 * time.Second):
		t.Fatal("did not request restart")
	}
}

func TestUpdateDisableDuringWaiting(t *testing.T) {
	m := withUpdates(t, &updateStub{latest: "0.3.5"}, true, func(string, string, string) error { t.Error("cancel ignored"); return nil })
	m.must(t, action{Action: "start", Role: "host"})
	if !m.beginTransfer() {
		t.Fatal("did not start transfer")
	}
	m.must(t, action{Action: "update-check"})
	waitFor(t, "waiting", func() bool { return m.snapshot().Update.Phase == "waiting" })
	m.must(t, action{Action: "update-auto", Value: false})
	m.endTransfer()
	if s := m.snapshot(); !s.Running || s.Update.Auto || s.Update.Phase != "available" {
		t.Fatal(s.Update)
	}
}
