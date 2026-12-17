package tools

// r314 P0-4 env split: launch's internal query helpers (wmctrl,
// xdg-mime, flatpak/snap list, AT-SPI scan) are Orion internals,
// not the owner's launched app. In Full they must stay scrubbed
// like every desktop helper, while the launched child keeps the
// r305 verbatim recipe.

import (
	"context"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/accessmode"
)

func TestLaunchQueryHelperEnvScrubbedInFull314(t *testing.T) {
	t.Setenv("ORION_ENVSPLIT314_SECRET", "must-not-reach-query-helper")
	t.Setenv("SSH_AUTH_SOCK", "/tmp/agent314.sock")
	t.Setenv("DISPLAY", ":314")
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/run/user/1000/bus")
	for _, mode := range []accessmode.Mode{accessmode.Default, accessmode.Full} {
		out, err := launchRunQueryMode(context.Background(), mode, "sh", "-c", "env")
		if err != nil {
			t.Fatalf("mode %s: runQuery: %v", mode, err)
		}
		for _, leak := range []string{"ORION_ENVSPLIT314_SECRET", "SSH_AUTH_SOCK"} {
			if strings.Contains(out, leak) {
				t.Errorf("mode %s: query helper env leaked %q", mode, leak)
			}
		}
		for _, keep := range []string{"DISPLAY=:314", "DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus"} {
			if !strings.Contains(out, keep) {
				t.Errorf("mode %s: query helper env dropped session var %q", mode, keep)
			}
		}
	}
	// The launched-child recipe is unchanged: Full stays verbatim.
	full, _ := launchEnvMode(accessmode.Full)
	if !strings.Contains(strings.Join(full, "\n"), "ORION_ENVSPLIT314_SECRET=") {
		t.Error("full launch child env no longer verbatim (r305 recipe broken)")
	}
}
