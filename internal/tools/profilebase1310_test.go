package tools

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// profilebase1310: a planted symlink at the app-constructed cache
// base (<cache>/orion) must be refused fail-closed — pre-fix
// MkdirAll no-opped on it and chrome-profile was created/used in
// the link target outside the cache dir.
func TestProfileBase1310SymlinkedBaseRefused(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	elsewhere := t.TempDir()
	if err := os.Symlink(elsewhere, filepath.Join(cache, "orion")); err != nil {
		t.Fatal(err)
	}
	if _, err := persistentBrowserProfileDir565(); err == nil {
		t.Fatal("symlinked cache base accepted, want refusal")
	}
	if _, err := os.Lstat(filepath.Join(elsewhere, "chrome-profile")); !os.IsNotExist(err) {
		t.Fatalf("profile created in link target: %v", err)
	}
}

// profilebase1310: the extract lock path builds the same base and
// creates chrome-profile.lock under it — same refusal, and the
// in-process mu must not stay held after the refusal.
func TestProfileBase1310SymlinkedBaseLockRefused(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	elsewhere := t.TempDir()
	if err := os.Symlink(elsewhere, filepath.Join(cache, "orion")); err != nil {
		t.Fatal(err)
	}
	release, err := lockBrowserExtract565(context.Background())
	if err == nil {
		release()
		t.Fatal("symlinked cache base lock accepted, want refusal")
	}
	if _, err := os.Lstat(filepath.Join(elsewhere, "chrome-profile.lock")); !os.IsNotExist(err) {
		t.Fatalf("lock file created in link target: %v", err)
	}
}

// profilebase1310 pin: a symlinked ANCESTOR (the cache dir itself,
// operator-configured) stays allowed — only the app-constructed
// final base component is refused.
func TestProfileBase1310AncestorSymlinkAllowed(t *testing.T) {
	realCache := t.TempDir()
	linkParent := t.TempDir()
	cacheLink := filepath.Join(linkParent, "cache")
	if err := os.Symlink(realCache, cacheLink); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CACHE_HOME", cacheLink)
	dir, err := persistentBrowserProfileDir565()
	if err != nil {
		t.Fatalf("ancestor symlink refused: %v", err)
	}
	want := filepath.Join(cacheLink, "orion", "chrome-profile")
	if dir != want {
		t.Fatalf("profile = %q, want %q", dir, want)
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		t.Fatalf("profile dir stat = %v, %v", info, err)
	}
}

// profilebase1310 pins: absent base is created as before; a
// non-directory base is refused.
func TestProfileBase1310AbsentAndNonDir(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	dir, err := persistentBrowserProfileDir565()
	if err != nil {
		t.Fatalf("absent base: %v", err)
	}
	if info, err := os.Lstat(filepath.Join(cache, "orion")); err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("base stat = %v, %v; want plain dir", info, err)
	}
	if dir != filepath.Join(cache, "orion", "chrome-profile") {
		t.Fatalf("profile = %q", dir)
	}

	cache2 := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache2)
	if err := os.WriteFile(filepath.Join(cache2, "orion"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := persistentBrowserProfileDir565(); err == nil {
		t.Fatal("non-directory cache base accepted, want refusal")
	}
}
