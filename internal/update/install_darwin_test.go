//go:build cgo

package update

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"omnikvm/internal/update/feed"
)

func TestMacBundleSwap(t *testing.T) {
	dir := t.TempDir()
	app := filepath.Join(dir, "OmniKVM.app")
	staged := filepath.Join(dir, "更新 'x' $(echo test)", "OmniKVM.app")
	for path, data := range map[string]string{app: "old", staged: "new"} {
		if err := os.MkdirAll(filepath.Dir(path+macBin), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path+macBin, []byte(data), 0700); err != nil {
			t.Fatal(err)
		}
	}
	check := func(path, want string) {
		t.Helper()
		data, err := os.ReadFile(path + macBin)
		if err != nil || string(data) != want {
			t.Fatalf("%s = %q, %v", path, data, err)
		}
	}
	if replaceMac(app, staged+".missing", func(string) error {
		t.Fatal("relaunched without a replacement")
		return nil
	}) == nil {
		t.Fatal("missing staged bundle succeeded")
	}
	check(app, "old")
	calls := 0
	start := func(path string) error {
		calls++
		if path != app {
			t.Fatal("relaunched from the staging area")
		}
		check(path, "new")
		if calls == 1 {
			return errors.New("restart unavailable")
		}
		return nil
	}
	if replaceMac(app, staged, start) == nil || calls != 1 {
		t.Fatal("expected restart failure and rollback")
	}
	check(app, "old")
	check(staged, "new")
	if err := replaceMac(app, staged, start); err != nil || calls != 2 {
		t.Fatal("commit", err)
	}
	check(app, "new")
	check(staged, "old")
}

func TestMacRelaunchChecksIdentity(t *testing.T) {
	app := filepath.Join(t.TempDir(), "OmniKVM.app")
	if err := os.MkdirAll(filepath.Dir(app+macBin), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(app+macBin, nil, 0600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(app + macBin)
	if err != nil {
		t.Fatal(err)
	}
	st := info.Sys().(*syscall.Stat_t)
	id := fmt.Sprintf("%d:%d", st.Dev, st.Ino)
	// Exercise the guards but never open a desktop app in the test suite.
	script := strings.ReplaceAll(relaunchMac, "exec /usr/bin/open", "echo")
	script = strings.Replace(script, "-le 200", "-le 0", 1)
	for _, tc := range []struct {
		pid, id string
		ok      bool
	}{{"999999", id, true}, {"999999", id + "1", false}, {strconv.Itoa(os.Getpid()), id, false}} {
		out, err := exec.Command("/bin/sh", "-c", script, "OmniKVM", tc.pid, app, tc.id).Output()
		if (err == nil) != tc.ok || tc.ok && strings.TrimSpace(string(out)) != app || !tc.ok && len(out) != 0 {
			t.Fatalf("restart check %+v: %q, %v", tc, out, err)
		}
	}
}

func TestMacAuthorizationScript(t *testing.T) {
	// Compile only. Do not launch the authorization dialog or Installer.
	if out, err := exec.Command("/usr/bin/osacompile", "-o", filepath.Join(t.TempDir(), "verify.scpt"), "-e", authorizeMac).CombinedOutput(); err != nil {
		t.Fatalf("authorization script syntax: %v, %s", err, out)
	}
	if err := exec.Command("/bin/sh", "-n", "-c", privilegedMac).Run(); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "安装包 'quoted' $x;.pkg")
	const body = "verified contents"
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	asset, _ := feed.Inspect(strings.NewReader(body))
	if _, err := stageMac(t.TempDir(), path, "0.3.4", "wrong"); !errors.Is(err, feed.ErrInvalid) {
		t.Fatal("download mismatch accepted", err)
	}
	// Run only the copy and checksum guard as the current user in a test
	// directory. Stop before the privileged installation command.
	script, _, ok := strings.Cut(privilegedMac, "/usr/sbin/installer")
	if !ok {
		t.Fatal("installer command not found")
	}
	script = strings.Replace(script, "/private/tmp/", "./", 1)
	for _, hash := range []string{asset.SHA256, "wrong"} {
		cmd := exec.Command("/bin/sh", "-c", script, "OmniKVM", path, hash)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); (err == nil) != (hash == asset.SHA256) {
			t.Fatalf("package hash guard %v, %s", err, out)
		}
	}
}

// Optional local integration check. The artifact stays outside source control.
// This only expands and validates the package, never runs it.
func TestMacReleaseFixture(t *testing.T) {
	path, version := os.Getenv("OMNIKVM_TEST_PKG"), os.Getenv("OMNIKVM_TEST_VERSION")
	if path == "" {
		t.Skip("no macOS release fixture")
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	asset, err := feed.Inspect(f)
	if err != nil {
		t.Fatal(err)
	}
	app, err := stageMac(t.TempDir(), path, version, asset.SHA256)
	if err != nil {
		t.Fatal(err)
	}
	if macBundleOK(app, "9.8.7.invalid") {
		t.Fatal("wrong version accepted")
	}
	link := filepath.Join(t.TempDir(), "OmniKVM.app")
	if err := os.Symlink(app, link); err != nil {
		t.Fatal(err)
	}
	if macBundleOK(link, version) {
		t.Fatal("symlink accepted")
	}
	if err := os.WriteFile(filepath.Join(app, "Contents", "Resources", "OmniKVM.icns"), []byte("modified"), 0600); err != nil {
		t.Fatal(err)
	}
	if macBundleOK(app, version) {
		t.Fatal("modified bundle accepted")
	}
}
