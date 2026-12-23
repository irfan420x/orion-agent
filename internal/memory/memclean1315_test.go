package memory

import (
	"os"
	"path/filepath"
	"testing"
)

// memclean1315: Clean batch for the internal/memory saver helpers
// (sesssave1278/typedsave1279/filesave1280). Each helper Lstat'ed the
// raw spelling; Lstat("link/") and Lstat("link/.") report the target
// directory, skipping the symlink refusal. NewSessionLog and
// NewFileStore take dataDir verbatim, so the spelling is reachable
// from config; the typed memories dir is Join-built, so its leg is
// defence-in-depth at the helper contract (defclean1314 precedent).

func memclean1315Link(t *testing.T) (link, target string) {
	t.Helper()
	target = t.TempDir()
	link = filepath.Join(t.TempDir(), "data")
	if err := os.Symlink(target, link); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	return link, target
}

func TestMemclean1315SessionSpellingRefused(t *testing.T) {
	link, _ := memclean1315Link(t)
	for _, spelling := range []string{link + "/", link + "/.", link + "//"} {
		if _, err := NewSessionLog(spelling); err == nil {
			t.Fatalf("NewSessionLog(%q) nil error, want symlink refusal", spelling)
		}
	}
}

func TestMemclean1315FileStoreSpellingRefused(t *testing.T) {
	link, _ := memclean1315Link(t)
	for _, spelling := range []string{link + "/", link + "/.", link + "//"} {
		if _, err := NewFileStore(spelling); err == nil {
			t.Fatalf("NewFileStore(%q) nil error, want symlink refusal", spelling)
		}
	}
}

func TestMemclean1315TypedHelperSpellingRefused(t *testing.T) {
	link, _ := memclean1315Link(t)
	for _, spelling := range []string{link + "/", link + "/.", link + "//"} {
		if err := checkMemoriesDir(spelling); err == nil {
			t.Fatalf("checkMemoriesDir(%q) nil, want symlink refusal", spelling)
		}
	}
}

func TestMemclean1315Preserved(t *testing.T) {
	real := t.TempDir()
	// Real dir spelled trailing-slash/dot still opens.
	if _, err := NewSessionLog(real + "/"); err != nil {
		t.Fatalf("NewSessionLog(real/) = %v, want nil", err)
	}
	if _, err := NewFileStore(real + "/."); err != nil {
		t.Fatalf("NewFileStore(real/.) = %v, want nil", err)
	}
	if err := checkMemoriesDir(real + "/"); err != nil {
		t.Fatalf("checkMemoriesDir(real/) = %v, want nil", err)
	}
	// Absent-dir semantics unchanged (helpers allow absent; the
	// constructors create it).
	absent := filepath.Join(t.TempDir(), "absent")
	if err := checkSessionDir(absent + "/"); err != nil {
		t.Fatalf("checkSessionDir(absent/) = %v, want nil", err)
	}
	if err := checkFileStoreDir(absent+"/", false); err != nil {
		t.Fatalf("checkFileStoreDir(absent/, false) = %v, want nil", err)
	}
	if err := checkMemoriesDir(absent + "/."); err != nil {
		t.Fatalf("checkMemoriesDir(absent/.) = %v, want nil", err)
	}
	// Symlinked ancestor above the final dir still allowed.
	ancestor := filepath.Join(t.TempDir(), "linkparent")
	if err := os.Symlink(real, ancestor); err != nil {
		t.Fatal(err)
	}
	if _, err := NewSessionLog(ancestor + "/sub/."); err != nil {
		t.Fatalf("NewSessionLog(ancestor-link/sub/.) = %v, want nil", err)
	}
	if err := checkMemoriesDir(ancestor + "/sub/."); err != nil {
		t.Fatalf("checkMemoriesDir(ancestor-link/sub/.) = %v, want nil", err)
	}
}
