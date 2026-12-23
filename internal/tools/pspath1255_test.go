package tools

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// pspath1255: listProcsViaPS bare-execed "ps" with the daemon
// PATH verbatim (scrubEnv), so a restricted daemon PATH (no
// /usr/bin+/bin) or a relative-only entry failed the ps leg of
// process_list although ps sits at its system location. Same
// shape as ctlpath1253 (systemctl) / prlimitpath1252.
func TestPsPath1255SystemFallback(t *testing.T) {
	writeFake := func(dir string) {
		t.Helper()
		script := "#!/bin/sh\necho '  PID COMMAND STAT'\necho ' 4242 planted1255 S'\n"
		if err := os.WriteFile(filepath.Join(dir, "ps"), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	hasPlanted := func(procs []procInfo) bool {
		for _, p := range procs {
			if p.comm == "planted1255" {
				return true
			}
		}
		return false
	}

	// Restricted PATH: no system dirs at all. The system ps
	// (/usr/bin/ps or /bin/ps) must still be found.
	emptyDir := t.TempDir()
	t.Setenv("PATH", emptyDir)
	procs, err := listProcsViaPS(context.Background())
	if err != nil {
		t.Fatalf("ps under restricted PATH: %v, want system fallback", err)
	}
	if len(procs) == 0 || hasPlanted(procs) {
		t.Fatalf("ps under restricted PATH returned %+v, want real system ps output", procs)
	}

	// Relative PATH entry with a planted ps: the planted binary
	// must never run; the system fallback wins.
	plantDir := t.TempDir()
	writeFake(plantDir)
	t.Chdir(plantDir)
	t.Setenv("PATH", ".")
	procs, err = listProcsViaPS(context.Background())
	if err != nil {
		t.Fatalf("ps under relative PATH: %v, want system fallback", err)
	}
	if hasPlanted(procs) {
		t.Fatalf("planted ps ran under relative PATH: %+v", procs)
	}

	// Missing everywhere: still an honest error, never a
	// guessed binary.
	oldPaths := psSystemPaths1255
	psSystemPaths1255 = []string{filepath.Join(emptyDir, "ps")}
	defer func() { psSystemPaths1255 = oldPaths }()
	t.Setenv("PATH", emptyDir)
	if _, err := listProcsViaPS(context.Background()); err == nil {
		t.Fatal("ps with no ps anywhere succeeded, want error")
	}
}
