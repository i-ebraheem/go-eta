package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestFailedWriteLeavesNoFile(t *testing.T) {
	dir := t.TempDir()
	kept := filepath.Join(dir, "kept.go")
	write(t, kept, "package kept\n")
	var old syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_FSIZE, &old); err != nil {
		t.Fatal(err)
	}
	// A file size limit makes the write stop part of the way.
	if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &syscall.Rlimit{Cur: 16, Max: old.Max}); err != nil {
		t.Skip(err)
	}
	path := filepath.Join(dir, "port.go")
	failed := create(path, make([]byte, 1024))
	exists := create(kept, make([]byte, 1024))
	if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &old); err != nil {
		t.Fatal(err)
	}
	if failed == nil {
		t.Fatal("the write did not fail")
	}
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the partly written file remains: %v", err)
	}
	if content, err := os.ReadFile(kept); !errors.Is(exists, fs.ErrExist) || err != nil || string(content) != "package kept\n" {
		t.Errorf("a file of an earlier run was touched: %v %q %v", exists, content, err)
	}
}
