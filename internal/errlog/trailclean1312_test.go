package errlog

// trailclean1312: Vega residual on errlog1308 (verdict
// fdb07c47, scope extended at her ask) — checkErrlogDir
// Lstat'ed the raw spelling, and Lstat("link/") /
// Lstat("link/.") report the target directory, so a symlinked
// data dir spelled with a trailing slash or dot component
// (cfg.DataDir is stored verbatim) skipped the refusal. The
// helper must Clean before Lstat, while a real dir spelled
// the same way keeps working.

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTrailclean1312SymlinkDataDirTrailingSpellingsRefused(t *testing.T) {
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
	for _, spelling := range []string{dir + "/", dir + "/.", dir + "/./"} {
		l, err := Open(spelling, Options{DedupeWindow: -1})
		if err == nil {
			_ = l.Close()
			t.Fatalf("Open(%q) through symlinked data dir succeeded, want refusal", spelling)
		}
		entries, err := ReadTail(spelling, 10, Filter{})
		if err == nil {
			t.Fatalf("ReadTail(%q) returned %d entries, want refusal", spelling, len(entries))
		}
	}
}

func TestTrailclean1312RealDataDirTrailingSlashPreserved(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	l, err := Open(dir+"/", Options{DedupeWindow: -1})
	if err != nil {
		t.Fatalf("Open(real data dir with trailing slash): %v", err)
	}
	if err := l.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}
