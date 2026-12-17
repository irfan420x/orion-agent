package room

// statecap23 r272: room Lock must refuse a symlinked/FIFO lock
// file, never flock the planted inode (and never report "busy").

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestStatecap23RoomSymlinkLockRefused(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	target := filepath.Join(dir, "elsewhere")
	if err := os.WriteFile(target, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, "room1.lock")); err != nil {
		t.Fatal(err)
	}
	unlock, err := s.Lock("room1")
	if err == nil {
		unlock()
		t.Fatal("symlinked room lock flocked through, want refusal")
	}
	if strings.Contains(err.Error(), "busy") {
		t.Fatalf("plant misreported as busy: %v", err)
	}
}

func TestStatecap23RoomFIFOLockRefused(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	if err := syscall.Mkfifo(filepath.Join(dir, "room1.lock"), 0o600); err != nil {
		t.Fatal(err)
	}
	unlock, err := s.Lock("room1")
	if err == nil {
		unlock()
		t.Fatal("FIFO room lock flocked, want refusal")
	}
	if strings.Contains(err.Error(), "busy") {
		t.Fatalf("plant misreported as busy: %v", err)
	}
}
