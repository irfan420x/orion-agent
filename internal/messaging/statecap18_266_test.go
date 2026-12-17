package messaging

// statecap18 r266: telegram offset state read. The cap+1
// LimitReader existed but plain os.Open blocked forever on a FIFO
// at telegram-offset, wedging gateway construction. Non-regular
// must be refused into the existing corrupt leg (offset 0);
// over-cap sentinel, missing and symlink-to-regular pinned.

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestStatecap18OffsetFIFORefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), OffsetStateFileName)
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := readOffsetStateFile(path); done <- err }()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Fatalf("FIFO offset state: err=%v, want non-regular refusal", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("readOffsetStateFile blocked >5s on FIFO offset state")
	}
}

func TestStatecap18OffsetOverCapMissingSymlinkPinned(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, OffsetStateFileName)
	if _, err := readOffsetStateFile(path); !os.IsNotExist(err) {
		t.Fatalf("missing offset state: err=%v, want IsNotExist", err)
	}
	if err := os.WriteFile(path, []byte(strings.Repeat("9", maxOffsetStateBytes+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readOffsetStateFile(path); !errors.Is(err, errOffsetStateTooLarge) {
		t.Fatalf("over-cap offset state: err=%v, want errOffsetStateTooLarge", err)
	}
	real := filepath.Join(dir, "real-offset")
	if err := os.WriteFile(real, []byte("42\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, path); err != nil {
		t.Fatal(err)
	}
	raw, err := readOffsetStateFile(path)
	if err != nil || string(raw) != "42\n" {
		t.Fatalf("symlinked offset state must load: raw=%q err=%v", raw, err)
	}
}
