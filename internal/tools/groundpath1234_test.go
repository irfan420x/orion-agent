package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// groundpath1234: ground/input/screenshot helper resolution and
// child envs must see ~/.local/bin (path1216 shape). Their
// lookPath seams defaulted to exec.LookPath (daemon PATH:
// ground python3 probe, input ydotool check/exec, screenshot
// backend probe) and every helper exec leg — runHelperProcess
// (ground AT-SPI/KWin, screenshot KWin/portal), defaultExecCmd
// (screenshot backends, ground import probe), input's KWin
// helper and AT-SPI set-text/click helpers (bare python3),
// input's desktopChildEnv — passed the daemon PATH verbatim.
// Under a daemon started outside a login shell (no ~/.local/bin
// on PATH) a user-installed python3/ydotool/backend only in
// ~/.local/bin was "not found" although shell_exec finds the
// same bare name.
func TestGroundInputLocalBinPath1234(t *testing.T) {
	home := t.TempDir()
	binDir := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	fake := filepath.Join(binDir, "orion-fake-helper1234")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\necho marker1234\nenv\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Fake python3 for the bare-python3 helper legs: records its
	// env, answers the AT-SPI JSON shape both helpers parse.
	pyEnv := filepath.Join(home, "python3-env.txt")
	pyScript := "#!/bin/sh\nenv > \"" + pyEnv + "\"\necho '{\"verified\":true,\"acted\":true}'\n"
	if err := os.WriteFile(filepath.Join(binDir, "python3"), []byte(pyScript), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("PATH", "/usr/bin:/bin") // daemon PATH: no ~/.local/bin
	t.Setenv("ORION_GROUNDPATH1234_SECRET", "must-not-reach-helper")

	wantPATH := "PATH=" + binDir + ":/usr/bin:/bin"
	checkEnv := func(where, out string) {
		t.Helper()
		if !strings.Contains(out, wantPATH+"\n") {
			t.Errorf("%s env missing %q:\n%s", where, wantPATH, out)
		}
		if strings.Contains(out, "ORION_GROUNDPATH1234_SECRET") {
			t.Errorf("%s env leaked a secret-shaped var", where)
		}
	}

	// Resolution seams: bare name only in ~/.local/bin.
	for name, lp := range map[string]func(string) (string, error){
		"ground":     newGroundTool().lookPath,
		"input":      newInputTool().lookPath,
		"screenshot": newScreenshotTool().lookPath,
	} {
		if p, err := lp("orion-fake-helper1234"); err != nil || p != fake {
			t.Errorf("%s lookPath bare user binary = %q, %v; want %q", name, p, err, fake)
		}
		// Slash names keep exec.LookPath semantics, unchanged.
		if p, err := lp("/bin/sh"); err != nil || p != "/bin/sh" {
			t.Errorf("%s lookPath /bin/sh = %q, %v; want /bin/sh", name, p, err)
		}
		if _, err := lp("orion-no-such-binary1234"); err == nil {
			t.Errorf("%s lookPath missing binary: want error, got nil", name)
		}
	}

	ctx := context.Background()

	// Ground/screenshot helper exec leg.
	out, err := runHelperProcess(ctx, "orion-fake-helper1234", nil, 10*time.Second)
	if err != nil {
		t.Fatalf("runHelperProcess user binary: %v", err)
	}
	if !strings.Contains(string(out), "marker1234") {
		t.Errorf("runHelperProcess output missing marker:\n%s", out)
	}
	checkEnv("runHelperProcess", string(out))

	// Screenshot backend / ground probe exec leg.
	sout, err := defaultExecCmd(ctx, "orion-fake-helper1234")
	if err != nil {
		t.Fatalf("defaultExecCmd user binary: %v", err)
	}
	if !strings.Contains(sout, "marker1234") {
		t.Errorf("defaultExecCmd output missing marker:\n%s", sout)
	}
	checkEnv("defaultExecCmd", sout)

	// Input bare-python3 legs (KWin helper, AT-SPI set-text/click):
	// python3 only in ~/.local/bin must resolve and run with the
	// augmented PATH, scrub still first.
	it := newInputTool()
	kout, err := it.defaultRunKWinHelper(ctx, filepath.Join(home, "helper.py"))
	if err != nil {
		t.Fatalf("input KWin helper with user python3: %v", err)
	}
	if len(kout) == 0 {
		t.Error("input KWin helper output empty")
	}
	if _, err := it.defaultRunAtspiSetText(ctx, atspiSetTextRequest{Role: "entry", Name: "x", Text: "y"}); err != nil {
		t.Fatalf("atspi set-text with user python3: %v", err)
	}
	if _, err := it.defaultRunAtspiClick(ctx, atspiClickRequest{Role: "button", Name: "x", Clicks: 1}); err != nil {
		t.Fatalf("atspi click with user python3: %v", err)
	}
	envBytes, err := os.ReadFile(pyEnv)
	if err != nil {
		t.Fatalf("fake python3 env not recorded: %v", err)
	}
	checkEnv("input python3 helpers", string(envBytes))
}
