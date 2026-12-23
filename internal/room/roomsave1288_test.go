package room

// roomsave1288: room-store saver/loader symlink-dir
// containment. ensureDir already refused a planted symlinked
// rooms dir on write (statecap29), but the read legs followed
// it (planted room loaded from outside) and writeAtomic was
// path-based after ensureDir (post-check swap landed room
// files outside). Same class as sidesave1268..provsave1287.

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestRoomsave1288SymlinkedDirLoadRefused(t *testing.T) {
	base := t.TempDir()
	victim := filepath.Join(base, "victim")
	if err := NewStore(victim).Create(testRoom()); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "rooms")
	if err := os.Symlink(victim, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	s := NewStore(link)
	if _, _, err := s.Get("plan"); err == nil {
		t.Fatal("room loaded through symlinked store dir, want refusal")
	} else if errors.Is(err, ErrNotFound) {
		t.Fatalf("symlinked store dir reported as not-found: %v", err)
	}
	if _, err := s.ListEntries(); err == nil {
		t.Fatal("rooms listed through symlinked store dir, want refusal")
	}
}

func TestRoomsave1288WriteAtomicSymlinkedDirRefused(t *testing.T) {
	base := t.TempDir()
	victim := filepath.Join(base, "victim")
	if err := os.Mkdir(victim, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "rooms")
	if err := os.Symlink(victim, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	// Simulates the rooms dir swapped for a symlink after
	// ensureDir's check: the saver itself must refuse.
	if err := writeAtomic(filepath.Join(link, "plan.json"), []byte("{}\n")); err == nil {
		t.Fatal("writeAtomic landed through symlinked dir, want refusal")
	}
	if entries, _ := os.ReadDir(victim); len(entries) != 0 {
		t.Fatalf("room state written into victim dir: %v", entries)
	}
}

func TestRoomsave1288TargetSymlinkReplacedNotFollowed(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "rooms")
	s := NewStore(dir)
	if err := s.Create(testRoom()); err != nil {
		t.Fatal(err)
	}
	victim := filepath.Join(base, "victim.json")
	if err := os.WriteFile(victim, []byte("sentinel"), 0o600); err != nil {
		t.Fatal(err)
	}
	meta := filepath.Join(dir, "plan.json")
	if err := os.Remove(meta); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, meta); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if err := s.Save(testRoom(), nil); err != nil {
		t.Fatalf("save over target symlink: %v", err)
	}
	if data, err := os.ReadFile(victim); err != nil || string(data) != "sentinel" {
		t.Fatalf("victim file followed/overwritten: %q err=%v", data, err)
	}
	if info, err := os.Lstat(meta); err != nil || !info.Mode().IsRegular() {
		t.Fatalf("meta not replaced with regular file: mode=%v err=%v", info.Mode(), err)
	}
}

func TestRoomsave1288SymlinkedAncestorAndAbsentPreserved(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "real")
	if err := os.Mkdir(real, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "data")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	s := NewStore(filepath.Join(link, "rooms"))
	if entries, err := s.ListEntries(); err != nil || len(entries) != 0 {
		t.Fatalf("absent dir list: entries=%v err=%v, want empty/nil", entries, err)
	}
	if _, _, err := s.Get("plan"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("absent dir get: err=%v, want ErrNotFound", err)
	}
	if err := s.Create(testRoom()); err != nil {
		t.Fatalf("create under symlinked ancestor: %v", err)
	}
	if _, _, err := s.Get("plan"); err != nil {
		t.Fatalf("get under symlinked ancestor: %v", err)
	}
}
