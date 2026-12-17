package room

// statecap29 r278: ensureDir MkdirAll+os.Chmod(path) followed a
// symlinked store dir: victim dir tightened to 0700 and room
// state written through the symlink. NOFOLLOW fd-bound dir chmod
// refuses the plant in the existing ensureDir error leg.

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStatecap29RoomSymlinkedStoreDirRefused(t *testing.T) {
	base := t.TempDir()
	victim := filepath.Join(base, "victim")
	if err := os.Mkdir(victim, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(victim, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "rooms")
	if err := os.Symlink(victim, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if err := NewStore(link).Create(testRoom()); err == nil {
		t.Fatal("room created through symlinked store dir, want refusal")
	}
	if info, err := os.Stat(victim); err != nil || info.Mode().Perm() != 0o755 {
		t.Fatalf("victim dir chmodded: mode=%v err=%v, want 0755 untouched", info.Mode().Perm(), err)
	}
	if entries, _ := os.ReadDir(victim); len(entries) != 0 {
		t.Fatalf("room state written into victim dir: %v", entries)
	}
}

func TestStatecap29RoomInnocentCreatePreserved(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "rooms")
	if err := NewStore(dir).Create(testRoom()); err != nil {
		t.Fatalf("innocent create: %v", err)
	}
	if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("store dir mode=%v err=%v, want 0700", info.Mode().Perm(), err)
	}
}
