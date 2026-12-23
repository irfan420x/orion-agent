package tools

import (
	"os"
	"path/filepath"
	"testing"
)

// relpath1238: a relative PATH entry ("." or "bin") must never
// resolve a bare name against the daemon cwd — Go's exec.LookPath
// refuses that shape (ErrDot); the hand-rolled env-PATH walk must
// fail closed the same way it already skips empty entries.
func TestLookPathInEnvRelativeEntry1238(t *testing.T) {
	cwd := t.TempDir()
	t.Chdir(cwd)
	plant := func(dir string) {
		t.Helper()
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "fakebin1238"), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	plant(cwd)                       // ./fakebin1238 via "." entry
	plant(filepath.Join(cwd, "bin")) // bin/fakebin1238 via "bin" entry

	for _, pathVal := range []string{".", "bin", ".:bin", "bin:."} {
		if got, err := lookPathInEnv1227("fakebin1238", []string{"PATH=" + pathVal}); err == nil {
			t.Errorf("PATH=%q resolved %q, want not-found (cwd-relative entry must be skipped)", pathVal, got)
		}
	}

	// Absolute entries still resolve, and win over a relative entry
	// listed first.
	abs := t.TempDir()
	plant(abs)
	want := filepath.Join(abs, "fakebin1238")
	for _, pathVal := range []string{abs, ".:" + abs, "bin:" + abs} {
		got, err := lookPathInEnv1227("fakebin1238", []string{"PATH=" + pathVal})
		if err != nil || got != want {
			t.Errorf("PATH=%q = %q, %v; want %q", pathVal, got, err, want)
		}
	}
}
