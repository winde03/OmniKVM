package drop

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func pair(t *testing.T) (*Manager, *Manager) {
	t.Helper()
	dst := New(filepath.Join(t.TempDir(), "inbox"), nil)
	src := New("", func(string) (net.Conn, error) { a, b := net.Pipe(); go dst.Bulk("src", b); return a, nil })
	t.Cleanup(dst.Stop)
	t.Cleanup(src.Stop)
	return src, dst
}

func send(src *Manager, ctx context.Context, name string, size int64, r io.Reader) <-chan error {
	errs := make(chan error, 1)
	go func() { errs <- src.Send(ctx, "dst", name, size, r) }()
	return errs
}

func result(t *testing.T, ch <-chan error) error {
	t.Helper()
	select {
	case err := <-ch:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("send blocked")
		return nil
	}
}

func waitFor(t *testing.T, m *Manager, name, status string) Transfer {
	t.Helper()
	end := time.Now().Add(5 * time.Second)
	for time.Now().Before(end) {
		for _, v := range m.List() {
			if v.Name == name && v.Status == status {
				return v
			}
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("missing %s %s: %+v", name, status, m.List())
	return Transfer{}
}

func TestFileRoundTripAndCollisions(t *testing.T) {
	src, dst := pair(t)
	name := "相册 👩‍💻.zip"
	payload := bytes.Repeat([]byte("测试文件\x00"), 120_000)
	for i, target := range []string{name, "相册 👩‍💻 (1).zip", "相册 👩‍💻 (2).zip"} {
		b := payload[i*(len(payload)/2):]
		ch := send(src, t.Context(), name, int64(len(b)), bytes.NewReader(b))
		offer := waitFor(t, dst, name, "pending")
		if offer.Size != int64(len(b)) || offer.Peer != "src" || offer.Direction != "receive" {
			t.Fatal(offer)
		}
		if i == 0 {
			if _, err := os.Stat(dst.dir); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("premature directory: %v", err)
			}
		}
		if err := dst.Accept(offer.ID); err != nil {
			t.Fatal(err)
		}
		if err := dst.Accept(offer.ID); err == nil {
			t.Fatal("re-accepted")
		}
		if err := result(t, ch); err != nil {
			t.Fatal(err)
		}
		if v := waitFor(t, dst, target, "done"); v.Done != v.Size || v.Done != int64(len(b)) {
			t.Fatal(v)
		}
		got, err := os.ReadFile(filepath.Join(dst.dir, target))
		if err != nil || !bytes.Equal(got, b) {
			t.Fatalf("file %q incorrect: %v", target, err)
		}
		if src.List()[0].Status != "done" {
			t.Fatalf("%+v", src.List())
		}
	}
	dst.Stop()
	all, err := os.ReadDir(dst.dir)
	if err != nil || len(all) != 3 {
		t.Fatalf("leftover files %v %v", all, err)
	}
	first, err := os.ReadFile(filepath.Join(dst.dir, name))
	if err != nil || !bytes.Equal(first, payload) {
		t.Fatal("collision overwrote original")
	}
}

func TestCancelledOffers(t *testing.T) {
	for _, cause := range []string{"sender", "receiver", "context", "stop", "offline"} {
		t.Run(cause, func(t *testing.T) {
			src, dst := pair(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			ch := send(src, ctx, "a", MaxSize, strings.NewReader(""))
			offer := waitFor(t, dst, "a", "pending")
			switch cause {
			case "sender":
				_ = src.Cancel(src.List()[0].ID)
			case "receiver":
				_ = dst.Cancel(offer.ID)
			case "context":
				cancel()
			case "stop":
				dst.Stop()
			case "offline":
				src.CancelPeer("dst")
			}
			if err := result(t, ch); err == nil {
				t.Fatal("cancel succeeded as transfer")
			}
			waitFor(t, dst, "a", "cancelled")
			if err := dst.Accept(offer.ID); err == nil {
				t.Fatal("accepted stale offer")
			}
			if _, err := os.Stat(dst.dir); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("cancellation created output %v", err)
			}
		})
	}
}

func TestInvalidNamesAndSizes(t *testing.T) {
	for _, name := range []string{"", ".", "..", "../file", "a/b", "/tmp/x", "A\\..\\file", "a:foo", "a\x00b", "a\nb", "a\u202eb", "name.", "name ", ".ssh", " hidden", "NUL", "coN.txt", "AUX .txt", "COM¹.exe", "LPT1.txt", "\xff", strings.Repeat("猫", 256), "a|b"} {
		if err := validate(name, 123); err == nil {
			t.Errorf("unsafe name %q", name)
		}
	}
	for _, size := range []int64{-1, MaxSize + 1} {
		if err := validate("ok", size); err == nil {
			t.Errorf("invalid size %d", size)
		}
	}
	for _, name := range []string{"a", "文档 ✿.docx", strings.Repeat("本", 255), "Company.LPT", "a.b.c"} {
		if err := validate(name, MaxSize); err != nil {
			t.Errorf("valid name %q %v", name, err)
		}
	}
}

// Act as a misbehaving authenticated sender. The receiving side must validate
// the header independently and never publish a short or altered payload.
func TestCorruptStreams(t *testing.T) {
	for _, mode := range []string{"oversize", "path", "short", "digest", "cancel", "stop"} {
		t.Run(mode, func(t *testing.T) {
			_, dst := pair(t)
			c, other := net.Pipe()
			defer c.Close()
			done := make(chan struct{})
			go func() { dst.Bulk("src", other); close(done) }()
			_ = c.SetDeadline(time.Now().Add(3 * time.Second))
			if err := expect(c, ready, 2*time.Second); err != nil {
				t.Fatal(err)
			}
			name := "data"
			n := uint64(4)
			if mode == "path" {
				name = "../path"
			}
			if mode == "oversize" {
				n = MaxSize + 1
			}
			h := make([]byte, 14)
			copy(h, magic)
			binary.BigEndian.PutUint64(h[4:], n)
			binary.BigEndian.PutUint16(h[12:], uint16(len(name)))
			if _, err := c.Write(append(h, []byte(name)...)); err != nil {
				t.Fatal(err)
			}
			if mode != "path" && mode != "oversize" {
				offer := waitFor(t, dst, name, "pending")
				if err := dst.Accept(offer.ID); err != nil {
					t.Fatal(err)
				}
				if err := expect(c, accepted, 2*time.Second); err != nil {
					t.Fatal(err)
				}
				if _, err := c.Write([]byte{start, 't', 'e'}); err != nil {
					t.Fatal(err)
				}
				switch mode {
				case "digest":
					_, _ = c.Write(append([]byte("st"), make([]byte, sha256.Size)...))
				case "cancel":
					_ = dst.Cancel(offer.ID)
				case "stop":
					dst.Stop()
				case "short":
					c.Close()
				}
			}
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				t.Fatal("bulk blocked")
			}
			files, _ := os.ReadDir(dst.dir)
			if len(files) > 0 {
				t.Fatal("partial files published", files)
			}
			switch mode {
			case "path", "oversize":
				if len(dst.List()) != 0 {
					t.Fatal(dst.List())
				}
			case "cancel", "stop":
				waitFor(t, dst, name, "cancelled")
			default:
				waitFor(t, dst, name, "failed")
			}
		})
	}
}

func TestCapacityAndReusability(t *testing.T) {
	src, dst := pair(t)
	var jobs []<-chan error
	for i := 0; i < maxActive; i++ {
		name := string(rune('a' + i))
		jobs = append(jobs, send(src, t.Context(), name, 0, strings.NewReader("")))
		waitFor(t, dst, name, "pending")
	}
	if err := src.Send(t.Context(), "dst", "extra", 0, strings.NewReader("")); !errors.Is(err, errBusy) {
		t.Fatal(err)
	}
	dst.Stop()
	for _, job := range jobs {
		if err := result(t, job); err == nil {
			t.Fatal("unexpected success")
		}
	}
	ch := send(src, t.Context(), "restart", 0, strings.NewReader(""))
	offer := waitFor(t, dst, "restart", "pending")
	if err := dst.Accept(offer.ID); err != nil {
		t.Fatal(err)
	}
	if err := result(t, ch); err != nil {
		t.Fatal(err)
	}
}
