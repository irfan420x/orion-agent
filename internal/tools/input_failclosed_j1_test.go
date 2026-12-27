// M-J1 fix round 5: input must fail closed on the same matrix
// ground/screenshot do. On Wayland where the desktop is Plasma
// or unknown, KWin is the only source that sees native Qt
// windows with no AT-SPI bridge — when its helper fails, a
// clean tree (plus clean XWayland xdotool titles) must not let
// type/key act on a screen ground/screenshot would refuse.
// Point ops and move refuse explicitly in the same cell
// instead of failing later in the cursor oracle; known
// non-Plasma Wayland keeps the partial/tree policy and X11 is
// unaffected. The TOCTOU seams (focus re-check, pre-press
// reads) refuse when required verification is lost mid-call.
package tools

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// setKWinRequiredEnv puts the fake desktop in the Wayland
// Plasma/unknown cell: WAYLAND_DISPLAY set (DISPLAY stays the
// XWayland :1 from newFakeInputEnv), clean xdotool titles.
func setKWinRequiredEnv(t *testing.T, env *fakeInputEnv, desktop string) {
	t.Helper()
	env.setSessionEnv(t, "WAYLAND_DISPLAY", "wayland-1")
	env.setSessionEnv(t, "XDG_CURRENT_DESKTOP", desktop)
	env.setSessionEnv(t, "XDG_SESSION_TYPE", "wayland")
	env.xdotoolTitles = []string{"Firefox"}
}

func assertDeniedKWin(t *testing.T, args string, err error) {
	t.Helper()
	var terr *ToolError
	if !errors.As(err, &terr) || terr.Kind != "denied" {
		t.Errorf("ExecuteResult(%s) err = %v, want denied ToolError", args, err)
	}
	if !strings.Contains(err.Error(), "KWin window list unavailable") {
		t.Errorf("ExecuteResult(%s) err = %v, want the KWin-unverified refusal", args, err)
	}
}

func TestInputTypeKeyKWinDownPlasmaWaylandRefuses(t *testing.T) {
	// The exact re-review cell: WAYLAND_DISPLAY set, KDE,
	// KWin helper failing, clean tree with focused Firefox,
	// clean xdotool titles (a native Qt KeePass would be
	// invisible to both). Ground/screenshot refuse here;
	// type/key must too, before any ydotool call.
	for _, args := range []string{
		`{"op": "type", "text": "secret"}`,
		`{"op": "key", "key": "Return"}`,
	} {
		env := newFakeInputEnv(t)
		setKWinRequiredEnv(t, env, "KDE")
		env.oracleErr = true
		err := env.callErr(t, args)
		assertDeniedKWin(t, args, err)
		if len(env.ydotoolCalls) != 0 {
			t.Errorf("ExecuteResult(%s): %d ydotool calls, want 0 (refused before acting)", args, len(env.ydotoolCalls))
		}
	}
}

func TestInputTypeKWinDownUnknownDesktopRefuses(t *testing.T) {
	// Unclassifiable desktop (empty or unrecognised
	// XDG_CURRENT_DESKTOP — possibly Plasma with a stripped
	// env) is the same cell as Plasma, and a forced
	// XDG_SESSION_TYPE=x11 must not skip KWin while
	// WAYLAND_DISPLAY is set.
	for _, tc := range []struct{ desktop, session string }{
		{"", "wayland"},
		{"SomeRandomDesktop", "wayland"},
		{"KDE", "x11"}, // forced-skip attempt
		{"", "x11"},
	} {
		env := newFakeInputEnv(t)
		setKWinRequiredEnv(t, env, tc.desktop)
		env.setSessionEnv(t, "XDG_SESSION_TYPE", tc.session)
		env.oracleErr = true
		err := env.callErr(t, `{"op": "type", "text": "secret"}`)
		assertDeniedKWin(t, tc.desktop+"/"+tc.session, err)
		if len(env.ydotoolCalls) != 0 {
			t.Errorf("desktop %q session %q: %d ydotool calls, want 0", tc.desktop, tc.session, len(env.ydotoolCalls))
		}
	}
}

func TestInputTypeKWinMalformedRefuses(t *testing.T) {
	// Malformed helper output is a verification failure,
	// never an empty desktop: garbage, no window list, a
	// null list, a wrong-typed list, and a helper that
	// cannot even be installed all refuse.
	for _, raw := range []string{
		`not json`,
		`{"cursor": {"x": 1, "y": 2}}`,
		`{"cursor": {"x": 1, "y": 2}, "kwin_windows": null}`,
		`{"cursor": {"x": 1, "y": 2}, "kwin_windows": "nope"}`,
	} {
		env := newFakeInputEnv(t)
		setKWinRequiredEnv(t, env, "KDE")
		env.tool.runKWinHelper = func(ctx context.Context, helperPath string) ([]byte, error) {
			return []byte(raw), nil
		}
		err := env.callErr(t, `{"op": "type", "text": "secret"}`)
		assertDeniedKWin(t, raw, err)
		if len(env.ydotoolCalls) != 0 {
			t.Errorf("raw %q: %d ydotool calls, want 0", raw, len(env.ydotoolCalls))
		}
	}
	env := newFakeInputEnv(t)
	setKWinRequiredEnv(t, env, "KDE")
	env.tool.writeKWinHelper = func() (string, error) { return "", errors.New("cannot install helper") }
	err := env.callErr(t, `{"op": "key", "key": "Return"}`)
	assertDeniedKWin(t, "writeKWinHelper failure", err)
	if len(env.ydotoolCalls) != 0 {
		t.Errorf("writeKWinHelper failure: %d ydotool calls, want 0", len(env.ydotoolCalls))
	}
}

func TestInputTypeKWinDownNoTreeXdotoolCleanRefuses(t *testing.T) {
	// No tree either: clean XWayland titles alone made the
	// enumeration "available" before round 5. On Plasma
	// Wayland they verify nothing about native windows.
	// Pure Wayland (no DISPLAY at all) with a clean tree is
	// the same refusal.
	env := newFakeInputEnv(t)
	setKWinRequiredEnv(t, env, "KDE")
	env.treeErr = true
	env.oracleErr = true
	err := env.callErr(t, `{"op": "type", "text": "secret"}`)
	assertDeniedKWin(t, "no tree, xdotool clean", err)
	if len(env.ydotoolCalls) != 0 {
		t.Errorf("no tree: %d ydotool calls, want 0", len(env.ydotoolCalls))
	}

	env = newFakeInputEnv(t)
	setKWinRequiredEnv(t, env, "KDE")
	env.setSessionEnv(t, "DISPLAY", "")
	env.oracleErr = true
	err = env.callErr(t, `{"op": "key", "key": "Return"}`)
	assertDeniedKWin(t, "pure wayland, clean tree", err)
	if len(env.ydotoolCalls) != 0 {
		t.Errorf("pure wayland: %d ydotool calls, want 0", len(env.ydotoolCalls))
	}
}

func TestInputPointOpsAndMoveKWinDownPlasmaRefuseExplicitly(t *testing.T) {
	// Click/scroll/drag already failed via the cursor oracle
	// in this cell; move did too. All four now refuse
	// explicitly (denied, KWin named) before any ydotool
	// call, instead of passing the sensitive check on a
	// clean-but-unverified screen.
	for _, args := range []string{
		`{"op": "move", "x": 500, "y": 300}`,
		`{"op": "click", "x": 500, "y": 300}`,
		`{"op": "scroll", "x": 500, "y": 300, "delta_y": 3}`,
		`{"op": "drag", "from_x": 500, "from_y": 300, "to_x": 600, "to_y": 350}`,
	} {
		resetGroundSnapshots()
		registerFreshGrounding()
		env := newFakeInputEnv(t)
		setKWinRequiredEnv(t, env, "KDE")
		env.oracleErr = true
		err := env.callErr(t, args)
		assertDeniedKWin(t, args, err)
		if len(env.ydotoolCalls) != 0 {
			t.Errorf("ExecuteResult(%s): %d ydotool calls, want 0", args, len(env.ydotoolCalls))
		}
	}
}

func TestInputTypeKWinDownNonPlasmaAndX11Preserved(t *testing.T) {
	// The partial/tree policy is preserved where KWin is not
	// required: known non-Plasma Wayland (GNOME, sway) with
	// a clean tree + clean xdotool titles still types, and
	// X11 (WAYLAND_DISPLAY unset, even with a KDE desktop
	// string) is unaffected by a dead KWin helper.
	for _, desktop := range []string{"GNOME", "sway"} {
		env := newFakeInputEnv(t)
		setKWinRequiredEnv(t, env, desktop)
		env.oracleErr = true
		res := env.call(t, `{"op": "type", "text": "hello"}`)
		if s := parseInputSummary(t, res); s.CharsTyped != 5 {
			t.Errorf("desktop %q: summary = %+v, want 5 chars typed", desktop, s)
		}
	}
	env := newFakeInputEnv(t) // DISPLAY=:1, WAYLAND_DISPLAY=""
	env.setSessionEnv(t, "XDG_CURRENT_DESKTOP", "KDE")
	env.setSessionEnv(t, "XDG_SESSION_TYPE", "x11")
	env.oracleErr = true
	env.xdotoolTitles = []string{"Firefox"}
	res := env.call(t, `{"op": "key", "key": "Return"}`)
	if s := parseInputSummary(t, res); s.Key == "" {
		t.Errorf("X11 key summary = %+v, want the key pressed", s)
	}
}

func TestInputPlasmaKWinVerifiedStillActs(t *testing.T) {
	// KWin up and clean on Plasma Wayland: type and move
	// proceed, and the precise-box exception is intact — a
	// click outside a KWin-corrected sensitive tree window
	// is allowed even though its sens flag is present (the
	// pre-press gate judges verification, not sens flags).
	env := newFakeInputEnv(t)
	setKWinRequiredEnv(t, env, "KDE")
	env.kwinWindows = []kwinWindow{
		{Class: "firefox", Active: true, FG: [4]int{0, 29, 1920, 1080}, CG: [4]int{0, 29, 1920, 1080}},
	}
	res := env.call(t, `{"op": "type", "text": "hello"}`)
	if s := parseInputSummary(t, res); s.CharsTyped != 5 {
		t.Errorf("type summary = %+v, want 5 chars typed", s)
	}
	env.advance()
	res = env.call(t, `{"op": "move", "x": 500, "y": 300}`)
	if s := parseInputSummary(t, res); !s.Reached {
		t.Errorf("move summary = %+v, want reached", s)
	}

	resetGroundSnapshots()
	registerFreshGrounding()
	env = newFakeInputEnv(t)
	setKWinRequiredEnv(t, env, "KDE")
	env.tree = sensitiveInputTreeJSON()
	env.kwinWindows = []kwinWindow{
		{Class: "keepassxc", Active: false, FG: [4]int{100, 129, 800, 600}, CG: [4]int{100, 129, 800, 600}, Sens: "keepass"},
		{Class: "firefox", Active: true, FG: [4]int{0, 29, 1920, 1080}, CG: [4]int{0, 29, 1920, 1080}},
	}
	res = env.call(t, `{"op": "click", "x": 500, "y": 110}`)
	if s := parseInputSummary(t, res); !s.Reached {
		t.Errorf("click outside the corrected sensitive box: summary = %+v, want reached", s)
	}
}

func TestInputTypeKWinDownSensitiveTreeNamesCategory(t *testing.T) {
	// A known sensitive hit still refuses with its category
	// (never the title) even when KWin is also down — the
	// unverified refusal is for the clean-but-unverified
	// screen, it does not mask a known hit.
	env := newFakeInputEnv(t)
	setKWinRequiredEnv(t, env, "KDE")
	env.tree = sensitiveInputTreeJSON()
	env.oracleErr = true
	err := env.callErr(t, `{"op": "type", "text": "secret"}`)
	if !strings.Contains(err.Error(), "password manager") || strings.Contains(err.Error(), "KeePassXC") {
		t.Errorf("err = %v, want category-only password-manager refusal", err)
	}
	if len(env.ydotoolCalls) != 0 {
		t.Errorf("got %d ydotool calls, want 0", len(env.ydotoolCalls))
	}
}

func TestInputTypeRecheckKWinDiesRefuses(t *testing.T) {
	// TOCTOU: KWin verified clean at the sensitive check,
	// then dies before the keystrokes. The AT-SPI fallback
	// focus still matches the checked Firefox — before
	// round 5 that equality let the type fire. Now the lost
	// verification itself refuses.
	for _, args := range []string{
		`{"op": "type", "text": "secret"}`,
		`{"op": "key", "key": "Return"}`,
	} {
		env := newFakeInputEnv(t)
		setKWinRequiredEnv(t, env, "KDE")
		env.kwinWindows = []kwinWindow{
			{Class: "firefox", Active: true, FG: [4]int{0, 29, 1920, 1080}, CG: [4]int{0, 29, 1920, 1080}},
		}
		calls := 0
		orig := env.tool.runKWinHelper
		env.tool.runKWinHelper = func(ctx context.Context, helperPath string) ([]byte, error) {
			calls++
			if calls > 1 { // windowInfo verified; re-check dies
				return nil, errors.New("fake KWin helper failure")
			}
			return orig(ctx, helperPath)
		}
		err := env.callErr(t, args)
		if !strings.Contains(err.Error(), "KWin window list unavailable") {
			t.Errorf("ExecuteResult(%s) err = %v, want the KWin-unverified refusal from the re-check", args, err)
		}
		if len(env.ydotoolCalls) != 0 {
			t.Errorf("ExecuteResult(%s): %d ydotool calls, want 0", args, len(env.ydotoolCalls))
		}
	}
}

func TestInputPointOpsKWinDiesBeforePressRefuse(t *testing.T) {
	// TOCTOU sweep for the press/wheel: KWin verified at the
	// sensitive check and through the closed-loop move, then
	// dies before the act. The press must not fire blind.
	// failAfter counts the helper reads that still succeed:
	// click/scroll = check + move + two staged-leg
	// corrections (the pre-click focus read already
	// tolerates failure), drag = two endpoint checks + move
	// + two staged-leg corrections.
	for _, tc := range []struct {
		args      string
		failAfter int
	}{
		{`{"op": "click", "x": 500, "y": 300}`, 4},
		{`{"op": "scroll", "x": 500, "y": 300, "delta_y": 3}`, 4},
		{`{"op": "drag", "from_x": 500, "from_y": 300, "to_x": 600, "to_y": 350}`, 5},
	} {
		resetGroundSnapshots()
		registerFreshGrounding()
		env := newFakeInputEnv(t)
		setKWinRequiredEnv(t, env, "KDE")
		env.kwinWindows = []kwinWindow{
			{Class: "firefox", Active: true, FG: [4]int{0, 29, 1920, 1080}, CG: [4]int{0, 29, 1920, 1080}},
		}
		calls := 0
		orig := env.tool.runKWinHelper
		env.tool.runKWinHelper = func(ctx context.Context, helperPath string) ([]byte, error) {
			calls++
			if calls > tc.failAfter {
				return nil, errors.New("fake KWin helper failure")
			}
			return orig(ctx, helperPath)
		}
		err := env.callErr(t, tc.args)
		if !strings.Contains(err.Error(), "KWin window list unavailable") {
			t.Errorf("ExecuteResult(%s) err = %v, want the KWin-unverified refusal before the press", tc.args, err)
		}
		for _, c := range env.ydotoolCalls {
			if len(c.args) > 0 && (c.args[0] == "click" || (c.args[0] == "mousemove" && len(c.args) > 1 && c.args[1] == "--wheel")) {
				t.Errorf("ExecuteResult(%s): press/wheel fired despite lost verification: %v", tc.args, c.args)
			}
		}
	}
}
