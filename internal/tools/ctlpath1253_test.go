package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ctlpath1253: sessionEnvProbe549 bare-execed "systemctl", so a
// daemon PATH without /usr/bin+/bin (or with only a relative
// entry) failed session-env discovery and screenshot refused
// capture, although systemctl sits at its system location.
func TestSystemctlPath1253SystemFallback(t *testing.T) {
	writeFake := func(dir, marker string) string {
		t.Helper()
		p := filepath.Join(dir, "systemctl")
		script := "#!/bin/sh\necho DISPLAY=" + marker + "\n"
		if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}

	sysDir := t.TempDir()
	sysFake := writeFake(sysDir, ":1253-system")
	oldPaths := systemctlSystemPaths1253
	systemctlSystemPaths1253 = []string{sysFake}
	defer func() { systemctlSystemPaths1253 = oldPaths }()

	// Restricted PATH: no system dirs at all.
	emptyDir := t.TempDir()
	t.Setenv("PATH", emptyDir)
	out, err := sessionEnvProbe549(context.Background())
	if err != nil {
		t.Fatalf("probe under restricted PATH: %v, want system fallback", err)
	}
	if !strings.Contains(out, "DISPLAY=:1253-system") {
		t.Fatalf("probe output %q, want system systemctl output", out)
	}

	// Relative PATH entry with a planted systemctl: the planted
	// binary must never run; the system fallback wins.
	plantDir := t.TempDir()
	writeFake(plantDir, ":1253-planted")
	t.Chdir(plantDir)
	t.Setenv("PATH", ".")
	out, err = sessionEnvProbe549(context.Background())
	if err != nil {
		t.Fatalf("probe under relative PATH: %v, want system fallback", err)
	}
	if strings.Contains(out, "planted") || !strings.Contains(out, "DISPLAY=:1253-system") {
		t.Fatalf("probe output %q, want system systemctl, never planted", out)
	}

	// Missing everywhere: still an honest error (discovery stays
	// fail-closed), never a guessed binary.
	systemctlSystemPaths1253 = []string{filepath.Join(emptyDir, "systemctl")}
	t.Setenv("PATH", emptyDir)
	if _, err := sessionEnvProbe549(context.Background()); err == nil {
		t.Fatal("probe with no systemctl anywhere succeeded, want error")
	}
}
