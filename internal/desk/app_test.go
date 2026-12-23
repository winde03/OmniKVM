package desk

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"omnikvm/internal/layout"
	"omnikvm/internal/wire"
)

type machine struct {
	*App
	enabled, remote, ready, idle atomic.Bool
	idleChanges                  atomic.Int32
	mu                           sync.Mutex
	events                       []wire.Event
	value                        string
	epoch                        uint64
	polls, reads                 int
}

func (m *machine) copyText(s string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.value = s
	m.epoch++
	return true
}
func (m *machine) readText() (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.reads++
	return m.value, m.value != ""
}
func (m *machine) pasted(s string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.value == s
}
func (m *machine) polled() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.polls > 0
}
func (m *machine) last(kind string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.events) > 0 && m.events[len(m.events)-1].Kind == kind
}

func testMachine(t *testing.T, name, osname string, screens ...wire.Screen) *machine {
	t.Helper()
	m := &machine{value: "preexisting " + name, epoch: 1}
	m.ready.Store(true)
	dir := t.TempDir()
	var err error
	m.App, err = newApp(dir, filepath.Join(dir, "inbox"), wire.Device{Name: name, OS: osname}, Native{
		Screens: func() []wire.Screen { return screens },
		InputStatus: func(bool) wire.InputStatus {
			if m.ready.Load() {
				return wire.InputReady
			}
			return wire.InputSession
		},
		Enable:     m.enabled.Store,
		IdleCursor: func(idle bool) { m.idle.Store(idle); m.idleChanges.Add(1) },
		Inject:     func(e wire.Event) { m.mu.Lock(); m.events = append(m.events, e); m.mu.Unlock() },
		Remote:     func(on bool, x, y int) { m.remote.Store(on) },
		ReadText:   m.readText, WriteText: m.copyText,
		ClipboardVersion: func() uint64 { m.mu.Lock(); defer m.mu.Unlock(); m.polls++; return m.epoch },
	}, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	return m
}
func waitFor(t *testing.T, reason string, f func() bool) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for !f() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out: %s", reason)
		}
		time.Sleep(4 * time.Millisecond)
	}
}
func (m *machine) must(t *testing.T, v action) {
	t.Helper()
	if err := m.act(v); err != nil {
		t.Fatalf("%s: %v", v.Action, err)
	}
}

func join(t *testing.T, host, client *machine) {
	t.Helper()
	client.must(t, action{Action: "start", Role: "client"})
	client.must(t, action{Action: "connect", Address: host.node.Addr()})
	pending := client.snapshot().Peers[0]
	if pending.Status != "pending" || len(pending.Code) != 8 {
		t.Fatal("missing pairing consent")
	}
	host.must(t, action{Action: "approve", ID: client.local.ID, Code: pending.Code})
	if host.node.Send(client.local.ID, wire.Message{Type: "input"}) {
		t.Fatal("one-sided approval")
	}
	client.must(t, action{Action: "approve", ID: host.local.ID, Code: pending.Code})
	waitFor(t, "mutual status", func() bool {
		for _, p := range host.snapshot().Peers {
			if p.ID == client.local.ID && p.Status == "online" && p.Ready {
				return true
			}
		}
		return false
	})
}

func TestFiveScreens(t *testing.T) {
	h := testMachine(t, "Studio", "darwin",
		wire.Screen{ID: "left", X: -1440, Y: -420, W: 1440, H: 2560, Rotation: 90},
		wire.Screen{ID: "main", W: 2560, H: 1440},
		wire.Screen{ID: "right", X: 2560, W: 2560, H: 1440})
	w := testMachine(t, "PC", "windows", wire.Screen{ID: "PC1", W: 1920, H: 1080})
	b := testMachine(t, "Book", "darwin", wire.Screen{ID: "book", W: 1440, H: 900})
	if w.act(action{Action: "start", Role: "unknown"}) == nil {
		t.Fatal("invalid role accepted")
	}
	h.must(t, action{Action: "start", Role: "host"})
	if h.enabled.Load() {
		t.Fatal("capture enabled without receiver")
	}
	join(t, h, w)
	join(t, h, b)
	if len(h.snapshot().Tiles) != 5 || !h.enabled.Load() {
		t.Fatal("expected 5 displays")
	}
	if h.Capture(wire.Event{Kind: "move", X: 2559, Y: 600, DX: 5}) {
		t.Fatal("stole native monitor change")
	}
	outward := wire.Event{Kind: "move", X: 5119, Y: 600, DX: 5}
	if !h.Capture(outward) || !h.remote.Load() {
		t.Fatal("didn't cross right")
	}
	for _, e := range []wire.Event{
		{Kind: "key", Code: 55, Down: true},
		{Kind: "key", Code: 8, Down: true}, {Kind: "key", Code: 8}, {Kind: "key", Code: 55},
		{Kind: "button", Down: true}, {Kind: "move", DX: 15, DY: 2}, {Kind: "button"}, {Kind: "wheel", DY: 6},
	} {
		if !h.Capture(e) {
			t.Fatalf("leaked local %+v", e)
		}
	}
	if !h.Capture(wire.Event{Kind: "move", DX: -20}) || h.remote.Load() {
		t.Fatal("didn't return left")
	}
	waitFor(t, "Windows release", func() bool { return w.last("release") })
	w.mu.Lock()
	events := append([]wire.Event{}, w.events...)
	w.mu.Unlock()
	if len(events) != 10 || events[0].X != 0 || events[0].Y != 420 || !events[1].Map || events[6].X != 15 {
		t.Fatalf("bad Windows interaction %+v", events)
	}
	if !h.Capture(wire.Event{Kind: "move", X: 1000, Y: 1439, DY: 1}) || h.snapshot().Active != b.local.ID {
		t.Fatal("didn't cross down")
	}
	if !h.Capture(wire.Event{Kind: "emergency"}) || h.remote.Load() {
		t.Fatal("no emergency reset")
	}
	waitFor(t, "MacBook release", func() bool { return b.last("release") })
	for _, m := range []*machine{h, b, w} {
		m.must(t, action{Action: "setting", Key: "clip", Value: true})
	}
	waitFor(t, "baseline", func() bool { return w.polled() && b.polled() && h.polled() })
	if !b.pasted("preexisting Book") || !h.pasted("preexisting Studio") {
		t.Fatal("preexisting clipboard sent")
	}
	w.copyText("中文✅\nHello")
	waitFor(t, "relay copy", func() bool { return h.pasted("中文✅\nHello") && b.pasted("中文✅\nHello") })
	b.must(t, action{Action: "setting", Key: "clip", Value: false})
	waitFor(t, "remote opt-out", func() bool {
		for _, p := range h.snapshot().Peers {
			if p.ID == b.local.ID {
				return !p.Clip
			}
		}
		return false
	})
	h.copyText("only to PC")
	waitFor(t, "local copy", func() bool { return w.pasted("only to PC") })
	if !b.pasted("中文✅\nHello") {
		t.Fatal("ignored opt-out")
	}

	// Exercise a real HTTP handler, TLS file channel and independent key path.
	data := bytes.Repeat([]byte{0, 47, 22, 250, 34, 1, 3, 8}, 1<<20)
	result := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		result <- h.httpCall("POST", "/api/send?peer="+w.local.ID+"&name=测试.bin", "secret", bytes.NewReader(data))
	}()
	waitFor(t, "offer", func() bool { list := w.drops.List(); return len(list) == 1 && list[0].Status == "pending" })
	waitFor(t, "emergency debounce", func() bool { return h.Capture(outward) })
	h.Capture(wire.Event{Kind: "key", Code: 11, Down: true})
	waitFor(t, "input while transferring", func() bool { return w.last("key") })
	w.must(t, action{Action: "accept", ID: w.drops.List()[0].ID})
	select {
	case rr := <-result:
		if rr.Code != 200 {
			t.Fatalf("transfer %s", rr.Body.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("transfer stalled")
	}
	got, err := os.ReadFile(filepath.Join(w.folder, "测试.bin"))
	if err != nil || sha256.Sum256(got) != sha256.Sum256(data) {
		t.Fatal("file did not arrive intact", err)
	}
	w.must(t, action{Action: "stop"})
	waitFor(t, "disconnect reset", func() bool { return !h.remote.Load() && w.last("release") })
	b.ready.Store(false)
	b.refresh()
	waitFor(t, "capture disabled when last Mac loses permission", func() bool { return !h.enabled.Load() })
	b.ready.Store(true)
	b.refresh()
	waitFor(t, "capture restored", func() bool { return h.enabled.Load() })
	h.must(t, action{Action: "place", Device: b.local.ID, Screen: "book", Placement: layout.Placement{X: 1300, Y: 1440, Rotation: 90, Scale: 125}})
	p, err := readConfig(h.dir)
	if err != nil || p.Positions[b.local.ID+"/book"].Rotation != 90 {
		t.Fatal("position not persisted", err)
	}
	h.must(t, action{Action: "reset"})
	if len(h.prefs.Positions) != 0 {
		t.Fatal("reset not saved")
	}
	h.must(t, action{Action: "stop"})
	if h.enabled.Load() {
		t.Fatal("tap active after stop")
	}
}

func (m *machine) httpCall(method, path, secret string, body io.Reader) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "http://127.0.0.1:8080"+path, body)
	req.Header.Set("Authorization", "Bearer "+secret)
	rec := httptest.NewRecorder()
	m.handler(fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("ok")}}, "127.0.0.1:8080", "secret").ServeHTTP(rec, req)
	return rec
}

func TestPanelAuthorization(t *testing.T) {
	h := testMachine(t, "Mac", "darwin", wire.Screen{ID: "1", W: 1440, H: 900})
	for _, item := range []struct {
		method, path, key, body string
		want                    int
	}{
		{"GET", "/", "", "", 200},
		{"GET", "/api/state", "", "", 403},
		{"GET", "/api/state", "secret", "", 200},
		{"POST", "/api/action", "fake", `{"action":"start","role":"host"}`, 403},
		{"POST", "/api/action", "secret", `{"action":"setting","key":"clip","value":true}`, 200},
		{"POST", "/api/send?size=99", "secret", "short", 400},
		{"POST", "/api/action", "secret", strings.Repeat(" ", 8193), 400},
	} {
		rec := h.httpCall(item.method, item.path, item.key, strings.NewReader(item.body))
		if rec.Code != item.want {
			t.Fatalf("%s got %d %s", item.path, rec.Code, rec.Body.String())
		}
	}
	if !h.snapshot().Settings.Clip || h.snapshot().Running {
		t.Fatal("unexpected state")
	}
	for _, origin := range []string{"http://example.org", "null"} {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/api/state", nil)
		req.Header.Set("Authorization", "Bearer secret")
		req.Header.Set("Origin", origin)
		rec := httptest.NewRecorder()
		h.handler(fstest.MapFS{}, "127.0.0.1:8080", "secret").ServeHTTP(rec, req)
		if rec.Code != 403 {
			t.Fatal(fmt.Sprint("cross-origin ", origin))
		}
	}
}

func TestFileViaHost(t *testing.T) {
	screen := wire.Screen{ID: "display", W: 1920, H: 1080}
	host := testMachine(t, "Studio", "darwin", screen)
	pc := testMachine(t, "PC", "windows", screen)
	book := testMachine(t, "Book", "darwin", screen)
	host.must(t, action{Action: "start", Role: "host"})
	join(t, host, pc)
	join(t, host, book)
	waitFor(t, "file recipients", func() bool {
		viaPC, ok1 := pc.fileRoute(book.local.ID)
		viaBook, ok2 := book.fileRoute(pc.local.ID)
		return ok1 && ok2 && viaPC == host.local.ID && viaBook == host.local.ID
	})
	if _, ok := pc.fileRoute(strings.Repeat("1", 64)); ok {
		t.Fatal("routed unlisted recipient")
	}
	if len(book.snapshot().Peers) != 1 || len(book.snapshot().FilePeers) != 2 {
		t.Fatal("forwarding exposed input route")
	}
	for _, ends := range [][2]*machine{{book, pc}, {pc, book}} {
		from, to := ends[0], ends[1]
		data := bytes.Repeat([]byte("OmniKVM-同一局域网"), 65536)
		sent := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			sent <- from.httpCall("POST", "/api/send?peer="+to.local.ID+"&name=本地文件.txt", "secret", bytes.NewReader(data))
		}()
		waitFor(t, "forwarded offer", func() bool {
			transfers := to.drops.List()
			return len(transfers) > 0 && transfers[0].Peer == from.local.ID && transfers[0].Status == "pending"
		})
		to.must(t, action{Action: "accept", ID: to.drops.List()[0].ID})
		select {
		case rr := <-sent:
			if rr.Code != 200 {
				t.Fatal(rr.Body.String())
			}
		case <-time.After(5 * time.Second):
			t.Fatal("relayed transfer timed out")
		}
		saved, err := os.ReadFile(filepath.Join(to.folder, "本地文件.txt"))
		if err != nil || !bytes.Equal(data, saved) {
			t.Fatal("incorrect relay payload", err)
		}
		if _, err := os.Stat(host.folder); !os.IsNotExist(err) {
			t.Fatal("host wrote file")
		}
	}
	book.must(t, action{Action: "stop"})
	waitFor(t, "recipient removed", func() bool { return len(pc.snapshot().FilePeers) == 1 })
}

func TestRoleFirstAndReversal(t *testing.T) {
	screen := wire.Screen{ID: "A", W: 1920, H: 1080}
	win := testMachine(t, "Windows", "windows", screen)
	mac := testMachine(t, "Mac", "darwin", screen)
	checkStopped := func(m *machine) {
		t.Helper()
		if m.snapshot().Running || m.node.Addr() != "" || m.enabled.Load() || m.remote.Load() || m.polled() {
			t.Fatal("activity without an explicit role")
		}
	}
	checkStopped(win)
	checkStopped(mac)
	win.must(t, action{Action: "start", Role: "host"})
	if win.enabled.Load() {
		t.Fatal("capture before a client is available")
	}
	join(t, win, mac)
	if !win.Capture(wire.Event{Kind: "move", X: 900, Y: 1079, DY: 1}) {
		t.Fatal("could not enter Mac from Windows")
	}
	for _, e := range []wire.Event{
		{Kind: "key", Code: 59, Down: true}, {Kind: "key", Code: 8, Down: true},
		{Kind: "key", Code: 8}, {Kind: "key", Code: 59}, {Kind: "emergency"},
	} {
		if !win.Capture(e) {
			t.Fatalf("did not consume %+v", e)
		}
	}
	waitFor(t, "emergency key release", func() bool { return mac.last("release") })
	mac.mu.Lock()
	events := append([]wire.Event{}, mac.events...)
	mac.mu.Unlock()
	if len(events) != 6 || events[1].Code != 55 || events[4].Code != 55 || !events[1].Down || events[4].Down || events[2].Code != 8 {
		t.Fatalf("Ctrl+C on Windows should become Cmd+C on Mac: %+v", events)
	}
	win.must(t, action{Action: "stop"})
	mac.must(t, action{Action: "stop"})
	checkStopped(win)
	checkStopped(mac)
	// Trust is directional. A role reversal must require both approvals again.
	mac.must(t, action{Action: "start", Role: "host"})
	join(t, mac, win)
	if win.enabled.Load() || !mac.enabled.Load() {
		t.Fatal("reversing the roles left capture on the wrong machine")
	}
	if !mac.Capture(wire.Event{Kind: "move", X: 1919, Y: 550, DX: 4}) {
		t.Fatal("could not enter Windows after reversal")
	}
	// A stop may discard queued motion. Let the receiver take focus
	// before checking that disconnect releases its input.
	waitFor(t, "focus after role change", func() bool { return win.last("move") })
	mac.must(t, action{Action: "stop"})
	waitFor(t, "release after role change", func() bool { return win.last("release") })
	checkStopped(mac)
}

func TestWindowsModifiers(t *testing.T) {
	for _, k := range [][2]int{{59, 55}, {62, 54}, {55, 59}, {54, 62}, {0, 0}, {56, 56}} {
		down := wire.Event{Kind: "key", Code: k[0], Down: true, Map: true}
		if got := mapInput(down, "windows", "darwin"); got.Code != k[1] || got.Map || !got.Down {
			t.Fatal(got)
		}
		if got := mapInput(down, "windows", "windows"); got.Map || got.Code != down.Code {
			t.Fatal(got)
		}
		if got := mapInput(down, "darwin", "windows"); got != down {
			t.Fatal(got)
		}
		down.Map = false
		if got := mapInput(down, "windows", "darwin"); got != down {
			t.Fatal(got)
		}
	}
}

func TestPlaceOnHost(t *testing.T) {
	h := testMachine(t, "Studio", "darwin", wire.Screen{ID: "main", W: 1600, H: 900},
		wire.Screen{ID: "left", X: -900, Y: -200, W: 900, H: 1600, Rotation: 90})
	pc := testMachine(t, "PC", "windows", wire.Screen{ID: "P", W: 1600, H: 900})
	h.must(t, action{Action: "start", Role: "host"})
	join(t, h, pc)
	before := h.snapshot().Tiles
	place := func(x, y, rotation, scale int) string {
		return fmt.Sprintf(`{"action":"place","device":"%s","screen":"left","x":%d,"y":%d,"rotation":%d,"scale":%d}`, h.local.ID, x, y, rotation, scale)
	}
	for _, tc := range []struct {
		req  string
		want int
	}{
		{place(-900, 160, 90, 100), 200},
		{place(-800, 160, 90, 100), 400}, // overlaps the main screen
		{place(-900, 160, 0, 100), 400},
		{place(-900, 160, 90, 125), 400},
	} {
		if rec := h.httpCall("POST", "/api/action", "secret", strings.NewReader(tc.req)); rec.Code != tc.want {
			t.Fatalf("place: %d %s", rec.Code, rec.Body.String())
		}
	}
	after := h.snapshot().Tiles
	if before[0] != after[0] || before[2] != after[2] || after[1].Y != 160 || after[1].Screen != before[1].Screen {
		t.Fatalf("unexpected new layout: %+v", after)
	}
	p, err := readConfig(h.dir)
	if err != nil || p.Positions[h.local.ID+"/left"].Y != 160 {
		t.Fatal("saved position missing", err)
	}
	e := wire.Event{Kind: "move", X: -5, Y: 400, DX: -8}
	if h.Capture(e) || h.remote.Load() || pc.last("move") {
		t.Fatal("moving a host tile must not intercept its native seam")
	}
	if pc.act(action{Action: "place", Device: pc.local.ID, Screen: "P", Placement: layout.Placement{Scale: 100}}) == nil {
		t.Fatal("receiver changed the host layout")
	}
	h.must(t, action{Action: "setting", Key: "clamp", Value: true})
	h.must(t, action{Action: "place", Device: h.local.ID, Screen: "left", Placement: layout.Placement{X: -920, Y: 160, Rotation: 90, Scale: 100}})
	if h.Capture(e) {
		t.Fatal("isolated local display was cut off from native input")
	}
	h.must(t, action{Action: "reset"})
	if h.Capture(e) || h.snapshot().Tiles[1] != before[1] {
		t.Fatal("reset did not restore native seam")
	}
}

func TestIdleCursorHandoffs(t *testing.T) {
	s := wire.Screen{ID: "A", W: 100, H: 100}
	h := testMachine(t, "Studio", "darwin", s)
	pc := testMachine(t, "PC", "windows", s)
	b := testMachine(t, "Book", "darwin", s)
	h.must(t, action{Action: "start", Role: "host"})
	join(t, h, pc)
	join(t, h, b)
	waitFor(t, "both receivers idle", func() bool { return pc.idle.Load() && b.idle.Load() })
	b.must(t, action{Action: "setting", Key: "map", Value: false})
	if b.idleChanges.Load() != 1 || h.idle.Load() {
		t.Fatal("unrelated settings changed pointer visibility")
	}
	// Put the second receiver below the PC. Travel PC -> Book -> PC
	// without showing the host cursor, then exit left to the host.
	below := action{Action: "place", Device: b.local.ID, Screen: "A", Placement: layout.Placement{X: 100, Y: 100, Scale: 100}}
	h.must(t, below)
	if !h.Capture(wire.Event{Kind: "move", X: 99, Y: 50, DX: 1}) {
		t.Fatal("could not enter first peer")
	}
	waitFor(t, "focus PC", func() bool { return h.remote.Load() && !pc.idle.Load() && pc.last("move") && b.idle.Load() })
	h.Capture(wire.Event{Kind: "move", DX: 30, DY: 55})
	waitFor(t, "focus MacBook", func() bool {
		return h.remote.Load() && pc.idle.Load() && pc.last("release") && !b.idle.Load() && b.last("move")
	})
	h.Capture(wire.Event{Kind: "move", DY: -1})
	waitFor(t, "back to PC", func() bool { return h.remote.Load() && !pc.idle.Load() && b.idle.Load() })
	h.Capture(wire.Event{Kind: "move", DX: -100})
	waitFor(t, "back to host", func() bool { return !h.remote.Load() && pc.idle.Load() && b.idle.Load() && b.last("release") })
	h.ready.Store(false)
	h.refresh()
	waitFor(t, "host unavailable", func() bool { return !pc.idle.Load() && !b.idle.Load() })
	h.ready.Store(true)
	h.refresh()
	waitFor(t, "host restored", func() bool { return pc.idle.Load() && b.idle.Load() })
	pc.ready.Store(false)
	pc.refresh()
	if pc.idle.Load() {
		t.Fatal("cursor hidden when permission lost")
	}
	h.must(t, action{Action: "stop"})
	waitFor(t, "disconnected receiver restores cursor", func() bool { return !b.idle.Load() })
	pc.must(t, action{Action: "stop"})
	b.must(t, action{Action: "stop"})
	if h.remote.Load() || h.idle.Load() || pc.idle.Load() || b.idle.Load() {
		t.Fatal("a cursor remained hidden after stop")
	}
}

func TestPanelWakesOnReturn(t *testing.T) {
	s := wire.Screen{ID: "A", W: 100, H: 100}
	h := testMachine(t, "Studio", "darwin", s)
	pc := testMachine(t, "PC", "windows", s)
	h.must(t, action{Action: "start", Role: "host"})
	join(t, h, pc)
	if !h.Capture(wire.Event{Kind: "move", X: 99, Y: 50, DX: 1}) {
		t.Fatal("missed PC")
	}
	res := make(chan *httptest.ResponseRecorder, 1)
	go func() { res <- h.httpCall("GET", "/api/state?focus="+pc.local.ID, "secret", nil) }()
	waitFor(t, "panel subscribed", func() bool {
		h.router.mu.Lock()
		defer h.router.mu.Unlock()
		return h.router.focusChanged != nil
	})
	if !h.Capture(wire.Event{Kind: "move", DX: -2}) {
		t.Fatal("missed return")
	}
	select {
	case response := <-res:
		if response.Code != 200 || !strings.Contains(response.Body.String(), `"active":""`) {
			t.Fatalf("stale focus: %s", response.Body.String())
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("panel waited for periodic refresh")
	}
	if h.router.watchFocus(pc.local.ID) != nil {
		t.Fatal("missed a handoff that preceded the subscription")
	}
}
