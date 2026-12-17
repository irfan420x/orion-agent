package tools

// statecap29 r278: screenshot staging dir Lstat-refused symlinks
// but then os.Chmod(path) re-resolved the name: a swap between
// Lstat/MkdirAll and Chmod tightened a victim dir. NOFOLLOW
// fd-bound dir chmod refuses the plant.

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestStatecap29ScreenshotChmodStagingDirRefusesPlants(t *testing.T) {
	base := t.TempDir()
	victim := filepath.Join(base, "victim")
	if err := os.Mkdir(victim, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(victim, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "orion-screenshots")
	if err := os.Symlink(victim, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if err := chmodStagingDirNoFollow(link, 0o700); err == nil {
		t.Fatal("symlinked staging dir chmodded through, want refusal")
	}
	if info, err := os.Stat(victim); err != nil || info.Mode().Perm() != 0o755 {
		t.Fatalf("victim dir chmodded: mode=%v err=%v, want 0755 untouched", info.Mode().Perm(), err)
	}
	fifo := filepath.Join(base, "fifo")
	if err := syscall.Mkfifo(fifo, 0o644); err == nil {
		if err := chmodStagingDirNoFollow(fifo, 0o700); err == nil {
			t.Fatal("FIFO chmodded as staging dir, want refusal")
		}
	}
	real := filepath.Join(base, "real")
	if err := os.Mkdir(real, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(real, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := chmodStagingDirNoFollow(real, 0o700); err != nil {
		t.Fatalf("innocent staging dir chmod: %v", err)
	}
	if info, err := os.Stat(real); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("staging dir mode=%v err=%v, want 0700", info.Mode().Perm(), err)
	}
}
