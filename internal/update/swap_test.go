package update

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"omnikvm/internal/update/feed"
)

func TestPortableSwap(t *testing.T) {
	for _, problem := range []string{"ok", "tampered", "busy", "replace", "start", "transient-lock", "concurrent-write"} {
		t.Run(problem, func(t *testing.T) {
			dir := t.TempDir()
			target := filepath.Join(dir, "用户下载 100% & (1).exe")
			source := filepath.Join(t.TempDir(), feed.Windows)
			for path, data := range map[string]string{target: "old", source: "new"} {
				if err := os.WriteFile(path, []byte(data), 0600); err != nil {
					t.Fatal(err)
				}
			}
			asset, _ := feed.Inspect(strings.NewReader("new"))
			if problem == "tampered" {
				asset.SHA256 = strings.Repeat("0", 64)
			}
			calls := 0
			move := func(from, to string) error {
				calls++
				if (problem == "busy" && calls == 1) || (problem == "replace" && calls == 2) || (problem == "transient-lock" && calls == 3) {
					return os.ErrPermission
				}
				if _, err := os.Lstat(to); err == nil {
					return os.ErrExist
				}
				return os.Rename(from, to)
			}
			assertFile := func(path, want string) {
				t.Helper()
				got, err := os.ReadFile(path)
				if err != nil || string(got) != want {
					t.Fatalf("%s: %q, %v", path, got, err)
				}
			}
			var backup string
			err := swapPortable(target, source, asset.SHA256, move, func(path, token string) error {
				if path != target {
					t.Fatal("changed executable name")
				}
				backup = portableBackup(path, token)
				assertFile(path, "new")
				assertFile(backup, "old")
				if problem == "concurrent-write" {
					if err := os.Rename(target, filepath.Join(dir, "other")); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(target, []byte("unrelated"), 0600); err != nil {
						t.Fatal(err)
					}
				}
				if problem != "ok" {
					return errors.New("failed launch")
				}
				return nil
			})
			if (err == nil) != (problem == "ok") || (problem == "tampered" && calls != 0) {
				t.Fatalf("unexpected result, calls=%d, err=%v", calls, err)
			}
			switch problem {
			case "ok":
				assertFile(target, "new")
				assertFile(backup, "old")
				other, _ := os.Stat(source)
				removePortableBackup(backup, other)
				assertFile(backup, "old")
				original, _ := os.Stat(backup)
				removePortableBackup(backup, original)
			case "concurrent-write":
				assertFile(target, "unrelated")
				assertFile(backup, "old")
				return
			default:
				assertFile(target, "old")
			}
			names, err := os.ReadDir(dir)
			if err != nil || len(names) != 1 {
				t.Fatalf("temporary files remain: %v, %v", names, err)
			}
		})
	}
}

func TestPortableBackupToken(t *testing.T) {
	for _, bad := range []string{"", ".", "../" + strings.Repeat("a", 29), strings.Repeat("0", 30) + "\\x"} {
		if portableBackup("example.exe", bad) != "" {
			t.Fatalf("accepted invalid backup token %q", bad)
		}
	}
}

// Run a second copy of the test binary as an isolated startup probe. Real
// update code also waits for parent exit before acquiring the tray mutex.
func init() {
	if len(os.Args) != 3 || os.Args[1] != restartFlag || os.Getenv("OMNIKVM_TEST_UPDATE_HANDSHAKE") != "1" {
		return
	}
	data, err := io.ReadAll(io.LimitReader(os.Stdin, 5))
	if err != nil || string(data) != "old" {
		os.Exit(2)
	}
	fmt.Fprint(os.Stdout, os.Args[2]+" 0.3.5")
	os.Exit(0)
}

func TestPortableHandshake(t *testing.T) {
	t.Setenv("OMNIKVM_TEST_UPDATE_HANDSHAKE", "1")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "重启 100% & !.exe")
	if err = os.Link(exe, target); err != nil {
		t.Skipf("test executable hard link unavailable: %v", err)
	}
	token := strings.Repeat("f", 32)
	if err = os.WriteFile(portableBackup(target, token), []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = startPortable(target, token, "0.3.5"); err != nil {
		t.Fatal(err)
	}
	if err = startPortable(target, token, "0.3.6"); err == nil {
		t.Fatal("accepted a different build")
	}
}
