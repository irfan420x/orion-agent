package messaging

import (
	"os"
	"path/filepath"
	"testing"
)

// pollsave1272: persistOffset did MkdirAll(dir) + CreateTemp(dir) +
// Rename with no symlink check, so a planted symlink at the data dir
// landed telegram-offset in the resolved target, outside the
// intended dir (same class as sidesave1268/allowallsave1271). The
// saver must refuse a symlinked/non-dir data dir into the caller's
// fail-open leg (error returned, offset stays in-memory, logged
// loudly, replay-safe). A symlinked target file is already safe by
// rename semantics — pinned, not changed.
func TestPersistOffsetSymlinkDir1272(t *testing.T) {
	t.Run("symlink data dir writes nothing outside", func(t *testing.T) {
		base := t.TempDir()
		outside := filepath.Join(base, "outside")
		if err := os.MkdirAll(outside, 0o700); err != nil {
			t.Fatal(err)
		}
		dataDir := filepath.Join(base, "data")
		if err := os.Symlink(outside, dataDir); err != nil {
			t.Fatal(err)
		}
		err := persistOffset(filepath.Join(dataDir, OffsetStateFileName), 4242, []int64{4245})
		if err == nil {
			t.Fatal("symlinked data dir: persist succeeded, want refusal error")
		}
		if _, serr := os.Lstat(filepath.Join(outside, OffsetStateFileName)); !os.IsNotExist(serr) {
			t.Fatalf("offset file escaped into symlink target: lstat err = %v, want not-exist", serr)
		}
		entries, rerr := os.ReadDir(outside)
		if rerr != nil {
			t.Fatal(rerr)
		}
		if len(entries) != 0 {
			t.Fatalf("symlink target not empty after refused persist: %v", entries)
		}
	})

	t.Run("target file symlink replaced victim untouched", func(t *testing.T) {
		base := t.TempDir()
		victim := filepath.Join(base, "victim")
		if err := os.WriteFile(victim, []byte("victim\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		dataDir := filepath.Join(base, "data")
		if err := os.MkdirAll(dataDir, 0o700); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dataDir, OffsetStateFileName)
		if err := os.Symlink(victim, path); err != nil {
			t.Fatal(err)
		}
		if err := persistOffset(path, 4242, nil); err != nil {
			t.Fatalf("real dir with symlinked target file: persist failed: %v", err)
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
			t.Fatalf("state path mode = %v, want regular file (link replaced)", info.Mode())
		}
	})

	t.Run("real dir writes 0600 watermark no temp leftovers", func(t *testing.T) {
		dataDir := t.TempDir()
		path := filepath.Join(dataDir, OffsetStateFileName)
		if err := persistOffset(path, 4242, []int64{4245}); err != nil {
			t.Fatalf("real dir: persist failed: %v", err)
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := string(raw); got != "4242\n4245\n" {
			t.Fatalf("offset file = %q, want %q", got, "4242\n4245\n")
		}
		if fi, err := os.Stat(path); err != nil {
			t.Fatal(err)
		} else if fi.Mode().Perm() != 0o600 {
			t.Fatalf("state file mode = %o, want 0600", fi.Mode().Perm())
		}
		entries, err := os.ReadDir(dataDir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 1 || entries[0].Name() != OffsetStateFileName {
			t.Fatalf("data dir entries = %v, want only %s (no temp leftovers)", entries, OffsetStateFileName)
		}
	})

	t.Run("absent dir created and watermark written", func(t *testing.T) {
		dataDir := filepath.Join(t.TempDir(), "nested", "data")
		path := filepath.Join(dataDir, OffsetStateFileName)
		if err := persistOffset(path, 4242, nil); err != nil {
			t.Fatalf("absent dir: persist failed: %v", err)
		}
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("offset file not written into created dir: %v", err)
		}
	})

	t.Run("non-dir at data dir path refuses", func(t *testing.T) {
		base := t.TempDir()
		dataDir := filepath.Join(base, "data")
		if err := os.WriteFile(dataDir, []byte("file\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := persistOffset(filepath.Join(dataDir, OffsetStateFileName), 4242, nil); err == nil {
			t.Fatal("regular file at data dir path: persist succeeded, want refusal error")
		}
	})
}
