package roles

// statecap12 r260: role file load must be bounded (cap 1MiB,
// regular-file only, FIFO must not block); valid role unchanged.

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestStatecap12RoleOverCapRefused(t *testing.T) {
	dataDir := t.TempDir()
	p := writeRole(t, dataDir, "big", "---\ntools: [file_read]\n---\n"+strings.Repeat("a", 1<<20)+"\n")
	if _, err := LoadFile(p, dataDir, testTools); err == nil {
		t.Fatal("over-cap role loaded without error")
	}
}

func TestStatecap12RoleFIFODoesNotBlock(t *testing.T) {
	dataDir := t.TempDir()
	p := filepath.Join(dataDir, "roles", "fifo.md")
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(p, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := LoadFile(p, dataDir, testTools); done <- err }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("FIFO role loaded without error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("LoadFile blocked on FIFO")
	}
}

func TestStatecap12RoleValidUnchanged(t *testing.T) {
	dataDir := t.TempDir()
	p := writeRole(t, dataDir, "ok", "---\ntools: [file_read]\n---\nbody\n")
	r, err := LoadFile(p, dataDir, testTools)
	if err != nil || r.Prompt != "body" {
		t.Fatalf("valid: r=%+v err=%v", r, err)
	}
}
