package tools

import (
	"context"
	"os"
	"sort"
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

// F36 (stability 2026-12-26): childEnv549 priority, defined.
// The child env is an explicit exec environment, so the only
// entries that can win are the child's own:
//
//	explicit child entry (present, even empty)  >  discovered
//	absent child entry                          -> discovered fills
//
// The parent process env is NOT a party: a key present in the
// parent but absent from the child list reaches the child only
// if discovery fills it (exec does not inherit implicitly), so
// consulting os.Getenv made the result depend on whether the
// test runner itself sat inside a desktop session — inherited
// and clean environments disagreed, and on a desktop host the
// discovered var was silently dropped from the child.
func TestSessionEnv549ChildEnvPriorityF36(t *testing.T) {
	resetSessionEnv549ForTest()
	old := sessionEnvProbe549
	sessionEnvProbe549 = func(ctx context.Context) (string, error) { return fakeShowEnv549, nil }
	defer func() { sessionEnvProbe549 = old; resetSessionEnv549ForTest() }()
	ensureSessionEnv549(context.Background(), func(string) string { return "" })

	// Fixture: explicit parent values for every discovered key,
	// as a desktop test runner would inherit.
	parentPresent := func(t *testing.T) {
		t.Helper()
		t.Setenv("DISPLAY", ":9")
		t.Setenv("WAYLAND_DISPLAY", "wayland-host")
		t.Setenv("XDG_CURRENT_DESKTOP", "KDE")
		t.Setenv("XDG_SESSION_DESKTOP", "plasma")
		t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/run/user/1000/host-bus")
	}
	parentEmpty := func(t *testing.T) {
		t.Helper()
		for _, k := range []string{"DISPLAY", "WAYLAND_DISPLAY", "XDG_CURRENT_DESKTOP", "XDG_SESSION_DESKTOP", "DBUS_SESSION_BUS_ADDRESS"} {
			t.Setenv(k, "")
		}
	}
	parentAbsent := func(t *testing.T) {
		t.Helper()
		for _, k := range []string{"DISPLAY", "WAYLAND_DISPLAY", "XDG_CURRENT_DESKTOP", "XDG_SESSION_DESKTOP", "DBUS_SESSION_BUS_ADDRESS"} {
			if v, ok := os.LookupEnv(k); ok {
				t.Cleanup(func() { os.Setenv(k, v) })
			} else {
				t.Cleanup(func() { os.Unsetenv(k) })
			}
			os.Unsetenv(k)
		}
	}

	discovered := []string{
		"DISPLAY=:0", "WAYLAND_DISPLAY=wayland-0",
		"XDG_CURRENT_DESKTOP=ubuntu:GNOME", "XDG_SESSION_DESKTOP=ubuntu",
		"DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus",
	}

	// Absent child keys are filled from discovery identically
	// whether the parent has the key present, empty or absent.
	var results []string
	for _, tc := range []struct {
		name   string
		parent func(*testing.T)
	}{
		{"parent present", parentPresent},
		{"parent empty", parentEmpty},
		{"parent absent", parentAbsent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.parent(t)
			env := childEnv549([]string{"PATH=/usr/bin"})
			joined := strings.Join(env, "\n")
			for _, kv := range discovered {
				if !strings.Contains(joined, kv) {
					t.Errorf("child env missing discovered %q: %v", kv, env)
				}
			}
			for _, host := range []string{"wayland-host", "DISPLAY=:9", "host-bus"} {
				if strings.Contains(joined, host) {
					t.Errorf("parent value %q leaked into child env: %v", host, env)
				}
			}
			sorted := append([]string{}, env...)
			sort.Strings(sorted)
			results = append(results, strings.Join(sorted, "\n"))
		})
	}
	if len(results) == 3 && (results[0] != results[1] || results[1] != results[2]) {
		t.Errorf("inherited and clean environments disagree:\n%s\n---\n%s\n---\n%s", results[0], results[1], results[2])
	}

	// Explicit child values are preserved verbatim, and an
	// explicit empty child entry is a decision, not an absence:
	// discovery must not append a second entry for the key.
	parentPresent(t)
	env := childEnv549([]string{"PATH=/usr/bin", "DISPLAY=:7", "WAYLAND_DISPLAY="})
	joined := strings.Join(env, "\n")
	if !strings.Contains(joined, "DISPLAY=:7") || strings.Contains(joined, "DISPLAY=:0") {
		t.Errorf("explicit child DISPLAY not preserved: %v", env)
	}
	if strings.Contains(joined, "WAYLAND_DISPLAY=wayland-0") || strings.Contains(joined, "wayland-host") {
		t.Errorf("explicit empty child WAYLAND_DISPLAY overridden: %v", env)
	}
	count := 0
	for _, kv := range env {
		if strings.HasPrefix(kv, "WAYLAND_DISPLAY=") {
			count++
		}
	}
	if count != 1 {
		t.Errorf("WAYLAND_DISPLAY entries = %d, want exactly the explicit empty one: %v", count, env)
	}
	// Keys the child did not mention still fill from discovery.
	if !strings.Contains(joined, "XDG_CURRENT_DESKTOP=ubuntu:GNOME") {
		t.Errorf("absent child key not filled beside explicit ones: %v", env)
	}
}
