package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/accessmode"
)

// launchquery1233: launch's query helpers and bare-name target
// resolution must see ~/.local/bin (path1216 shape).
// launchpath1232 put it on the launched child's PATH
// (launchEnvMode), but launchQueryEnv passed the daemon PATH
// verbatim and both resolution seams — the tool's lookPath
// (target / desktop-Exec / gtk-launch / flatpak / snap /
// wmctrl / python3) and launchRunQueryMode's exec.LookPath
// (xdg-mime, flatpak/snap list) — resolved on the daemon PATH.
// Under a daemon started outside a login shell (no ~/.local/bin
// on PATH) a user-installed binary only in ~/.local/bin was
// "not found" to launch although shell_exec finds the same
// bare name: no direct binary candidate, desktop Exec left
// bare, query helpers unavailable.
func TestLaunchQueryLocalBinPath1233(t *testing.T) {
	home := t.TempDir()
	binDir := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	fake := filepath.Join(binDir, "orion-fake-query1233")
	script := "#!/bin/sh\necho marker1233\nenv\n"
	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("PATH", "/usr/bin:/bin") // daemon PATH: no ~/.local/bin
	t.Setenv("ORION_LAUNCHQUERY1233_SECRET", "must-not-reach-query-helper")

	// Target/query resolution seam: bare name only in ~/.local/bin.
	lt := newLaunchTool()
	if p, err := lt.lookPath("orion-fake-query1233"); err != nil || p != fake {
		t.Errorf("lookPath bare user binary = %q, %v; want %q", p, err, fake)
	}
	// Slash names keep exec.LookPath semantics, unchanged.
	if p, err := lt.lookPath("/bin/sh"); err != nil || p != "/bin/sh" {
		t.Errorf("lookPath /bin/sh = %q, %v; want /bin/sh", p, err)
	}
	if _, err := lt.lookPath("orion-no-such-binary1233"); err == nil {
		t.Error("lookPath missing binary: want error, got nil")
	}

	// Query execution seam: resolves and runs it, child PATH
	// carries ~/.local/bin, scrub still first (no secret).
	out, err := launchRunQueryMode(context.Background(), accessmode.Default, "orion-fake-query1233")
	if err != nil {
		t.Fatalf("runQuery user binary: %v", err)
	}
	if !strings.Contains(out, "marker1233") {
		t.Errorf("runQuery output missing marker:\n%s", out)
	}
	wantPATH := "PATH=" + binDir + ":/usr/bin:/bin"
	if !strings.Contains(out, wantPATH+"\n") {
		t.Errorf("query helper env missing %q:\n%s", wantPATH, out)
	}
	if strings.Contains(out, "ORION_LAUNCHQUERY1233_SECRET") {
		t.Error("query helper env leaked a secret-shaped var")
	}
}
