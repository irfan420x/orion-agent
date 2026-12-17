package main

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// statecap30 r279: plain os.Open in readBoundedFile /
// loadTurnRecords blocked forever on a FIFO plant before any
// byte cap applied. Both must refuse promptly; operator-named
// symlink-to-regular keeps working.

func fifo30(t *testing.T, dir, name string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := syscall.Mkfifo(p, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestReadBoundedFileFIFORefused30(t *testing.T) {
	dir := t.TempDir()
	fifo := fifo30(t, dir, "body.md")
	done := make(chan error, 1)
	go func() { _, err := readBoundedFile(fifo, 64*1024); done <- err }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("readBoundedFile(FIFO) = nil, want refusal")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("readBoundedFile(FIFO) blocked")
	}
	real := filepath.Join(dir, "real.md")
	if err := os.WriteFile(real, []byte("body"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.md")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	data, err := readBoundedFile(link, 64*1024)
	if err != nil || string(data) != "body" {
		t.Fatalf("readBoundedFile(symlink->regular) = %q, %v", data, err)
	}
}

func TestLoadTurnRecordsFIFORefused30(t *testing.T) {
	dir := t.TempDir()
	fifo := fifo30(t, dir, "oriond.log")
	type res struct{ err error }
	done := make(chan res, 1)
	go func() {
		_, _, _, err := loadTurnRecords("cost", []string{"--log", fifo}, dir, true)
		done <- res{err}
	}()
	select {
	case r := <-done:
		if r.err == nil {
			t.Fatal("loadTurnRecords(--log FIFO) = nil, want refusal")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("loadTurnRecords(--log FIFO) blocked")
	}
	real := filepath.Join(dir, "real.log")
	if err := os.WriteFile(real, []byte("plain line\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	turns, _, _, err := loadTurnRecords("cost", []string{"--log", real}, dir, true)
	if err != nil || len(turns) != 0 {
		t.Fatalf("loadTurnRecords(regular) = %d turns, %v", len(turns), err)
	}
}
