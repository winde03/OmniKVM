package platform

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestOpenFolder(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "中文 & 空 格", "OmniKVM")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	startErr := errors.New("explorer unavailable")
	for _, tc := range []struct {
		name    string
		primary error
		backup  bool
		wantErr bool
	}{
		{"direct", nil, false, false}, {"fallback", startErr, true, false}, {"failure", startErr, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			starts, backups := 0, 0
			err := openFolder(dir, func(p string) error {
				starts++
				if p != dir {
					t.Fatal(p)
				}
				return tc.primary
			}, func(p string) bool {
				backups++
				if p != dir {
					t.Fatal(p)
				}
				return tc.backup
			})
			if starts != 1 || (backups == 1) != (tc.primary != nil) || (err != nil) != tc.wantErr || (tc.wantErr && !errors.Is(err, startErr)) {
				t.Fatal(starts, backups, err)
			}
		})
	}
	file := filepath.Join(dir, "example.exe")
	if err := os.WriteFile(file, nil, 0600); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", ".", file, filepath.Join(dir, "missing")} {
		if err := openFolder(bad, func(string) error { t.Fatal("launched", bad); return nil }, func(string) bool { t.Fatal("opened", bad); return true }); err == nil {
			t.Fatal("accepted", bad)
		}
	}
}
