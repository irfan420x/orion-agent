package budget

import (
	"os"
	"path/filepath"
	"testing"
)

// budgetsave1273: writeBudgetFileAtomic did MkdirAll(dir) +
// CreateTemp(dir) + Rename with no symlink check, so a planted
// symlink at the budget dir landed budget.json in the resolved
// target, outside the intended dir (same class as
// sidesave1268/inboxsave1270/allowallsave1271/pollsave1272). The
// saver must refuse a symlinked/non-dir dir as landed=false into
// the caller's fail-open leg (ops stay pending, error returned,
// in-memory usage kept). A symlinked target file is already safe
// by rename semantics — pinned, not changed.
func TestWriteBudgetFileAtomicSymlinkDir1273(t *testing.T) {
	data := []byte("{\"version\":1}\n")

	t.Run("symlink dir writes nothing outside", func(t *testing.T) {
		base := t.TempDir()
		outside := filepath.Join(base, "outside")
		if err := os.MkdirAll(outside, 0o700); err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(base, "data")
		if err := os.Symlink(outside, dir); err != nil {
			t.Fatal(err)
		}
		landed, err := writeBudgetFileAtomic(filepath.Join(dir, "budget.json"), data)
		if err == nil {
			t.Fatal("symlinked dir: write succeeded, want refusal error")
		}
		if landed {
			t.Fatal("symlinked dir: landed=true, want false (nothing written)")
		}
		entries, rerr := os.ReadDir(outside)
		if rerr != nil {
			t.Fatal(rerr)
		}
		if len(entries) != 0 {
			t.Fatalf("symlink target not empty after refused write: %v", entries)
		}
	})

	t.Run("target file symlink replaced victim untouched", func(t *testing.T) {
		base := t.TempDir()
		victim := filepath.Join(base, "victim")
		if err := os.WriteFile(victim, []byte("victim\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(base, "data")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "budget.json")
		if err := os.Symlink(victim, path); err != nil {
			t.Fatal(err)
		}
		landed, err := writeBudgetFileAtomic(path, data)
		if err != nil {
			t.Fatalf("real dir with symlinked target file: write failed: %v", err)
		}
		if landed {
			t.Fatal("clean write: landed=true, want false (landed only on post-rename dir-sync failure)")
		}
		raw, err := os.ReadFile(victim)
		if err != nil {
			t.Fatal(err)
		}
		if string(raw) != "victim\n" {
			t.Fatalf("victim overwritten through target symlink: %q", raw)
		}
		if info, err := os.Lstat(path); err != nil {
			t.Fatal(err)
		} else if !info.Mode().IsRegular() {
			t.Fatalf("budget path mode = %v, want regular file (link replaced)", info.Mode())
		}
	})

	t.Run("real dir writes 0600 no temp leftovers", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "budget.json")
		if _, err := writeBudgetFileAtomic(path, data); err != nil {
			t.Fatalf("real dir: write failed: %v", err)
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if string(raw) != string(data) {
			t.Fatalf("budget file = %q, want %q", raw, data)
		}
		if fi, err := os.Stat(path); err != nil {
			t.Fatal(err)
		} else if fi.Mode().Perm() != 0o600 {
			t.Fatalf("budget file mode = %o, want 0600", fi.Mode().Perm())
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 1 || entries[0].Name() != "budget.json" {
			t.Fatalf("dir entries = %v, want only budget.json (no temp leftovers)", entries)
		}
	})

	t.Run("absent dir created and file written", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "nested", "data")
		path := filepath.Join(dir, "budget.json")
		if _, err := writeBudgetFileAtomic(path, data); err != nil {
			t.Fatalf("absent dir: write failed: %v", err)
		}
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("budget file not written into created dir: %v", err)
		}
	})

	t.Run("non-dir at dir path refuses", func(t *testing.T) {
		base := t.TempDir()
		dir := filepath.Join(base, "data")
		if err := os.WriteFile(dir, []byte("file\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		landed, err := writeBudgetFileAtomic(filepath.Join(dir, "budget.json"), data)
		if err == nil {
			t.Fatal("regular file at dir path: write succeeded, want refusal error")
		}
		if landed {
			t.Fatal("regular file at dir path: landed=true, want false")
		}
	})
}
