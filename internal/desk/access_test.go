package desk

import (
	"sync/atomic"
	"testing"

	"omnikvm/internal/wire"
)

// The fake input service can be granted, revoked, locked and recovered without
// calling any privacy APIs, changing the user's settings or observing input.
func TestInputRecheckAndRecovery(t *testing.T) {
	screen := wire.Screen{ID: "main", W: 1600, H: 900}
	host := testMachine(t, "Studio", "darwin", screen)
	pc := testMachine(t, "PC", "windows", screen)
	var current atomic.Value
	current.Store(wire.InputAccessibility)
	var requests []bool
	host.ops.Lock()
	host.native.InputStatus = func(capture bool) wire.InputStatus {
		if !capture {
			t.Error("host checked as a receiver")
		}
		return current.Load().(wire.InputStatus)
	}
	host.native.Request = func(reveal bool) { requests = append(requests, reveal) }
	host.ops.Unlock()
	if err := host.act(action{Action: "access"}); err == nil {
		t.Fatal("opened a permission panel before role choice")
	}
	host.must(t, action{Action: "start", Role: "host"})
	join(t, host, pc)
	check := func(status wire.InputStatus, retry bool) {
		t.Helper()
		current.Store(status)
		host.must(t, action{Action: "recheck"})
		s := host.snapshot()
		ready := status == wire.InputReady
		if s.InputStatus != status || s.Ready != ready || host.enabled.Load() != (ready || retry) ||
			len(s.DeskDevices) != 2 || s.DeskDevices[0].Ready != ready {
			t.Fatalf("wrong local state for %s, ready=%v, enabled=%v", status, s.Ready, host.enabled.Load())
		}
		waitFor(t, "receiver got host readiness", func() bool {
			r := pc.snapshot()
			return len(r.Peers) == 1 && r.Peers[0].Status == "online" && r.Peers[0].Ready == ready &&
				r.InputStatus == wire.InputReady && len(r.DeskDevices) == 2 && r.DeskDevices[0].Ready == ready &&
				pc.idle.Load() == ready
		})
	}
	check(wire.InputAccessibility, false)
	host.must(t, action{Action: "access"})
	host.must(t, action{Action: "reveal"})
	if len(requests) != 2 || requests[0] || !requests[1] {
		t.Fatalf("wrong settings or Finder action: %v", requests)
	}
	// A stale click after a grant should only recheck, never prompt again.
	current.Store(wire.InputReady)
	host.must(t, action{Action: "access"})
	if !host.snapshot().Ready {
		t.Fatal("grant not observed immediately")
	}
	check(wire.InputReady, false)
	check(wire.InputSession, false)
	host.must(t, action{Action: "access"})
	check(wire.InputCapture, true)
	host.must(t, action{Action: "access"})
	edge := wire.Event{Kind: "move", X: 1599, Y: 450, DX: 1}
	if host.Capture(edge) {
		t.Fatal("tap failure allowed routing")
	}
	check(wire.InputReady, false)
	if !host.Capture(edge) {
		t.Fatal("restored tap did not allow routing")
	}
	waitFor(t, "control after recovery", func() bool { return pc.last("move") })
	current.Store(wire.InputAccessibility)
	host.refresh()
	waitFor(t, "return after revocation", func() bool {
		return pc.last("release") && !host.remote.Load() && !host.enabled.Load() && !pc.idle.Load()
	})
	if len(requests) != 2 {
		t.Fatal("a recheck, lock or capture failure prompted for permission")
	}
}
