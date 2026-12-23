package selfheal

import (
	"os"
	"path/filepath"
	"testing"
)

// healsave1274: saveCrashState did CreateTemp(dir) + Rename with no
// symlink check, so a planted symlink at the data dir landed the
// crash-state file in the resolved target, outside the intended dir
// (same class as sidesave1268/inboxsave1270/allowallsave1271/
// pollsave1272/budgetsave1273). The saver must refuse a
// symlinked/non-dir dir with an error into the callers' fail-open
// leg (error returned, daemon logs and continues, startup never
// blocked). A symlinked target file is already safe by rename
// semantics — pinned, not changed. Absent dir errored before (no
// MkdirAll in this saver) — pinned, not changed.
func TestSaveCrashStateSymlinkDir1274(t *testing.T) {
	st := crashState{Streak: 3, LastStart: 1700000000}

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
		if err := saveCrashState(filepath.Join(dir, "crash-state"), st); err == nil {
			t.Fatal("symlinked dir: save succeeded, want refusal error")
		}
		entries, rerr := os.ReadDir(outside)
		if rerr != nil {
			t.Fatal(rerr)
		}
		if len(entries) != 0 {
			t.Fatalf("symlink target not empty after refused save: %v", entries)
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
		path := filepath.Join(dir, "crash-state")
		if err := os.Symlink(victim, path); err != nil {
			t.Fatal(err)
		}
		if err := saveCrashState(path, st); err != nil {
			t.Fatalf("target-file symlink: save failed: %v", err)
		}
		got, err := os.ReadFile(victim)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != "victim\n" {
			t.Fatalf("victim overwritten through target symlink: %q", got)
		}
		if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
			t.Fatalf("saved path is not a regular file: %v %v", info, err)
		}
		if loaded := loadCrashState(path); loaded.Streak != st.Streak {
			t.Fatalf("round-trip streak = %d, want %d", loaded.Streak, st.Streak)
		}
	})

	t.Run("real dir saves 0600", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "data")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "crash-state")
		if err := saveCrashState(path, st); err != nil {
			t.Fatalf("real dir: save failed: %v", err)
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("saved mode = %o, want 600", info.Mode().Perm())
		}
		if loaded := loadCrashState(path); loaded.Streak != st.Streak || loaded.LastStart != st.LastStart {
			t.Fatalf("round-trip = %+v, want streak/last_start of %+v", loaded, st)
		}
	})

	t.Run("absent dir errors", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "missing", "crash-state")
		if err := saveCrashState(path, st); err == nil {
			t.Fatal("absent dir: save succeeded, want error (no MkdirAll in this saver)")
		}
	})

	t.Run("non-dir errors", func(t *testing.T) {
		base := t.TempDir()
		dir := filepath.Join(base, "data")
		if err := os.WriteFile(dir, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := saveCrashState(filepath.Join(dir, "crash-state"), st); err == nil {
			t.Fatal("non-dir: save succeeded, want error")
		}
	})
}
