package memory

import (
	"os"
	"path/filepath"
	"testing"
)

// filesave1280: a planted symlink at the FileStore data dir must
// not let memory.json (or its lock) land in the symlink target.
// Same CreateTemp+Rename escape class as sidesave1268..typedsave1279.
func TestFileStoreSymlinkDir1280(t *testing.T) {
	t.Run("planted symlink dir refused at open", func(t *testing.T) {
		base := t.TempDir()
		victim := filepath.Join(base, "victim")
		if err := os.MkdirAll(victim, 0o700); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(base, "data")
		if err := os.Symlink(victim, link); err != nil {
			t.Fatal(err)
		}
		s, err := NewFileStore(link)
		if err == nil {
			_ = s.AddFact("k", "v")
			_ = s.Close()
			t.Fatalf("NewFileStore(symlink dir) succeeded; want refusal")
		}
		for _, name := range []string{memoryFileName, memoryFileName + ".lock"} {
			if _, err := os.Lstat(filepath.Join(victim, name)); !os.IsNotExist(err) {
				t.Errorf("victim %s exists (err=%v); write escaped through symlink dir", name, err)
			}
		}
	})

	t.Run("dir swapped for symlink after open refused on save", func(t *testing.T) {
		base := t.TempDir()
		dir := filepath.Join(base, "data")
		s, err := NewFileStore(dir)
		if err != nil {
			t.Fatalf("NewFileStore: %v", err)
		}
		victim := filepath.Join(base, "victim")
		if err := os.MkdirAll(victim, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(dir, filepath.Join(base, "data-real")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(victim, dir); err != nil {
			t.Fatal(err)
		}
		if err := s.AddFact("k", "v"); err == nil {
			t.Fatalf("AddFact after dir swap succeeded; want refusal")
		}
		for _, name := range []string{memoryFileName, memoryFileName + ".lock"} {
			if _, err := os.Lstat(filepath.Join(victim, name)); !os.IsNotExist(err) {
				t.Errorf("victim %s exists (err=%v); write escaped through swapped symlink dir", name, err)
			}
		}
	})

	t.Run("symlinked target file replaced, victim untouched", func(t *testing.T) {
		base := t.TempDir()
		victim := filepath.Join(base, "victim.json")
		seed := []byte("{\"version\":1,\"facts\":[],\"messages\":[]}\n")
		if err := os.WriteFile(victim, seed, 0o600); err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(base, "data")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(victim, filepath.Join(dir, memoryFileName)); err != nil {
			t.Fatal(err)
		}
		s, err := NewFileStore(dir)
		if err != nil {
			t.Fatalf("NewFileStore: %v", err)
		}
		if err := s.AddFact("k", "v"); err != nil {
			t.Fatalf("AddFact: %v", err)
		}
		if err := s.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		got, err := os.ReadFile(victim)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != string(seed) {
			t.Errorf("victim file rewritten through target symlink: %q", got)
		}
		info, err := os.Lstat(filepath.Join(dir, memoryFileName))
		if err != nil {
			t.Fatal(err)
		}
		if !info.Mode().IsRegular() {
			t.Errorf("memory.json mode %v; want regular file replacing the link", info.Mode())
		}
	})

	t.Run("symlinked ancestor still allowed", func(t *testing.T) {
		base := t.TempDir()
		real := filepath.Join(base, "real")
		if err := os.MkdirAll(real, 0o700); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(base, "link")
		if err := os.Symlink(real, link); err != nil {
			t.Fatal(err)
		}
		s, err := NewFileStore(filepath.Join(link, "data"))
		if err != nil {
			t.Fatalf("NewFileStore under symlinked ancestor: %v", err)
		}
		if err := s.AddFact("k", "v"); err != nil {
			t.Fatalf("AddFact: %v", err)
		}
		if err := s.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		if _, err := os.Lstat(filepath.Join(real, "data", memoryFileName)); err != nil {
			t.Errorf("memory.json not under resolved ancestor: %v", err)
		}
	})
}
