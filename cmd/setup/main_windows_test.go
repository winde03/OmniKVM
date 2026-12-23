package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPreserveUnrelatedFiles(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "OmniKVM.exe")
	original := []byte("already here")
	if err := atomicWrite(file, original, false); err != nil {
		t.Fatal(err)
	}
	if _, err := check(file, ""); err == nil {
		t.Fatal("unowned file accepted")
	}
	if _, err := check(file, digest([]byte("other"))); err == nil {
		t.Fatal("modified file accepted")
	}
	if err := atomicWrite(file, []byte("not allowed"), false); err == nil {
		t.Fatal("replaced existing file")
	}
	if _, err := check(file, digest(original)); err != nil {
		t.Fatal(err)
	}
	if _, err := check(dir, ""); err == nil {
		t.Fatal("directory accepted")
	}
	if names, err := os.ReadDir(dir); err != nil || len(names) != 1 {
		t.Fatal("temporary file remained")
	}
}
