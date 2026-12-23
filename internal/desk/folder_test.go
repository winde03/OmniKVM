package desk

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReceiveDirectory(t *testing.T) {
	m := testMachine(t, "PC", "windows")
	want := m.folder
	calls := 0
	m.native.OpenDir = func(path string) error {
		calls++
		if path != want {
			t.Fatalf("opened %q instead of inbox", path)
		}
		if st, err := os.Stat(path); err != nil || !st.IsDir() {
			t.Fatal("directory missing at launch", err)
		}
		return nil
	}
	request := func(token string) int {
		return m.httpCall("POST", "/api/action", token, strings.NewReader(`{"action":"folder","address":"elsewhere","receiveDir":"not the inbox"}`)).Code
	}
	if request("invalid") != http.StatusForbidden || calls != 0 {
		t.Fatal("unauthorized launch")
	}
	rr := m.httpCall("GET", "/api/state", "secret", nil)
	var view struct {
		Path string `json:"receiveDir"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &view); err != nil || view.Path != want {
		t.Fatal("panel received wrong path", view, err)
	}
	if _, err := os.Stat(want); !os.IsNotExist(err) {
		t.Fatal("reading state should not create directories")
	}
	if request("secret") != 200 || calls != 1 {
		t.Fatal("first open failed")
	}
	existing := filepath.Join(want, "旧文件 1.txt")
	if err := os.WriteFile(existing, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if request("secret") != 200 || calls != 2 {
		t.Fatal("reopen failed")
	}
	m.native.OpenDir = func(string) error { return errors.New("Explorer 不可用") }
	rr = m.httpCall("POST", "/api/action", "secret", strings.NewReader(`{"action":"folder"}`))
	if rr.Code == 200 || !strings.Contains(rr.Body.String(), "Explorer 不可用") {
		t.Fatal("lost shell error", rr.Body.String())
	}
	if got, err := os.ReadFile(existing); err != nil || string(got) != "keep" {
		t.Fatal("changed previously received file", err)
	}
}

func TestReceiveDirectoryConflict(t *testing.T) {
	m := testMachine(t, "PC", "windows")
	if err := os.WriteFile(m.folder, []byte("file"), 0600); err != nil {
		t.Fatal(err)
	}
	m.native.OpenDir = func(string) error { t.Fatal("opening a file instead of a directory"); return nil }
	if err := m.act(action{Action: "folder"}); err == nil || !strings.Contains(err.Error(), "无法创建接收目录") {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(m.folder); err != nil || string(b) != "file" {
		t.Fatal("existing file overwritten")
	}
}
