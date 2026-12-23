package core

// persclean1313: trailing-slash/dot spelling bypass of the
// personality1311 data-dir refusal. loadPersonality Lstat'ed the
// raw dir spelling; Lstat("link/") and Lstat("link/.") report the
// target directory, so a symlinked data dir spelled that way
// (cfg.DataDir is passed verbatim; config validation only checks
// non-empty + absolute) loaded outside personality.md into the
// system prompt. The cleaned spelling must refuse exactly like
// the plain spelling; real dirs, ancestor symlinks and absent
// dirs keep their semantics under any spelling.

import (
	"os"
	"path/filepath"
	"testing"
)

func persclean1313LinkedDir(t *testing.T) string {
	t.Helper()
	real := t.TempDir()
	if err := os.WriteFile(filepath.Join(real, personalityFileName), []byte("linked voice"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "data")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	return link
}

func TestPersclean1313SymlinkedDataDirTrailingSlashRefused(t *testing.T) {
	link := persclean1313LinkedDir(t)
	for _, spelling := range []string{link + "/", link + "//"} {
		if got := loadPersonality(spelling); got != defaultPersonality {
			t.Fatalf("symlinked dataDir spelled %q: got %q, want default", spelling, got)
		}
	}
}

func TestPersclean1313SymlinkedDataDirDotSpellingRefused(t *testing.T) {
	link := persclean1313LinkedDir(t)
	for _, spelling := range []string{link + "/.", link + "/./"} {
		if got := loadPersonality(spelling); got != defaultPersonality {
			t.Fatalf("symlinked dataDir spelled %q: got %q, want default", spelling, got)
		}
	}
}

func TestPersclean1313RealDirSpellingPreserved(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, personalityFileName), []byte("regular voice"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, spelling := range []string{dir + "/", dir + "/.", dir + "/./"} {
		if got := loadPersonality(spelling); got != "regular voice" {
			t.Fatalf("real dataDir spelled %q: got %q, want %q", spelling, got, "regular voice")
		}
	}
}

func TestPersclean1313AncestorSymlinkSpellingPreserved(t *testing.T) {
	base := t.TempDir()
	data := filepath.Join(base, "real", "data")
	if err := os.MkdirAll(data, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(data, personalityFileName), []byte("ancestor voice"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(filepath.Join(base, "real"), link); err != nil {
		t.Fatal(err)
	}
	spelling := filepath.Join(link, "data") + "/"
	if got := loadPersonality(spelling); got != "ancestor voice" {
		t.Fatalf("ancestor symlink spelled %q: got %q, want %q", spelling, got, "ancestor voice")
	}
}

func TestPersclean1313AbsentDirSpellingPreserved(t *testing.T) {
	absent := filepath.Join(t.TempDir(), "does-not-exist")
	for _, spelling := range []string{absent + "/", absent + "/."} {
		if got := loadPersonality(spelling); got != defaultPersonality {
			t.Fatalf("absent dataDir spelled %q: got %q, want default", spelling, got)
		}
	}
}
