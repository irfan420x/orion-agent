// Tests for r302 lane B: input (act path) session-env recovery.
// Launch and (pending desktopenv300) screenshot/ground recover
// missing graphical-session vars from socket evidence when the
// daemon started outside the desktop session; input read the raw
// process env at its gate, its xdotool/KWin-required checks and
// its hint, and gave ydotool/KWin children a scrub-only env, so
// it refused "no graphical session" on exactly the sessions the
// rest of computer-use had recovered — and a gate-only fix would
// have failed open (recovered Wayland, unknown desktop, KWin
// sensitive verification skipped). All faked through the probe /
// getenv seams: no real desktop, no visible app, no owner's
// screen.
package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeSessionProbe302 is a runtime dir holding a session bus and
// a Wayland socket, as a logged-in desktop leaves behind. Named
// apart from desktopenv300's probe so the two slices union
// without a test-symbol collision.
func fakeSessionProbe302() launchSessionProbe {
	return launchSessionProbe{
		uid:  1000,
		home: "/home/tester",
		stat: func(p string) (os.FileMode, bool) {
			switch p {
			case "/run/user/1000":
				return os.ModeDir | 0700, true
			case "/run/user/1000/bus", "/run/user/1000/wayland-1":
				return os.ModeSocket | 0600, true
			}
			return 0, false
		},
		readDir: func(p string) []string {
			if p == "/run/user/1000" {
				return []string{"bus", "wayland-1", "wayland-1.lock"}
			}
			return nil
		},
	}
}

func clearSessionEnv302(t *testing.T) {
	t.Helper()
	t.Setenv("DISPLAY", "")
	t.Setenv("WAYLAND_DISPLAY", "")
	t.Setenv("XDG_RUNTIME_DIR", "")
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "")
	t.Setenv("XDG_CURRENT_DESKTOP", "")
}

// The gate reads the effective (recovered) env: raw env has no
// display, socket evidence does, so input must get past the
// no-session gate and fail at the next honest check (ydotool
// daemon down), never at "no graphical session".
func TestInputGateUsesRecoveredEnv302(t *testing.T) {
	clearSessionEnv302(t)
	tool := newInputTool()
	tool.getenv = desktopGetenvWith(fakeSessionProbe302())
	tool.shot.screenLocked = func(ctx context.Context) (bool, bool) { return false, true }
	tool.lookPath = func(name string) (string, error) { return "/usr/bin/" + name, nil }
	tool.socketPath = func() (string, error) {
		return filepath.Join(t.TempDir(), ".ydotool_socket"), nil
	}
	_, err := tool.ExecuteResult(context.Background(), []byte(`{"op":"key","key":"Return"}`))
	if err == nil {
		t.Fatal("input with ydotool daemon down must refuse, got success")
	}
	if strings.Contains(err.Error(), "no graphical session") {
		t.Errorf("input refused at raw-env gate despite recovered session: %v", err)
	}
	if !strings.Contains(err.Error(), "ydotool daemon is not running") {
		t.Errorf("input error = %v, want the daemon-down refusal past the gate", err)
	}
}

// Recovered Wayland + unknown desktop stays Plasma-class
// fail-closed: KWin verification is required through the
// effective env (the raw env would skip it — the fail-open this
// slice exists to prevent), while a known non-Plasma desktop and
// a pure X11 session keep the no-op partial policy.
func TestInputRecoveredUnknownDesktopFailClosed302(t *testing.T) {
	clearSessionEnv302(t)
	oracleDown := func(tool *inputTool) {
		tool.writeKWinHelper = func() (string, error) { return "/nonexistent/kwin.py", nil }
		tool.runKWinHelper = func(ctx context.Context, helperPath string) ([]byte, error) {
			return nil, os.ErrNotExist
		}
	}

	unknown := newInputTool()
	unknown.getenv = desktopGetenvWith(fakeSessionProbe302())
	oracleDown(unknown)
	if !kwinVerificationRequiredEnv(unknown.sessionGetenv()) {
		t.Error("recovered Wayland + unknown desktop: KWin verification not required (fail-open)")
	}
	if err := unknown.verifyKWinBeforeAct(context.Background(), "press keys"); err == nil {
		t.Error("verifyKWinBeforeAct with oracle down on recovered unknown desktop = nil, want refusal")
	}

	gnome := newInputTool()
	gnome.getenv = func(key string) string {
		switch key {
		case "WAYLAND_DISPLAY":
			return "wayland-1"
		case "XDG_CURRENT_DESKTOP":
			return "GNOME"
		}
		return ""
	}
	oracleDown(gnome)
	if err := gnome.verifyKWinBeforeAct(context.Background(), "press keys"); err != nil {
		t.Errorf("known non-Plasma: verifyKWinBeforeAct = %v, want no-op", err)
	}

	x11 := newInputTool()
	x11.getenv = func(key string) string {
		if key == "DISPLAY" {
			return ":0"
		}
		return ""
	}
	oracleDown(x11)
	if err := x11.verifyKWinBeforeAct(context.Background(), "press keys"); err != nil {
		t.Errorf("pure X11: verifyKWinBeforeAct = %v, want no-op", err)
	}
}

// windowInfo's xdotool leg and kwinUnverified both read the
// effective env: a recovered DISPLAY enumerates titles even
// with the raw env empty, and a recovered Wayland session with
// unknown desktop + oracle down is kwinUnverified even though
// the xdotool enumeration succeeded.
func TestInputWindowInfoRecoveredEnv302(t *testing.T) {
	clearSessionEnv302(t)
	tool := newInputTool()
	tool.getenv = func(key string) string {
		switch key {
		case "DISPLAY":
			return ":0"
		case "WAYLAND_DISPLAY":
			return "wayland-1"
		}
		return ""
	}
	tool.writeKWinHelper = func() (string, error) { return "/nonexistent/kwin.py", nil }
	tool.runKWinHelper = func(ctx context.Context, helperPath string) ([]byte, error) {
		return nil, os.ErrNotExist
	}
	tool.ground.execCmd = func(ctx context.Context, name string, args ...string) (string, error) {
		return "", nil // python3 import smoke test
	}
	tool.ground.writeHelper = func() (string, error) { return "/nonexistent/atspi.py", nil }
	tool.ground.runHelper = func(ctx context.Context, helperPath string) ([]byte, error) {
		return nil, os.ErrNotExist // no AT-SPI tree
	}
	tool.shot.windowTitles = func(ctx context.Context) ([]string, error) {
		return []string{"Welcome — Mozilla Firefox"}, nil
	}
	tool.shot.activeWindow = func(ctx context.Context) (string, error) {
		return "", os.ErrNotExist
	}
	info := tool.windowInfo(context.Background())
	if !info.available || len(info.titles) != 1 {
		t.Errorf("windowInfo = %+v, want xdotool titles via recovered DISPLAY", info)
	}
	if !info.kwinUnverified {
		t.Error("windowInfo.kwinUnverified = false on recovered Wayland unknown desktop with oracle down (fail-open)")
	}
}

// ydotool and KWin-helper children run with the recovered,
// scrubbed env: session vars filled from socket evidence,
// credentials never passed.
func TestInputChildrenGetRecoveredScrubbedEnv302(t *testing.T) {
	clearSessionEnv302(t)
	t.Setenv("ORION_TEST_SECRET_TOKEN", "must-not-leak")
	tool := &inputTool{lookPath: func(string) (string, error) { return "/bin/sh", nil }}
	tool.childEnv = func() []string { return desktopChildEnvWith(fakeSessionProbe302()) }
	ctx := context.Background()

	out, err := tool.defaultYdotool(ctx, "", "-c", "env")
	if err != nil {
		t.Fatalf("defaultYdotool: %v", err)
	}
	for _, want := range []string{"WAYLAND_DISPLAY=wayland-1", "DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus", "XDG_RUNTIME_DIR=/run/user/1000"} {
		if !strings.Contains(out, want) {
			t.Errorf("ydotool child env missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "must-not-leak") {
		t.Errorf("ydotool child env leaked a credential-shaped var:\n%s", out)
	}

	helper := filepath.Join(t.TempDir(), "envhelper.py")
	if err := os.WriteFile(helper, []byte("import os,sys\nsys.stdout.write('\\n'.join(k+'='+v for k,v in os.environ.items()))\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	kout, err := tool.defaultRunKWinHelper(ctx, helper)
	if err != nil {
		t.Fatalf("defaultRunKWinHelper: %v", err)
	}
	if !strings.Contains(string(kout), "WAYLAND_DISPLAY=wayland-1") {
		t.Errorf("KWin helper child env missing recovered WAYLAND_DISPLAY:\n%s", kout)
	}
	if strings.Contains(string(kout), "must-not-leak") {
		t.Errorf("KWin helper child env leaked a credential-shaped var:\n%s", kout)
	}
}

// Present vars are never overridden by recovery, and
// XDG_CURRENT_DESKTOP is never invented (unknown stays
// fail-closed downstream).
func TestInputBridgePresentVarWins302(t *testing.T) {
	clearSessionEnv302(t)
	t.Setenv("WAYLAND_DISPLAY", "wayland-9")
	getenv := desktopGetenvWith(fakeSessionProbe302())
	if got := getenv("WAYLAND_DISPLAY"); got != "wayland-9" {
		t.Errorf("WAYLAND_DISPLAY = %q, want present wayland-9 never overridden", got)
	}
	if got := getenv("XDG_CURRENT_DESKTOP"); got != "" {
		t.Errorf("XDG_CURRENT_DESKTOP = %q, want empty (never invented)", got)
	}
}

// The non-Plasma hint reads the effective env, and the
// constructor defaults both seams (nil-safe for struct-literal
// tools in older tests).
func TestInputHintAndDefaults302(t *testing.T) {
	clearSessionEnv302(t)
	gnome := func(key string) string {
		if key == "XDG_CURRENT_DESKTOP" {
			return "GNOME"
		}
		return ""
	}
	if h := inputDesktopHintWith(gnome); h == "" {
		t.Error("hint empty for effective GNOME desktop, want the launch-tool guidance")
	}
	if h := inputDesktopHintWith(func(string) string { return "" }); h != "" {
		t.Errorf("hint = %q for unknown desktop, want empty", h)
	}
	tool := newInputTool()
	if tool.getenv == nil || tool.childEnv == nil {
		t.Error("newInputTool must default getenv and childEnv seams")
	}
	if tool.sessionGetenv() == nil || tool.sessionChildEnv() == nil {
		t.Error("session seams must resolve non-nil")
	}
	bare := &inputTool{}
	if bare.sessionGetenv() == nil || bare.sessionChildEnv() == nil {
		t.Error("bare inputTool session seams must fall back, not nil-panic")
	}
}
