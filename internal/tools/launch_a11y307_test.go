package tools

// Round 307 lane A: Orion-launched GUI children must register on
// AT-SPI or ground/launch verification is blind. A daemon env
// carrying NO_AT_BRIDGE / QT_ACCESSIBILITY=0 / GTK_A11Y=none used
// to pass the denylist scrub (and full-mode intact env) straight
// to the child; absent vars were never added.

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/irfan/orion/internal/accessmode"
)

func a11yEnvValues(env []string, key string) []string {
	var out []string
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok && k == key {
			out = append(out, v)
		}
	}
	return out
}

func TestNormalizeLaunchA11yEnv(t *testing.T) {
	in := []string{
		"HOME=/home/owner",
		"NO_AT_BRIDGE=1",
		"QT_ACCESSIBILITY=0",
		"GTK_A11Y=none",
		"DISPLAY=:0",
		"QT_ACCESSIBILITY=0", // duplicate must collapse to one
	}
	out := normalizeLaunchA11yEnv(in)
	if got := a11yEnvValues(out, "NO_AT_BRIDGE"); len(got) != 0 {
		t.Errorf("NO_AT_BRIDGE must be absent (GTK checks presence, =0 still disables), got %v", got)
	}
	if got := a11yEnvValues(out, "QT_ACCESSIBILITY"); len(got) != 1 || got[0] != "1" {
		t.Errorf("QT_ACCESSIBILITY = %v, want exactly [1]", got)
	}
	if got := a11yEnvValues(out, "GTK_A11Y"); len(got) != 1 || got[0] != "atspi" {
		t.Errorf("GTK_A11Y = %v, want exactly [atspi]", got)
	}
	for _, want := range []string{"HOME=/home/owner", "DISPLAY=:0"} {
		found := false
		for _, kv := range out {
			if kv == want {
				found = true
			}
		}
		if !found {
			t.Errorf("unrelated var %q dropped", want)
		}
	}
	// Idempotent: normalizing again changes nothing.
	again := normalizeLaunchA11yEnv(out)
	if strings.Join(again, "\n") != strings.Join(out, "\n") {
		t.Errorf("not idempotent:\n%v\nvs\n%v", again, out)
	}
	// Absent vars are added (Qt5 opt-in case).
	bare := normalizeLaunchA11yEnv([]string{"PATH=/usr/bin"})
	if got := a11yEnvValues(bare, "QT_ACCESSIBILITY"); len(got) != 1 || got[0] != "1" {
		t.Errorf("bare env QT_ACCESSIBILITY = %v, want [1]", got)
	}
	if got := a11yEnvValues(bare, "GTK_A11Y"); len(got) != 1 || got[0] != "atspi" {
		t.Errorf("bare env GTK_A11Y = %v, want [atspi]", got)
	}
}

func TestLaunchEnvModeA11yBothModes(t *testing.T) {
	t.Setenv("NO_AT_BRIDGE", "1")
	t.Setenv("QT_ACCESSIBILITY", "0")
	t.Setenv("GTK_A11Y", "none")
	for _, mode := range []accessmode.Mode{accessmode.Default, accessmode.Full} {
		env, _ := launchEnvMode(mode)
		if got := a11yEnvValues(env, "NO_AT_BRIDGE"); len(got) != 0 {
			t.Errorf("mode %v: NO_AT_BRIDGE leaked %v", mode, got)
		}
		if got := a11yEnvValues(env, "QT_ACCESSIBILITY"); len(got) != 1 || got[0] != "1" {
			t.Errorf("mode %v: QT_ACCESSIBILITY = %v, want [1]", mode, got)
		}
		if got := a11yEnvValues(env, "GTK_A11Y"); len(got) != 1 || got[0] != "atspi" {
			t.Errorf("mode %v: GTK_A11Y = %v, want [atspi]", mode, got)
		}
	}
}

func TestLaunchChildEnvA11yExtraEnvCannotDisable(t *testing.T) {
	// A desktop Exec env-prefix arrives as extraEnv appended after
	// the base; it must not re-disable AT-SPI for the real child.
	out := t.TempDir() + "/env.txt"
	script := "printf '%s|%s|%s' \"${NO_AT_BRIDGE-unset}\" \"$QT_ACCESSIBILITY\" \"$GTK_A11Y\" > " + out
	pid, err := launchStartDetachedMode(accessmode.Default, "/bin/sh",
		[]string{"-c", script}, []string{"NO_AT_BRIDGE=1", "QT_ACCESSIBILITY=0", "GTK_A11Y=none"})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	_ = pid
	var raw []byte
	for i := 0; i < 100; i++ {
		raw, err = os.ReadFile(out)
		if err == nil && len(raw) > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if string(raw) != "unset|1|atspi" {
		t.Errorf("child env = %q, want %q", raw, "unset|1|atspi")
	}
}
