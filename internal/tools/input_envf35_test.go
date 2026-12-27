package tools

// F35 (stability 2026-12-26): the 45 input tests that failed on
// the audit desktop shared one root cause — newFakeInputEnv
// pinned four process-env vars with t.Setenv but left the mock
// tool's getenv/childEnv seams at their production defaults
// (desktopGetenv/desktopChildEnv). Those read the raw process
// env and then recover missing vars from host socket evidence
// (fillSessionEnv scans $XDG_RUNTIME_DIR / /run/user/<uid> and
// /tmp/.X11-unix), so on a Plasma/Wayland host the mock desktop
// silently became a recovered Wayland/unknown-desktop session
// (KWin verification required) while on a headless runner it
// stayed the intended X11 :1 session. Same tests, opposite
// behaviour, decided by the host.
//
// Fix shape: the mock session owns its environment reader (a
// fixture map behind tool.getenv / tool.shot.getenv /
// tool.childEnv); host socket discovery is exercised only by
// the explicit integration test below, against real sockets in
// a temp runtime dir, never implicitly through the mock.

import (
	"net"
	"path/filepath"
	"strings"
	"testing"
)

// The mock session must not observe the host environment at
// all: mutating the process env (and planting a host Wayland
// socket for discovery to find) after the fake is built must
// not change what the tool's env reader or child env report.
func TestFakeInputEnvReaderIgnoresHostEnvF35(t *testing.T) {
	env := newFakeInputEnv(t)

	// Simulate the audit desktop arriving after fixture setup:
	// a Plasma Wayland host env plus a runtime dir whose
	// wayland socket discovery would recover.
	runtime := t.TempDir()
	ln, err := net.Listen("unix", filepath.Join(runtime, "wayland-9"))
	if err != nil {
		t.Fatalf("plant host wayland socket: %v", err)
	}
	defer ln.Close()
	t.Setenv("WAYLAND_DISPLAY", "wayland-host")
	t.Setenv("XDG_CURRENT_DESKTOP", "KDE")
	t.Setenv("XDG_RUNTIME_DIR", runtime)
	t.Setenv("DISPLAY", ":99")

	getenv := env.tool.sessionGetenv()
	if got := getenv("DISPLAY"); got != ":1" {
		t.Errorf("mock DISPLAY = %q, want fixture :1 (host env leaked)", got)
	}
	if got := getenv("WAYLAND_DISPLAY"); got != "" {
		t.Errorf("mock WAYLAND_DISPLAY = %q, want fixture empty (host env/socket leaked)", got)
	}
	if got := getenv("XDG_CURRENT_DESKTOP"); got != "" {
		t.Errorf("mock XDG_CURRENT_DESKTOP = %q, want fixture empty (host env leaked)", got)
	}
	if kwinVerificationRequiredEnv(getenv) {
		t.Error("mock session became KWin-required from host env; fixture is X11 :1")
	}
	// The embedded screenshot tool classifies through its own
	// getenv seam: it must read the same fixture, not the host.
	if got := env.tool.shot.getenv("WAYLAND_DISPLAY"); got != "" {
		t.Errorf("shot WAYLAND_DISPLAY = %q, want fixture empty", got)
	}
	child := strings.Join(env.tool.sessionChildEnv(), "\n")
	for _, host := range []string{"wayland-host", "wayland-9", "DISPLAY=:99", "XDG_CURRENT_DESKTOP=KDE"} {
		if strings.Contains(child, host) {
			t.Errorf("mock child env contains host value %q:\n%s", host, child)
		}
	}
	if !strings.Contains(child, "DISPLAY=:1") {
		t.Errorf("mock child env missing fixture DISPLAY=:1:\n%s", child)
	}
}

// Host socket discovery, exercised explicitly and separately
// from the mock: real unix sockets in a temp runtime dir are
// the evidence fillSessionEnv/desktopGetenv recover from. This
// is the production behaviour the mock tests must NOT depend
// on; it stays covered here (and by the fake-probe tests in
// input_sessionenv302_test.go) so isolating the mock does not
// weaken desktop verification.
func TestHostSocketDiscoveryIntegrationF35(t *testing.T) {
	runtime := t.TempDir()
	for _, name := range []string{"wayland-9", "bus"} {
		ln, err := net.Listen("unix", filepath.Join(runtime, name))
		if err != nil {
			t.Fatalf("plant %s socket: %v", name, err)
		}
		defer ln.Close()
	}
	// Daemon shape: no session vars in the process env, only
	// the runtime dir pointing at the logged-in desktop.
	t.Setenv("DISPLAY", "")
	t.Setenv("WAYLAND_DISPLAY", "")
	t.Setenv("XDG_CURRENT_DESKTOP", "")
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "")
	t.Setenv("XDG_RUNTIME_DIR", runtime)

	getenv := desktopGetenvWith(realLaunchSessionProbe())
	if got := getenv("WAYLAND_DISPLAY"); got != "wayland-9" {
		t.Errorf("discovered WAYLAND_DISPLAY = %q, want wayland-9 from host socket", got)
	}
	if got, want := getenv("DBUS_SESSION_BUS_ADDRESS"), "unix:path="+filepath.Join(runtime, "bus"); got != want {
		t.Errorf("discovered DBUS_SESSION_BUS_ADDRESS = %q, want %q", got, want)
	}
	// Desktop identity is never invented from socket evidence:
	// a recovered Wayland session with unknown desktop stays
	// Plasma-class fail-closed downstream.
	if got := getenv("XDG_CURRENT_DESKTOP"); got != "" {
		t.Errorf("XDG_CURRENT_DESKTOP = %q, want empty (never invented)", got)
	}
	child := strings.Join(desktopChildEnvWith(realLaunchSessionProbe()), "\n")
	if !strings.Contains(child, "WAYLAND_DISPLAY=wayland-9") {
		t.Errorf("discovery child env missing WAYLAND_DISPLAY=wayland-9:\n%s", child)
	}
}
