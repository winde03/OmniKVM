package link

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"testing"
	"time"

	"omnikvm/internal/wire"
)

func TestWindowStream(t *testing.T) {
	windows, files := make(chan net.Conn, 1), make(chan net.Conn, 1)
	control := make(chan wire.Message, 1)
	host := start(t, t.TempDir(), "host", Hooks{
		Window: func(_ string, c net.Conn) { windows <- c },
		Bulk:   func(_ string, c net.Conn) { files <- c },
	})
	client := startOnOS(t, t.TempDir(), "client", "windows", Hooks{
		Receive: func(_ string, m wire.Message) { control <- m },
	})
	pair(t, host, client)
	src, err := client.DialWindow(host.id)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	waitFor(t, func() bool { return len(windows) > 0 })
	view := <-windows
	defer view.Close()
	f, err := client.DialBulk(host.id)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	waitFor(t, func() bool { return len(files) > 0 })
	dst := <-files
	defer dst.Close()

	// The in-process fallback uses unbuffered net.Pipe connections.
	send := func(from, to net.Conn, data []byte) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		from.SetWriteDeadline(deadline)
		to.SetReadDeadline(deadline)
		sent := make(chan error, 1)
		go func() { _, err := from.Write(data); sent <- err }()
		got := make([]byte, len(data))
		if _, err := io.ReadFull(to, got); err != nil || !bytes.Equal(got, data) {
			t.Fatal("misrouted or damaged data", err)
		}
		if err := <-sent; err != nil {
			t.Fatal(err)
		}
	}
	send(src, view, bytes.Repeat([]byte{42}, 100000))
	send(view, src, []byte("回复 👋"))
	send(f, dst, []byte("file contents"))
	m := wire.Message{Type: "input", Event: wire.Event{Kind: "move", X: 123}}
	if !host.Send(client.id, m) {
		t.Fatal("KVM send failed")
	}
	waitFor(t, func() bool { return len(control) > 0 })
	if <-control != m {
		t.Fatal("KVM control traffic affected by window stream")
	}
	client.Stop()
	for _, conn := range []net.Conn{src, view} {
		conn.SetReadDeadline(time.Now().Add(time.Second))
		if _, err := conn.Read(make([]byte, 1)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatal("window stream survived disconnect", err)
		}
	}
}

func TestWindowSessionIsolation(t *testing.T) {
	// Check the receiving side independently of DialWindow's local checks.
	unexpected := func(_ string, c net.Conn) {
		c.Close()
		t.Error("unexpected stream")
	}
	h := Hooks{Window: unexpected, Bulk: unexpected}
	host := start(t, t.TempDir(), "host", h)
	dir := t.TempDir()
	client := startOnOS(t, dir, "client", "windows", h)
	pair(t, host, client)
	helloRejected := func(from, to *Node, req hello) {
		t.Helper()
		conn, err := from.dial(context.Background(), to.Addr(), to.id)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.NetConn().Close()
		if err := writeFrame(conn, req); err != nil {
			t.Fatal(err)
		}
		var ack string
		if err := readFrame(conn, &ack, 128); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("%s handshake did not refuse stream: %v", req.Kind, err)
		}
	}
	client.mu.RLock()
	s := client.r.sessions[host.id]
	client.mu.RUnlock()
	if _, err := host.DialWindow(client.id); err == nil {
		t.Fatal("host could initiate window capture")
	}
	helloRejected(host, client, hello{Kind: "window", Binding: s.windowBinding})
	helloRejected(client, host, hello{Kind: "window", Binding: s.bulkBinding})
	helloRejected(client, host, hello{Kind: "bulk", Binding: s.windowBinding})

	client.Stop()
	waitFor(t, func() bool { return find(host, client.id).Status == "offline" })
	next := startOnOS(t, dir, "client", "windows", h)
	waitFor(t, func() bool { return find(next, host.id).Status == "online" && find(host, next.id).Status == "online" })
	helloRejected(next, host, hello{Kind: "window", Binding: s.windowBinding})
}

func TestWindowRequiresCompatiblePeer(t *testing.T) {
	host := start(t, t.TempDir(), "host", Hooks{Bulk: func(_ string, conn net.Conn) {
		conn.Close()
		t.Error("fell back to file transport")
	}})
	client := startOnOS(t, t.TempDir(), "client", "windows", Hooks{})
	pair(t, host, client)
	if _, err := client.DialWindow(host.id); err == nil {
		t.Fatal("host without viewer accepted stream")
	}
	mac := start(t, t.TempDir(), "client", Hooks{})
	viewer := start(t, t.TempDir(), "host", Hooks{Window: func(_ string, conn net.Conn) { conn.Close() }})
	pair(t, viewer, mac)
	if _, err := mac.DialWindow(viewer.id); err == nil {
		t.Fatal("Mac client started Windows share")
	}
}
