package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/irfan/orion/internal/accessmode"
)

// launchpath1232: the launched child's own PATH must carry
// ~/.local/bin (path1216 shape). hookffpath1231 fixed resolving
// the firefox binary, but launchEnvMode passed the daemon PATH
// verbatim (Full: os.Environ intact; Default: scrubbed
// verbatim), so the auto-launched Firefox — and every launch
// child — spawned helpers/protocol handlers/native-messaging
// hosts with a PATH where user tools in ~/.local/bin are "not
// found" under a daemon started outside a login shell, while
// shell_exec finds the same bare names.
func TestLaunchEnvModeLocalBinPath1232(t *testing.T) {
	t.Setenv("HOME", "/home/fakeuser")
	t.Setenv("PATH", "/usr/local/bin:/usr/bin:/bin")
	t.Setenv("DISPLAY", ":0")
	t.Setenv("ORION_LAUNCHPATH1232_SECRET", "must-not-leak-in-default")

	wantPATH := "PATH=/home/fakeuser/.local/bin:/usr/local/bin:/usr/bin:/bin"
	for _, mode := range []accessmode.Mode{accessmode.Default, accessmode.Full} {
		env, _ := launchEnvMode(mode)
		paths := 0
		joined := "\n" + strings.Join(env, "\n") + "\n"
		for _, kv := range env {
			if strings.HasPrefix(kv, "PATH=") {
				paths++
				if kv != wantPATH {
					t.Errorf("mode %v: child %q, want %q", mode, kv, wantPATH)
				}
			}
		}
		if paths != 1 {
			t.Errorf("mode %v: %d PATH entries, want exactly 1", mode, paths)
		}
		if !strings.Contains(joined, "\nDISPLAY=:0\n") {
			t.Errorf("mode %v: launch env dropped DISPLAY (r305 session recipe)", mode)
		}
		if mode == accessmode.Default && strings.Contains(joined, "ORION_LAUNCHPATH1232_SECRET") {
			t.Error("default launch env leaked a secret-shaped var")
		}
	}

	// The Firefox leg itself: a Full-access detached child (the
	// launchFirefoxReal shape) sees the augmented PATH.
	out := filepath.Join(t.TempDir(), "env.txt")
	if _, err := launchStartDetachedMode(accessmode.Full, "/bin/sh",
		[]string{"-c", "env > " + launchShellQuote(out)}, nil); err != nil {
		t.Fatalf("start detached child: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		raw, err := os.ReadFile(out)
		if err == nil && strings.Contains(string(raw), "HOME=/home/fakeuser") {
			if !strings.Contains(string(raw), wantPATH+"\n") {
				// No env dump: Full mode is verbatim os.Environ.
				t.Fatalf("detached child env missing %q", wantPATH)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("detached child env never completed (err=%v, got %q)", err, raw)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
