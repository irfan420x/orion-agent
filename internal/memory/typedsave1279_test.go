package memory

import (
	"os"
	"path/filepath"
	"testing"
)

// typedsave1279: a symlinked <dataDir>/memories dir must not
// redirect the typed-memory saver outside the intended dir
// (CreateTemp+Rename class, sidesave1268..sesssave1278).
// Construction, Save, Load, List and Delete all refuse a
// symlinked/non-dir memories dir; callers fail open (typed recall
// disabled, memory_v2.go wireMemoryV2).
func TestTypedSaveSymlinkDir1279(t *testing.T) {
	m := TypedMemory{Name: "Favourite editor", Description: "Prefers Zed", Type: TypeUser, Body: "Zed for Go."}

	t.Run("planted symlink memories refused at open, nothing outside", func(t *testing.T) {
		base := t.TempDir()
		dataDir := filepath.Join(base, "data")
		outside := filepath.Join(base, "outside")
		if err := os.MkdirAll(dataDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(outside, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(dataDir, memoriesDirName)); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}
		if _, err := NewTypedStore(dataDir); err == nil {
			t.Fatal("NewTypedStore through symlink memories dir succeeded; want refusal")
		}
		entries, err := os.ReadDir(outside)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Fatalf("files created outside: %v", entries)
		}
	})

	t.Run("memories swapped to symlink after open refused on save load list delete", func(t *testing.T) {
		base := t.TempDir()
		dataDir := filepath.Join(base, "data")
		s, err := NewTypedStore(dataDir)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Save(m); err != nil {
			t.Fatal(err)
		}
		outside := filepath.Join(base, "outside")
		if err := os.MkdirAll(outside, 0o700); err != nil {
			t.Fatal(err)
		}
		planted := filepath.Join(outside, "favourite-editor.md")
		if err := os.WriteFile(planted, []byte("planted\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		memories := filepath.Join(dataDir, memoriesDirName)
		if err := os.Rename(memories, filepath.Join(dataDir, "memories-real")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, memories); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}
		if err := s.Save(m); err == nil {
			t.Fatal("Save through swapped symlink memories dir succeeded; want refusal")
		}
		if _, _, err := s.Load(m.Name); err == nil {
			t.Fatal("Load through swapped symlink memories dir succeeded; want refusal")
		}
		if _, err := s.List(); err == nil {
			t.Fatal("List through swapped symlink memories dir succeeded; want refusal")
		}
		if err := s.Delete(m.Name); err == nil {
			t.Fatal("Delete through swapped symlink memories dir succeeded; want refusal")
		}
		got, err := os.ReadFile(planted)
		if err != nil || string(got) != "planted\n" {
			t.Fatalf("outside file touched: %q err=%v", got, err)
		}
	})

	t.Run("symlinked target file replaced, never followed", func(t *testing.T) {
		base := t.TempDir()
		dataDir := filepath.Join(base, "data")
		s, err := NewTypedStore(dataDir)
		if err != nil {
			t.Fatal(err)
		}
		victim := filepath.Join(base, "victim.md")
		if err := os.WriteFile(victim, []byte("victim\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(dataDir, memoriesDirName, "favourite-editor.md")
		if err := os.Symlink(victim, target); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}
		if err := s.Save(m); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(victim)
		if err != nil || string(got) != "victim\n" {
			t.Fatalf("symlink target followed and overwritten: %q err=%v", got, err)
		}
		info, err := os.Lstat(target)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			t.Fatal("target still a symlink after save; want replaced regular file")
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("saved file mode %o; want 600", info.Mode().Perm())
		}
	})
}
