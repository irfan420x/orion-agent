package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// jctlpath1254: journalTurnLog bare-execed "journalctl", so a
// process PATH without /usr/bin+/bin (or with only a relative
// entry) made the stats journal source unavailable, although
// journalctl sits at its system location.
func TestJournalctlPath1254SystemFallback(t *testing.T) {
	writeFake := func(dir, marker string) string {
		t.Helper()
		p := filepath.Join(dir, "journalctl")
		script := "#!/bin/sh\necho 'turn usage " + marker + "'\n"
		if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}

	sysDir := t.TempDir()
	sysFake := writeFake(sysDir, "1254-system")
	oldPaths := journalctlSystemPaths1254
	journalctlSystemPaths1254 = []string{sysFake}
	defer func() { journalctlSystemPaths1254 = oldPaths }()

	// Restricted PATH: no system dirs at all.
	emptyDir := t.TempDir()
	t.Setenv("PATH", emptyDir)
	rc, _, err := journalTurnLog()
	if err != nil {
		t.Fatalf("journal under restricted PATH: %v, want system fallback", err)
	}
	out, _ := io.ReadAll(rc)
	rc.Close()
	if !strings.Contains(string(out), "1254-system") {
		t.Fatalf("journal output %q, want system journalctl output", out)
	}

	// Relative PATH entry with a planted journalctl: the planted
	// binary must never run; the system fallback wins.
	plantDir := t.TempDir()
	writeFake(plantDir, "1254-planted")
	t.Chdir(plantDir)
	t.Setenv("PATH", ".")
	rc, _, err = journalTurnLog()
	if err != nil {
		t.Fatalf("journal under relative PATH: %v, want system fallback", err)
	}
	out, _ = io.ReadAll(rc)
	rc.Close()
	if strings.Contains(string(out), "planted") || !strings.Contains(string(out), "1254-system") {
		t.Fatalf("journal output %q, want system journalctl, never planted", out)
	}

	// Missing everywhere: still an honest error, never a
	// guessed binary.
	journalctlSystemPaths1254 = []string{filepath.Join(emptyDir, "journalctl")}
	t.Setenv("PATH", emptyDir)
	if _, _, err := journalTurnLog(); err == nil {
		t.Fatal("journal with no journalctl anywhere succeeded, want error")
	}
}
