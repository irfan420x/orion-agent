package tools

import (
	"context"
	"strings"
	"testing"
)

// r549 Lane A shot549 session-env leg: the systemd daemon env lacks
// DISPLAY/WAYLAND_DISPLAY/XDG_CURRENT_DESKTOP, so sessionKind()==""
// refused capture before the portal backend was tried (Atlas
// 0dbd62b9 live fail), and a bare WAYLAND_DISPLAY without desktop
// identity classifies as sessionPlasma and fails the sensitive
// union closed on KWin. Discovery recovers the owner's graphical
// session vars from the systemd user manager, fill-unset-only,
// whitelist-only.

const fakeShowEnv549 = `HOME=/home/irfan
LANG=en_US.UTF-8
XDG_RUNTIME_DIR=/run/user/1000
DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus
DISPLAY=:0
WAYLAND_DISPLAY=wayland-0
XDG_CURRENT_DESKTOP=ubuntu:GNOME
XDG_SESSION_DESKTOP=ubuntu
ORION_SECRET_TOKEN=should-never-ride
MALFORMED LINE WITHOUT EQUALS
=novalue-key
PATH=/usr/bin
`

func TestSessionEnv549ParseWhitelist(t *testing.T) {
	got := parseShowEnvironment549(fakeShowEnv549)
	want := map[string]string{
		"DISPLAY":                  ":0",
		"WAYLAND_DISPLAY":          "wayland-0",
		"XDG_CURRENT_DESKTOP":      "ubuntu:GNOME",
		"XDG_SESSION_DESKTOP":      "ubuntu",
		"DBUS_SESSION_BUS_ADDRESS": "unix:path=/run/user/1000/bus",
	}
	if len(got) != len(want) {
		t.Fatalf("parsed %v, want exactly %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
}

func TestSessionEnv549OverlayDiscoversSession(t *testing.T) {
	resetSessionEnv549ForTest()
	old := sessionEnvProbe549
	sessionEnvProbe549 = func(ctx context.Context) (string, error) { return fakeShowEnv549, nil }
	defer func() { sessionEnvProbe549 = old; resetSessionEnv549ForTest() }()

	empty := func(string) string { return "" }
	ensureSessionEnv549(context.Background(), empty)
	overlay := sessionGetenv549(empty)
	if got := sessionKindFrom(overlay); got != "wayland" {
		t.Fatalf("sessionKind with discovered env = %q, want wayland", got)
	}
	if got := desktopKind(overlay("XDG_CURRENT_DESKTOP")); got != "non-plasma" {
		t.Fatalf("desktopKind with discovered env = %q, want non-plasma (union must not fail closed as Plasma)", got)
	}
}

func TestSessionEnv549FillUnsetOnly(t *testing.T) {
	resetSessionEnv549ForTest()
	old := sessionEnvProbe549
	sessionEnvProbe549 = func(ctx context.Context) (string, error) { return fakeShowEnv549, nil }
	defer func() { sessionEnvProbe549 = old; resetSessionEnv549ForTest() }()

	// No display vars (daemon shape) but one identity var already
	// set: discovery fills the rest, never overrides the set one.
	base := func(k string) string {
		if k == "XDG_SESSION_DESKTOP" {
			return "mysession"
		}
		return ""
	}
	ensureSessionEnv549(context.Background(), base)
	overlay := sessionGetenv549(base)
	if got := overlay("XDG_SESSION_DESKTOP"); got != "mysession" {
		t.Fatalf("daemon XDG_SESSION_DESKTOP overridden: %q, want mysession (fill-unset-only)", got)
	}
	if got := overlay("WAYLAND_DISPLAY"); got != "wayland-0" {
		t.Fatalf("WAYLAND_DISPLAY = %q, want discovered wayland-0", got)
	}
	// An already-classified session is never second-guessed:
	// DISPLAY set means no discovery probe at all.
	resetSessionEnv549ForTest()
	probed := false
	sessionEnvProbe549 = func(ctx context.Context) (string, error) {
		probed = true
		return fakeShowEnv549, nil
	}
	ensureSessionEnv549(context.Background(), func(k string) string {
		if k == "DISPLAY" {
			return ":1"
		}
		return ""
	})
	if probed {
		t.Fatal("discovery probed despite DISPLAY set (classified session must not be reclassified)")
	}
}

func TestSessionEnv549ChildEnvInjectsMissingOnly(t *testing.T) {
	resetSessionEnv549ForTest()
	old := sessionEnvProbe549
	sessionEnvProbe549 = func(ctx context.Context) (string, error) { return fakeShowEnv549, nil }
	defer func() { sessionEnvProbe549 = old; resetSessionEnv549ForTest() }()

	empty := func(string) string { return "" }
	ensureSessionEnv549(context.Background(), empty)
	env := childEnv549([]string{"PATH=/usr/bin", "DISPLAY=:7"})
	joined := strings.Join(env, "\n")
	if !strings.Contains(joined, "DISPLAY=:7") || strings.Contains(joined, "DISPLAY=:0") {
		t.Fatalf("child env must keep existing DISPLAY, got %v", env)
	}
	for _, kv := range []string{"WAYLAND_DISPLAY=wayland-0", "XDG_CURRENT_DESKTOP=ubuntu:GNOME", "DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus"} {
		if !strings.Contains(joined, kv) {
			t.Errorf("child env missing %q: %v", kv, env)
		}
	}
	if strings.Contains(joined, "ORION_SECRET_TOKEN") {
		t.Fatalf("non-whitelist var rode into child env: %v", env)
	}
}
