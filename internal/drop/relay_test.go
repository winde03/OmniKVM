package drop

import (
	"bytes"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

var (
	hubID   = strings.Repeat("a", 64)
	leftID  = strings.Repeat("b", 64)
	rightID = strings.Repeat("c", 64)
)

// Simulate three authenticated peers. The two clients cannot create a
// connection to one another, so a successful delivery proves host routing.
func relayNetwork(t *testing.T) (map[string]*Relay, map[string]*Manager) {
	t.Helper()
	nodes := map[string]*Relay{}
	stores := map[string]*Manager{}
	for _, id := range []string{hubID, leftID, rightID} {
		r := &Relay{LocalID: id, IsHost: func() bool { return id == hubID }}
		r.Route = func(dest string) (string, bool) {
			if nodes[dest] == nil || id == dest {
				return "", false
			}
			if id == hubID {
				return dest, true
			}
			return hubID, true
		}
		r.Dial = func(dest string) (net.Conn, error) {
			if dest == id || nodes[dest] == nil || (id != hubID && dest != hubID) {
				return nil, errRoute
			}
			a, b := net.Pipe()
			go nodes[dest].Bulk(id, b)
			return a, nil
		}
		m := New(filepath.Join(t.TempDir(), "drop"), r.DialBulk)
		r.Receive = m.Bulk
		nodes[id], stores[id] = r, m
		t.Cleanup(m.Stop)
	}
	return nodes, stores
}

func TestRelayRecipientAndBytes(t *testing.T) {
	_, stores := relayNetwork(t)
	payload := bytes.Repeat([]byte("relay 文件"), 1<<17)
	for _, p := range [][2]string{{leftID, rightID}, {rightID, leftID}, {hubID, rightID}, {leftID, hubID}} {
		from, to := p[0], p[1]
		name := from[:1] + "-" + to[:1] + ".bin"
		ch := make(chan error, 1)
		go func() { ch <- stores[from].Send(t.Context(), to, name, int64(len(payload)), bytes.NewReader(payload)) }()
		offer := waitFor(t, stores[to], name, "pending")
		if offer.Peer != from {
			t.Fatalf("sender attribution %+v", offer)
		}
		if err := stores[to].Accept(offer.ID); err != nil {
			t.Fatal(err)
		}
		if err := result(t, ch); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(filepath.Join(stores[to].dir, name))
		if err != nil || !bytes.Equal(got, payload) {
			t.Fatal("wrong data", err)
		}
		if from != hubID && to != hubID {
			if len(stores[hubID].List()) != 0 {
				t.Fatal("host processed a forwarded file locally")
			}
			if _, err := os.Stat(stores[hubID].dir); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("unexpected relay storage", err)
			}
		}
	}
}

func TestRelayCancel(t *testing.T) {
	for _, cancelSender := range []bool{true, false} {
		_, stores := relayNetwork(t)
		a, b := stores[leftID], stores[rightID]
		ch := make(chan error, 1)
		go func() { ch <- a.Send(t.Context(), rightID, "cancel", MaxSize, strings.NewReader("")) }()
		v := waitFor(t, b, "cancel", "pending")
		if cancelSender {
			_ = a.Cancel(a.List()[0].ID)
		} else {
			_ = b.Cancel(v.ID)
		}
		if err := result(t, ch); err == nil {
			t.Fatal("cancel reported success")
		}
		waitFor(t, b, "cancel", "cancelled")
	}
}

func TestRelayRejectsSpoofAndLoops(t *testing.T) {
	n, _ := relayNetwork(t)
	unknown := strings.Repeat("d", 64)
	for _, test := range []struct {
		source, via, target string
		kind                byte
	}{
		{leftID, hubID, rightID, fromClient},  // client claiming another's ID
		{leftID, hubID, leftID, toDevice},     // reflect to sender
		{leftID, hubID, unknown, toDevice},    // offline
		{hubID, leftID, rightID, toDevice},    // third hop
		{hubID, rightID, unknown, fromClient}, // unlisted sender
		{hubID, leftID, leftID, fromClient},   // self
		{hubID, rightID, hubID, fromClient},   // fabricated relay
		{leftID, hubID, rightID, 0xff},        // unknown command
	} {
		if c, err := n[test.source].open(test.via, test.kind, test.target); err == nil {
			c.Close()
			t.Fatalf("accepted bad route %+v", test)
		}
	}
	for _, id := range []string{leftID, "", unknown, strings.Repeat("z", 64)} {
		if c, err := n[leftID].DialBulk(id); err == nil {
			c.Close()
			t.Fatal("accepted", id)
		}
	}
}

// Advance a virtual clock. The receiver can wait two minutes to consent;
// the return path can then be silent for a long, continuously active upload.
func TestRelayDeadlines(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, l := net.Pipe()
		r, b := net.Pipe()
		defer a.Close()
		defer b.Close()
		go bridge(l, r)
		check := func(sender, receiver net.Conn) {
			t.Helper()
			go sender.Write([]byte{1})
			var v [1]byte
			if _, err := io.ReadFull(receiver, v[:]); err != nil || v[0] != 1 {
				t.Fatal("premature timeout", err)
			}
		}
		check(a, b)
		time.Sleep(offerTimeout)
		check(b, a)
		for range 20 {
			time.Sleep(idleTimeout / 2)
			check(a, b)
		}
		check(b, a)
		time.Sleep(offerTimeout + idleTimeout + time.Second)
		if _, err := a.Read(make([]byte, 1)); err == nil {
			t.Fatal("idle relay stayed open")
		}
	})
}
