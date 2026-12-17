package memory

// statecap29 r278: created data dirs were chmodded by path
// (os.Chmod re-resolves + follows symlink): a swap between
// MkdirAll and Chmod tightened a victim dir. NOFOLLOW fd-bound
// dir chmod refuses symlink/non-dir plants.

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestStatecap29MemoryChmodDirNoFollowRefusesPlants(t *testing.T) {
	base := t.TempDir()
	victim := filepath.Join(base, "victim")
	if err := os.Mkdir(victim, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(victim, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "data")
	if err := os.Symlink(victim, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if err := chmodDirNoFollow(link, 0o700); err == nil {
		t.Fatal("symlinked dir chmodded through, want refusal")
	}
	if info, err := os.Stat(victim); err != nil || info.Mode().Perm() != 0o755 {
		t.Fatalf("victim dir chmodded: mode=%v err=%v, want 0755 untouched", info.Mode().Perm(), err)
	}
	fifo := filepath.Join(base, "fifo")
	if err := syscall.Mkfifo(fifo, 0o644); err == nil {
		if err := chmodDirNoFollow(fifo, 0o700); err == nil {
			t.Fatal("FIFO chmodded as dir, want refusal")
		}
	}
}

func TestStatecap29MemoryInnocentNestedCreatePreserved(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a", "b", "data")
	if _, err := NewFileStore(dir); err != nil {
		t.Fatalf("innocent nested create: %v", err)
	}
	for _, d := range []string{dir, filepath.Dir(dir), filepath.Dir(filepath.Dir(dir))} {
		if info, err := os.Stat(d); err != nil || info.Mode().Perm() != 0o700 {
			t.Fatalf("created dir %s mode=%v err=%v, want 0700", d, info.Mode().Perm(), err)
		}
	}
}
