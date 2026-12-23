//go:build linux

package tools

// prlimitpath1252: resolvePrlimitPath used exec.LookPath on the
// daemon PATH only. A restricted daemon PATH (no /usr/bin, /bin)
// or a relative-only entry (LookPath ErrDot) failed resolution,
// so shell_exec/code_exec ran without the F-21 spawn task bound.
// findBwrap already falls back to system locations for this
// shape; prlimit must too — but a relative PATH entry must never
// shadow the system binary, and a non-executable fallback file
// must not count as resolved.

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPrlimitPath1252SystemFallback(t *testing.T) {
	if _, err := os.Stat("/usr/bin/prlimit"); err != nil {
		t.Skip("/usr/bin/prlimit absent on this host")
	}
	origPath := os.Getenv("PATH")
	defer func() {
		_ = os.Setenv("PATH", origPath)
		resetPrlimitResolutionForTest()
	}()

	// Restricted PATH: no prlimit anywhere on it.
	resetPrlimitResolutionForTest()
	if err := os.Setenv("PATH", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	got, err := resolvePrlimitPath()
	if err != nil {
		t.Fatalf("resolve under restricted PATH = %v, want system fallback", err)
	}
	if got != "/usr/bin/prlimit" && got != "/bin/prlimit" {
		t.Fatalf("resolve under restricted PATH = %q, want /usr/bin/prlimit or /bin/prlimit", got)
	}

	// Relative PATH entry holding an executable prlimit must not
	// shadow: resolution still lands on the system binary.
	rel := "prlimitpath1252-rel"
	if err := os.Mkdir(rel, 0o755); err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(rel)
	if err := os.WriteFile(filepath.Join(rel, "prlimit"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	resetPrlimitResolutionForTest()
	if err := os.Setenv("PATH", rel); err != nil {
		t.Fatal(err)
	}
	got, err = resolvePrlimitPath()
	if err != nil {
		t.Fatalf("resolve under relative PATH = %v, want system fallback", err)
	}
	if got != "/usr/bin/prlimit" && got != "/bin/prlimit" {
		t.Fatalf("resolve under relative PATH = %q, want system prlimit (relative entry shadowed)", got)
	}

	// Non-executable fallback candidates do not resolve, and the
	// failure is not cached (census-13 leg, kept hermetic via
	// the fallback seam).
	dir := t.TempDir()
	fake := filepath.Join(dir, "prlimit")
	if err := os.WriteFile(fake, []byte("not executable\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	origFallback := prlimitSystemPaths1252
	defer func() { prlimitSystemPaths1252 = origFallback }()
	prlimitSystemPaths1252 = []string{fake}
	resetPrlimitResolutionForTest()
	if err := os.Setenv("PATH", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if _, err := resolvePrlimitPath(); err == nil {
		t.Fatal("resolve with only non-executable fallback = nil error, want failure")
	}
	if err := os.Chmod(fake, 0o755); err != nil {
		t.Fatal(err)
	}
	got, err = resolvePrlimitPath()
	if err != nil {
		t.Fatalf("resolve after fallback became executable = %v (failure was cached)", err)
	}
	if got != fake {
		t.Fatalf("resolve = %q, want fallback %q", got, fake)
	}
}
