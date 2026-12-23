package link

import (
	"bytes"
	"context"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"omnikvm/internal/wire"
)

func start(t *testing.T, dir, role string, h Hooks) *Node {
	t.Helper()
	return startOnOS(t, dir, role, "darwin", h)
}

func startOnOS(t *testing.T, dir, role, platform string, h Hooks) *Node {
	t.Helper()
	n, err := NewLoopback(dir, wire.Device{Name: role, OS: platform, Screens: []wire.Screen{{ID: "main", W: 1920, H: 1080}}}, h)
	if err != nil {
		t.Fatal(err)
	}
	if err = n.Start(role); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(n.Stop)
	return n
}

func waitFor(t *testing.T, check func() bool) {
	t.Helper()
	end := time.Now().Add(4 * time.Second)
	for time.Now().Before(end) {
		if check() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("timed out waiting for peer")
}

func find(n *Node, id string) Peer {
	for _, p := range n.Snapshot() {
		if p.ID == id {
			return p
		}
	}
	return Peer{}
}

func pair(t *testing.T, h, c *Node) {
	t.Helper()
	if err := c.Connect(h.Addr()); err != nil {
		t.Fatal(err)
	}
	a, b := find(h, c.id), find(c, h.id)
	if a.Status != "pending" || b.Status != "pending" || len(a.Code) != 8 || a.Code != b.Code {
		t.Fatalf("pairing codes disagree: %+v vs %+v", a, b)
	}
	if h.Send(c.id, wire.Message{Type: "input"}) {
		t.Fatal("unapproved input")
	}
	if err := h.ApproveCode(c.id, "old-code"); err == nil {
		t.Fatal("stale code accepted")
	}
	if err := h.ApproveCode(c.id, a.Code); err != nil {
		t.Fatal(err)
	}
	if !find(h, c.id).Approved || find(c, h.id).Approved {
		t.Fatal("local confirmation incorrectly shown on other side")
	}
	if _, err := c.DialBulk(h.id); err == nil {
		t.Fatal("bulk before consent")
	}
	if _, err := c.DialWindow(h.id); err == nil {
		t.Fatal("window before consent")
	}
	if err := c.Approve(h.id); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return find(h, c.id).Status == "online" && find(c, h.id).Status == "online" })
}

func TestThreeNodes(t *testing.T) {
	status := make(chan string, 4)
	var host *Node
	host = start(t, t.TempDir(), "host", Hooks{
		Online: func(d wire.Device) {
			if !host.Send(d.ID, wire.Message{Type: "status", Size: 3}) {
				t.Error("online did not allow send")
			}
		},
		Receive: func(id string, m wire.Message) {
			if m.Type == "clip" {
				status <- m.Text
			}
		},
	})
	receive := make(chan wire.Message, 128)
	client := start(t, t.TempDir(), "client", Hooks{Receive: func(id string, m wire.Message) { receive <- m }})
	third := start(t, t.TempDir(), "client", Hooks{})
	pair(t, host, client)
	pair(t, host, third)
	if len(host.Snapshot()) != 2 {
		t.Fatal("missing second client")
	}
	waitFor(t, func() bool { return len(receive) > 0 })
	if m := <-receive; m.Size != 3 || m.Type != "status" {
		t.Fatal(m)
	}
	for i := range 100 {
		if !host.Send(client.id, wire.Message{Type: "input", Event: wire.Event{Kind: "move", X: i, Y: -256}}) {
			t.Fatal("send")
		}
	}
	waitFor(t, func() bool { return len(receive) == 100 })
	for i := range 100 {
		if m := <-receive; m.Event.X != i || m.Event.Y != -256 || m.Type != "input" {
			t.Fatal("out of order", m)
		}
	}
	if !client.Send(host.id, wire.Message{Type: "clip", Text: "测试💻"}) {
		t.Fatal("clipboard")
	}
	waitFor(t, func() bool { return len(status) > 0 })
	if <-status != "测试💻" {
		t.Fatal("clipboard contents changed")
	}
	waitFor(t, func() bool { return find(host, client.id).RTT > 0 })
	client.UpdateScreens([]wire.Screen{{ID: "secondary", W: 1080, H: 1920, Rotation: 90}})
	waitFor(t, func() bool { return find(host, client.id).Screens[0].Rotation == 90 && len(receive) > 0 })
	if m := <-receive; m.Type != "status" {
		t.Fatal("screen update hook missing")
	}
	if err := host.Forget(client.id); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return find(client, host.id).Status == "offline" })
	if find(host, client.id).Status != "" || find(host, third.id).Status != "online" {
		t.Fatal("forget changed wrong peer")
	}
}

func TestPinReconnectAndBulk(t *testing.T) {
	streams := make(chan net.Conn, 4)
	h := Hooks{Bulk: func(id string, c net.Conn) { streams <- c }}
	dir := t.TempDir()
	host := start(t, t.TempDir(), "host", h)
	client := start(t, dir, "client", h)
	pair(t, host, client)
	for _, nodes := range [][2]*Node{{host, client}, {client, host}} {
		c, err := nodes[0].DialBulk(nodes[1].id)
		if err != nil {
			t.Fatal(err)
		}
		waitFor(t, func() bool { return len(streams) > 0 })
		conn := <-streams
		_ = conn.SetReadDeadline(time.Now().Add(time.Second))
		payload := bytes.Repeat([]byte{42}, 8192)
		sent := make(chan error, 1)
		go func() { _, err := c.Write(payload); sent <- err }()
		buf := make([]byte, len(payload))
		if _, err = io.ReadFull(conn, buf); err != nil || !bytes.Equal(buf, payload) {
			t.Fatal("file transfer", err)
		}
		if err := <-sent; err != nil {
			t.Fatal(err)
		}
		c.Close()
		conn.Close()
	}
	c, err := host.DialBulk(client.id)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	waitFor(t, func() bool { return len(streams) > 0 })
	other := <-streams
	defer other.Close()
	client.Stop()
	if _, err := other.Read(make([]byte, 1)); err == nil {
		t.Fatal("incoming stream survived disconnect")
	}
	waitFor(t, func() bool { return find(host, client.id).Status == "offline" })
	_ = c.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := c.Read(make([]byte, 1)); err == nil {
		t.Fatal("outgoing stream survived disconnect")
	}
	reload := start(t, dir, "client", h)
	if reload.id != client.id {
		t.Fatal("identity changed")
	}
	waitFor(t, func() bool {
		return find(host, client.id).Status == "online" && find(reload, host.id).Status == "online"
	})
}

func TestRejectWrongHostAndPublicAddresses(t *testing.T) {
	host := start(t, t.TempDir(), "host", Hooks{})
	client := start(t, t.TempDir(), "client", Hooks{})
	wrong := start(t, t.TempDir(), "host", Hooks{})
	pair(t, host, client)
	if c, err := client.dial(context.Background(), wrong.Addr(), host.id); err == nil {
		c.Close()
		t.Fatal("accepted substitute identity")
	}
	n := &Node{}
	for _, ip := range []string{"127.0.0.1", "localhost", "8.8.8.8", "invalid", "10.0.0.1:80", "::1"} {
		if _, err := n.dialAddr(ip); err == nil {
			t.Fatal(ip)
		}
	}
	if addr, err := n.dialAddr("192.168.1.73"); err != nil || addr != "192.168.1.73:46832" {
		t.Fatal(addr, err)
	}
}

func TestBoundsAndOverload(t *testing.T) {
	if readFrame(bytes.NewReader([]byte{255, 255, 255, 255}), &packet{}, maxFrame) == nil {
		t.Fatal("oversized frame")
	}
	if validMessage(wire.Message{Type: "clip", Text: strings.Repeat("x", maxText+1)}) {
		t.Fatal("oversized message")
	}
	if validScreens([]wire.Screen{{ID: "test", W: -1, H: 10}}) {
		t.Fatal("invalid display")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := session{ctx: ctx, cancel: cancel, out: make(chan packet, 1)}
	if !s.enqueue(packet{}) || s.enqueue(packet{}) || ctx.Err() == nil {
		t.Fatal("queue overflow did not force disconnect")
	}
}

func TestCancelDuringConfirmation(t *testing.T) {
	h := start(t, t.TempDir(), "host", Hooks{})
	c := start(t, t.TempDir(), "client", Hooks{})
	if err := c.Connect(h.Addr()); err != nil {
		t.Fatal(err)
	}
	if err := c.Approve(h.id); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	if err := c.Forget(h.id); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return len(h.Snapshot()) == 0 && len(c.Snapshot()) == 0 })
	if h.Send(c.id, wire.Message{Type: "input"}) {
		t.Fatal("cancelled peer still online")
	}
}

func TestControlWhileBulkBlocked(t *testing.T) {
	streams := make(chan net.Conn, 1)
	h := start(t, t.TempDir(), "host", Hooks{})
	got := make(chan wire.Message, 1)
	c := start(t, t.TempDir(), "client", Hooks{Bulk: func(_ string, s net.Conn) { streams <- s }, Receive: func(_ string, m wire.Message) { got <- m }})
	pair(t, h, c)
	b, err := h.DialBulk(c.id)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	waitFor(t, func() bool { return len(streams) > 0 })
	s := <-streams
	defer s.Close()
	m := wire.Message{Type: "input", Event: wire.Event{Kind: "key", Code: 42, Down: true}}
	if !h.Send(c.id, m) {
		t.Fatal("control channel stalled")
	}
	select {
	case v := <-got:
		if v != m {
			t.Fatal(v)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("missed input while bulk open")
	}
}

func TestReconnectAfterHostReturns(t *testing.T) {
	hostDir, clientDir := t.TempDir(), t.TempDir()
	h := start(t, hostDir, "host", Hooks{})
	c := start(t, clientDir, "client", Hooks{})
	pair(t, h, c)
	c.Stop()
	h.Stop()

	// Reopen in reverse order. The pin is available immediately, but a
	// saved connection must not be presented as a live session.
	client := start(t, clientDir, "client", Hooks{})
	if p := find(client, h.id); !p.Paired || (p.Status != "offline" && p.Status != "connecting") || p.Code != "" {
		t.Fatalf("incorrect peer during automatic reconnect: %+v", p)
	}
	host := start(t, hostDir, "host", Hooks{})
	// A loopback host gets an ephemeral port every time. Supply the new
	// address exactly as discovery would, keeping the original identity.
	newAddr := host.Addr()
	client.mu.Lock()
	client.r.nearby[host.id] = seenPeer{Peer: Peer{Device: host.Local(), Address: newAddr, Status: "nearby"}, at: time.Now()}
	client.mu.Unlock()
	waitFor(t, func() bool {
		pc, ph := find(client, host.id), find(host, client.id)
		return pc.Paired && ph.Paired && pc.Status == "online" && ph.Status == "online" && pc.Address == newAddr
	})

	// The following startup must use the refreshed address without discovery.
	client.Stop()
	waitFor(t, func() bool { return find(host, client.id).Status == "offline" })
	again := start(t, clientDir, "client", Hooks{})
	waitFor(t, func() bool {
		p := find(again, host.id)
		return p.Status == "online" && p.Address == newAddr
	})
}
