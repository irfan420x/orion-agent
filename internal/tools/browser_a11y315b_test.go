package tools

// r315 lane B P1-10: Chromium-family direct launch candidates get
// --force-renderer-accessibility (web content registers on AT-SPI,
// so ground/launch verification can see into the browser Orion
// launched); desktop helper-child env is a11y-normalized like
// launched apps (r307). Delegate/.desktop candidates untouched.

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestBrowserA11y315ChromiumCandidateArgs(t *testing.T) {
	lt := newLaunchTool()
	lt.runQuery = func(ctx context.Context, name string, args ...string) (string, error) {
		return "", errors.New("no default handler in test")
	}
	lt.lookPath = func(name string) (string, error) { return "/usr/bin/" + name, nil }
	raw := "https://example.com/page"
	cands := lt.urlCandidates(context.Background(), raw)
	byMode := map[string][]string{}
	for _, c := range cands {
		byMode[c.mode] = c.args
	}
	chromium := []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser",
		"brave-browser", "brave-browser-stable", "vivaldi", "vivaldi-stable",
		"microsoft-edge", "microsoft-edge-stable", "thorium-browser", "thorium", "opera"}
	for _, name := range chromium {
		args, ok := byMode["browser "+name]
		if !ok {
			t.Errorf("candidate browser %s missing", name)
			continue
		}
		if len(args) != 2 || args[0] != "--force-renderer-accessibility" || args[1] != raw {
			t.Errorf("browser %s args = %v, want [--force-renderer-accessibility %s]", name, args, raw)
		}
	}
	other := []string{"firefox", "zen-browser", "zen", "librewolf", "epiphany",
		"qutebrowser", "waterfox", "floorp", "palemoon", "midori", "konqueror", "seamonkey"}
	for _, name := range other {
		args, ok := byMode["browser "+name]
		if !ok {
			t.Errorf("candidate browser %s missing", name)
			continue
		}
		if len(args) != 1 || args[0] != raw {
			t.Errorf("browser %s args = %v, want [%s] (no Chromium switch)", name, args, raw)
		}
	}
	// Delegate candidates never get the switch.
	for _, mode := range []string{"xdg-open", "gio open", "shell nohup"} {
		for _, a := range byMode[mode] {
			if strings.Contains(a, "force-renderer") {
				t.Errorf("delegate %s args %v carry Chromium switch", mode, byMode[mode])
			}
		}
	}
}

func TestBrowserA11y315DesktopChildEnvNormalized(t *testing.T) {
	t.Setenv("NO_AT_BRIDGE", "1")
	t.Setenv("QT_ACCESSIBILITY", "0")
	t.Setenv("GTK_A11Y", "none")
	t.Setenv("ORION_TEST_SECRET_TOKEN", "should-not-leak")
	t.Setenv("DISPLAY", ":0")
	env := desktopChildEnvWith(fakeSessionProbe302())
	if got := a11yEnvValues(env, "NO_AT_BRIDGE"); len(got) != 0 {
		t.Errorf("NO_AT_BRIDGE leaked to helper child %v", got)
	}
	if got := a11yEnvValues(env, "QT_ACCESSIBILITY"); len(got) != 1 || got[0] != "1" {
		t.Errorf("QT_ACCESSIBILITY = %v, want [1]", got)
	}
	if got := a11yEnvValues(env, "GTK_A11Y"); len(got) != 1 || got[0] != "atspi" {
		t.Errorf("GTK_A11Y = %v, want [atspi]", got)
	}
	for _, kv := range env {
		if strings.Contains(kv, "should-not-leak") {
			t.Errorf("secret leaked to helper child: %q", kv)
		}
	}
	if got := a11yEnvValues(env, "DISPLAY"); len(got) != 1 || got[0] != ":0" {
		t.Errorf("DISPLAY = %v, want [:0] (present var never overridden)", got)
	}
}
