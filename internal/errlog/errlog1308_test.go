package errlog

import (
	"os"
	"path/filepath"
	"testing"
)

// errlog1308: the errlog dir is the data dir itself; a planted
// symlink there must not redirect errors.log write/rotate/read
// into the link target (saver class, statssave1297 shape).

func TestErrlog1308SymlinkedDataDirOpenRefused(t *testing.T) {
	base := t.TempDir()
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(base, "data")
	if err := os.Symlink(outside, dir); err != nil {
		t.Fatal(err)
	}
	l, err := Open(dir, Options{DedupeWindow: -1})
	if err == nil {
		l.Log("error", "app", "boom failure")
		_ = l.Close()
		t.Fatal("Open through symlinked data dir succeeded, want refusal")
	}
	if _, serr := os.Stat(filepath.Join(outside, fileName)); !os.IsNotExist(serr) {
		t.Fatalf("errors.log created in symlink target (stat err=%v)", serr)
	}
}

func TestErrlog1308SymlinkedDataDirReadTailRefused(t *testing.T) {
	base := t.TempDir()
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	planted := `{"time":"2026-12-23T00:00:00Z","level":"error","component":"app","message":"planted failure"}` + "\n"
	if err := os.WriteFile(filepath.Join(outside, fileName), []byte(planted), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(base, "data")
	if err := os.Symlink(outside, dir); err != nil {
		t.Fatal(err)
	}
	entries, err := ReadTail(dir, 10, Filter{})
	if err == nil {
		t.Fatalf("ReadTail through symlinked data dir returned %d entries, want refusal", len(entries))
	}
	if len(entries) != 0 {
		t.Fatalf("ReadTail returned %d entries from symlink target", len(entries))
	}
}

func TestErrlog1308PostOpenSwapRotateStaysContained(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "data")
	l, err := Open(dir, Options{MaxBytes: 200, MaxFiles: 2, DedupeWindow: -1})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	l.Log("error", "app", "first failure line padding padding padding")
	// Swap the real dir for a symlink to outside, with a victim
	// errors.log.1 rotation would remove/rename over.
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	victim := filepath.Join(outside, fileName+".1")
	if err := os.WriteFile(victim, []byte("victim\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(dir, filepath.Join(base, "data-real")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, dir); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		l.Log("error", "app", "rotate failure line padding padding padding")
	}
	raw, rerr := os.ReadFile(victim)
	if rerr != nil || string(raw) != "victim\n" {
		t.Fatalf("rotation touched symlink target: raw=%q err=%v", raw, rerr)
	}
	if _, serr := os.Stat(filepath.Join(outside, fileName)); !os.IsNotExist(serr) {
		t.Fatalf("errors.log created in symlink target after swap (stat err=%v)", serr)
	}
}

func TestErrlog1308SymlinkedAncestorAndAbsentDirStillWork(t *testing.T) {
	base := t.TempDir()
	realParent := filepath.Join(base, "real")
	if err := os.MkdirAll(realParent, 0o700); err != nil {
		t.Fatal(err)
	}
	linkParent := filepath.Join(base, "link")
	if err := os.Symlink(realParent, linkParent); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(linkParent, "data") // absent, symlinked ancestor
	l, err := Open(dir, Options{DedupeWindow: -1})
	if err != nil {
		t.Fatalf("Open with symlinked ancestor + absent dir: %v", err)
	}
	l.Log("error", "app", "ancestor failure")
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	entries, err := ReadTail(dir, 10, Filter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Message != "ancestor failure" {
		t.Fatalf("ReadTail entries = %+v", entries)
	}
	// Absent dir ReadTail stays empty, not an error.
	entries, err = ReadTail(filepath.Join(base, "missing"), 10, Filter{})
	if err != nil || len(entries) != 0 {
		t.Fatalf("absent ReadTail = %v, %v", entries, err)
	}
}
