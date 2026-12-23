package core

// statecap18 r266: bounded personality read. Plain os.ReadFile
// blocked forever on a FIFO at personality.md (agent startup) and
// loaded an arbitrarily large file whole before truncating to
// 8KiB. Non-regular must fall back to the default (existing
// unreadable leg); oversize truncation pinned unchanged.
// personality1311 flipped the symlink leg: a symlinked
// personality.md is now refused (default), not followed.

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestStatecap18PersonalityFIFORefused(t *testing.T) {
	dir := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(dir, personalityFileName), 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan string, 1)
	go func() { done <- loadPersonality(dir) }()
	select {
	case got := <-done:
		if got != defaultPersonality {
			t.Fatalf("FIFO personality: got %q, want default", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("loadPersonality blocked >5s on FIFO personality file")
	}
}

func TestStatecap18PersonalityOversizeAndSymlinkPinned(t *testing.T) {
	dir := t.TempDir()
	big := strings.Repeat("a", maxPersonalityBytes+5000)
	if err := os.WriteFile(filepath.Join(dir, personalityFileName), []byte(big), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := loadPersonality(dir); len(got) != maxPersonalityBytes {
		t.Fatalf("oversize personality truncated to %d bytes, want %d", len(got), maxPersonalityBytes)
	}
	dir2 := t.TempDir()
	real := filepath.Join(dir2, "real.md")
	if err := os.WriteFile(real, []byte("custom voice"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(dir2, personalityFileName)); err != nil {
		t.Fatal(err)
	}
	if got := loadPersonality(dir2); got != defaultPersonality {
		t.Fatalf("symlinked personality must be refused (personality1311): got %q", got)
	}
}
