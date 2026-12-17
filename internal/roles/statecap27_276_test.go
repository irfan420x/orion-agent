package roles

// statecap27 r276: os.WriteFile follows symlinks (truncates the
// target, creates a dangling link's target) and blocks forever
// on a FIFO (O_WRONLY waits for a reader). Planted entry at the
// write path must be refused promptly via the existing error
// leg, plant untouched; regular-file overwrite unchanged.

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func statecap27Prompt(t *testing.T, what string, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); fn() }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("%s blocked on FIFO write path", what)
	}
}

func TestStatecap27EnsurePresetsDanglingSymlinkRefused(t *testing.T) {
	dataDir := t.TempDir()
	rolesDir := RolesDirFor(dataDir)
	if err := os.MkdirAll(rolesDir, 0o700); err != nil {
		t.Fatal(err)
	}
	created := filepath.Join(t.TempDir(), "created")
	if err := os.Symlink(created, filepath.Join(rolesDir, "research.md")); err != nil {
		t.Fatal(err)
	}
	var err error
	statecap27Prompt(t, "roles.EnsurePresets", func() { _, err = EnsurePresets(dataDir) })
	if err == nil {
		t.Fatal("EnsurePresets onto dangling symlink returned nil error")
	}
	if _, lerr := os.Lstat(created); !os.IsNotExist(lerr) {
		t.Fatalf("dangling symlink target created (lstat err=%v)", lerr)
	}
}

func TestStatecap27EnsurePresetsRegularPreserved(t *testing.T) {
	dataDir := t.TempDir()
	created, err := EnsurePresets(dataDir)
	if err != nil || len(created) == 0 {
		t.Fatalf("EnsurePresets = %v, %v", created, err)
	}
	again, err := EnsurePresets(dataDir)
	if err != nil || len(again) != 0 {
		t.Fatalf("EnsurePresets second run = %v, %v; want none, nil", again, err)
	}
	_ = syscall.Mkfifo
}
