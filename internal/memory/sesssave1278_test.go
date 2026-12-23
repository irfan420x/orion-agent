package memory

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// sesssave1278: a symlinked session data dir must not redirect the
// session-memory saver outside the intended dir (CreateTemp+Rename
// class, sidesave1268..rulessave1277). Construction, Append, Read and
// Clear all refuse a symlinked/non-dir final dir; callers fail open
// (extraction disabled).
func TestSessionSaveSymlinkDir1278(t *testing.T) {
	t.Run("symlink dir refused at open, nothing outside", func(t *testing.T) {
		base := t.TempDir()
		outside := filepath.Join(base, "outside")
		if err := os.MkdirAll(outside, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(outside, sessionMemoryFileName), []byte("planted\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(base, "data")
		if err := os.Symlink(outside, link); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}
		if _, err := NewSessionLog(link); err == nil {
			t.Fatal("NewSessionLog through symlink dir succeeded; want refusal")
		}
		got, err := os.ReadFile(filepath.Join(outside, sessionMemoryFileName))
		if err != nil || string(got) != "planted\n" {
			t.Fatalf("outside file touched: %q err=%v", got, err)
		}
		if _, err := os.Stat(filepath.Join(outside, sessionMemoryFileName+".lock")); !os.IsNotExist(err) {
			t.Fatalf("lock file created outside: err=%v", err)
		}
	})

	t.Run("dir swapped to symlink after open refused on append read clear", func(t *testing.T) {
		base := t.TempDir()
		dir := filepath.Join(base, "data")
		l, err := NewSessionLog(dir)
		if err != nil {
			t.Fatal(err)
		}
		if err := l.Append("first"); err != nil {
			t.Fatal(err)
		}
		outside := filepath.Join(base, "outside")
		if err := os.MkdirAll(outside, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(outside, sessionMemoryFileName), []byte("planted\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(dir, filepath.Join(base, "data-real")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, dir); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}
		if err := l.Append("second"); err == nil {
			t.Fatal("Append through swapped symlink dir succeeded; want refusal")
		}
		if _, err := l.Read(); err == nil {
			t.Fatal("Read through swapped symlink dir succeeded; want refusal")
		}
		if err := l.Clear(); err == nil {
			t.Fatal("Clear through swapped symlink dir succeeded; want refusal")
		}
		got, err := os.ReadFile(filepath.Join(outside, sessionMemoryFileName))
		if err != nil || string(got) != "planted\n" {
			t.Fatalf("outside file touched: %q err=%v", got, err)
		}
	})

	t.Run("target file symlink replaced, victim untouched", func(t *testing.T) {
		base := t.TempDir()
		dir := filepath.Join(base, "data")
		l, err := NewSessionLog(dir)
		if err != nil {
			t.Fatal(err)
		}
		victim := filepath.Join(base, "victim.md")
		if err := os.WriteFile(victim, []byte("victim\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(victim, l.Path()); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}
		if err := l.Append("entry"); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(victim)
		if err != nil || string(got) != "victim\n" {
			t.Fatalf("victim touched: %q err=%v", got, err)
		}
		info, err := os.Lstat(l.Path())
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
			t.Fatalf("landed file mode=%v err=%v; want regular 0600", info.Mode(), err)
		}
	})

	t.Run("absent dir created and saves 0600", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "a", "data")
		l, err := NewSessionLog(dir)
		if err != nil {
			t.Fatal(err)
		}
		if err := l.Append("hello"); err != nil {
			t.Fatal(err)
		}
		got, err := l.Read()
		if err != nil || !strings.Contains(got, "hello") {
			t.Fatalf("read back %q err=%v", got, err)
		}
		info, err := os.Stat(l.Path())
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("mode=%v err=%v; want 0600", info.Mode(), err)
		}
	})

	t.Run("non-dir refused", func(t *testing.T) {
		base := t.TempDir()
		file := filepath.Join(base, "data")
		if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := NewSessionLog(file); err == nil {
			t.Fatal("NewSessionLog on regular file succeeded; want refusal")
		}
	})
}
