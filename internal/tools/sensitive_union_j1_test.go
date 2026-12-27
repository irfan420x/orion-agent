// M-J1 fix round 4: the sensitive-window union must not be
// weaker on one capture/action path than another.
//
// P2-1: ground on known non-Plasma Wayland never unioned the
// xdotool (XWayland) titles screenshot refuses on — a sensitive
// XWayland Qt window with no AT-SPI bridge was captured under a
// clean tree, labelled partial, with the verified mark skipping
// the embedded screenshot check. Ground now unions xdotool
// titles for REFUSAL whenever DISPLAY is set and KWin has not
// verified; on Wayland that union is refusal-only (a clean
// xdotool list never upgrades partial to ok, and never rescues
// a tree-less grounding).
//
// P2-2: input's windowInfo with a tree present used tree titles
// only — no xdotool union on X11/non-Plasma Wayland, and only
// the ACTIVE KWin window's sens flag — so type/key/click/scroll/
// drag proceeded beside a visible sensitive window the tree
// could not see. windowInfo now unions xdotool titles (DISPLAY
// set, KWin unverified) and every KWin sens flag; a sensitive
// window seen only through those sources has no precise box, so
// point ops refuse outright (the precise-box exception is only
// for tree windows with a KWin-corrected box).
package tools

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// --- P2-1: ground, known non-Plasma Wayland ---

func TestGroundNonPlasmaWaylandSensitiveXdotoolTitleRefuses(t *testing.T) {
	for _, desktop := range []string{"GNOME", "sway"} {
		resetGroundSnapshots()
		env := groundWaylandEnv(t, desktop) // DISPLAY=:1 (XWayland), clean tree
		env.tool.shot.windowTitles = func(ctx context.Context) ([]string, error) {
			return []string{"Firefox", "Bitwarden — Vault"}, nil
		}
		_, err := env.tool.ExecuteResult(context.Background(), json.RawMessage(`{}`))
		if err == nil {
			t.Errorf("desktop %q: sensitive XWayland xdotool title with clean tree = nil, want denial", desktop)
			continue
		}
		var terr *ToolError
		if !errors.As(err, &terr) || terr.Kind != "denied" {
			t.Errorf("desktop %q: error = %v, want denied ToolError", desktop, err)
		}
		if !strings.Contains(err.Error(), "password manager") {
			t.Errorf("desktop %q: refusal = %q, want the category (never the title)", desktop, err.Error())
		}
		if strings.Contains(err.Error(), "Bitwarden") {
			t.Errorf("desktop %q: refusal names the window title %q", desktop, err.Error())
		}
		if env.helperCalled {
			t.Errorf("desktop %q: xdotool refusal still ran the AT-SPI walk", desktop)
		}
		if env.captures != 0 {
			t.Errorf("desktop %q: sensitive refusal still captured %d screenshot(s)", desktop, env.captures)
		}
	}
}

func TestGroundNonPlasmaWaylandXdotoolCleanStaysPartial(t *testing.T) {
	// Refusal-only union: a clean xdotool list on non-Plasma
	// Wayland is consulted (XWayland windows checked) but must
	// NOT upgrade the label to ok — native Wayland windows are
	// still unseen by every source except the tree.
	resetGroundSnapshots()
	env := groundWaylandEnv(t, "GNOME")
	called := false
	env.tool.shot.windowTitles = func(ctx context.Context) ([]string, error) {
		called = true
		return []string{"Firefox", "Kate — notes.txt"}, nil
	}
	res := env.call(t, `{}`)
	if !called {
		t.Errorf("xdotool titles never consulted on non-Plasma Wayland with DISPLAY set")
	}
	if got := groundSensitiveCheck(t, res); got != "partial" {
		t.Errorf("sensitive_check = %q, want partial (xdotool-clean must not upgrade non-Plasma Wayland to ok)", got)
	}
}

func TestGroundNonPlasmaWaylandXdotoolCleanNoTreeStillRefuses(t *testing.T) {
	// Refusal-only also means no rescue: with no tree and no
	// KWin, a clean XWayland list does not verify the native
	// Wayland screen — the fail-closed gate still refuses.
	resetGroundSnapshots()
	env := groundWaylandEnv(t, "GNOME")
	env.helperOK = false
	_, err := env.tool.ExecuteResult(context.Background(), json.RawMessage(`{}`))
	if err == nil {
		t.Fatal("non-Plasma Wayland, no tree, xdotool clean = nil, want fail-closed denial")
	}
	if env.captures != 0 {
		t.Errorf("fail-closed refusal still captured %d screenshot(s)", env.captures)
	}
}

func TestGroundPlasmaKWinVerifiedSkipsXdotool(t *testing.T) {
	// KWin verified every window (XWayland included): the
	// xdotool union is not consulted and cannot refuse what
	// KWin already cleared.
	resetGroundSnapshots()
	env := groundWaylandEnv(t, "KDE")
	env.kwinOK = true
	env.kwin = kwinReconciledJSON()
	called := false
	env.tool.shot.windowTitles = func(ctx context.Context) ([]string, error) {
		called = true
		return []string{"Bitwarden — Vault"}, nil
	}
	res := env.call(t, `{}`)
	if called {
		t.Errorf("xdotool consulted despite KWin verification")
	}
	if got := groundSensitiveCheck(t, res); got != "ok" {
		t.Errorf("sensitive_check = %q, want ok (KWin + tree verified)", got)
	}
}

func TestGroundXdotoolFailureActiveSensitiveRefuses(t *testing.T) {
	// Same-class sweep: screenshot falls back to the active
	// window when the xdotool list fails and refuses on a
	// sensitive active title. Ground must not capture what
	// that fallback refuses — on non-Plasma Wayland and X11.
	for _, tc := range []struct {
		name string
		env  func(t *testing.T) *fakeGroundEnv
	}{
		{"non-plasma wayland", func(t *testing.T) *fakeGroundEnv { return groundWaylandEnv(t, "GNOME") }},
		{"x11", func(t *testing.T) *fakeGroundEnv { return groundX11Env(t) }},
	} {
		resetGroundSnapshots()
		env := tc.env(t)
		env.tool.shot.windowTitles = func(ctx context.Context) ([]string, error) {
			return nil, errors.New("xdotool search failed")
		}
		env.tool.shot.activeWindow = func(ctx context.Context) (string, error) {
			return "Bitwarden — Vault", nil
		}
		_, err := env.tool.ExecuteResult(context.Background(), json.RawMessage(`{}`))
		if err == nil {
			t.Errorf("%s: sensitive active window after xdotool failure = nil, want denial", tc.name)
			continue
		}
		if !strings.Contains(err.Error(), "password manager") || strings.Contains(err.Error(), "Bitwarden") {
			t.Errorf("%s: refusal = %q, want category only", tc.name, err.Error())
		}
		if env.captures != 0 {
			t.Errorf("%s: refusal still captured %d screenshot(s)", tc.name, env.captures)
		}
	}
}

func TestGroundPostCaptureKWinSensitiveRefuses(t *testing.T) {
	// Same-class TOCTOU: a sensitive window appearing between
	// the pre-capture KWin check and the capture must not be
	// returned — the post-capture KWin re-read already exists
	// for movement, so it refuses on a sens flag too and the
	// captured image is discarded, never handed back.
	resetGroundSnapshots()
	env := groundWaylandEnv(t, "KDE")
	env.kwinOK = true
	calls := 0
	env.tool.runKWinHelper = func(ctx context.Context, helperPath string) ([]byte, error) {
		env.kwinCalled = true
		calls++
		if calls == 1 {
			return []byte(kwinFirefoxJSON()), nil
		}
		return []byte(`{"kwin_windows": [{"cls": "firefox", "active": true, "fg": [0, 29, 1920, 1080], "cg": [0, 29, 1920, 1080]}, {"cls": "keepassxc", "active": false, "fg": [100, 129, 800, 600], "cg": [100, 129, 800, 600], "sens": "keepass"}]}`), nil
	}
	res, err := env.tool.ExecuteResult(context.Background(), json.RawMessage(`{}`))
	if err == nil {
		t.Fatal("sensitive window appearing before capture = nil, want denial")
	}
	var terr *ToolError
	if !errors.As(err, &terr) || terr.Kind != "denied" {
		t.Errorf("error = %v, want denied ToolError", err)
	}
	if len(res.Images) != 0 {
		t.Errorf("refusal returned %d image(s) — the capture must be discarded", len(res.Images))
	}
	// Slice 4 (D9): the inner screenshot file is deleted, no
	// snapshot is registered, exactly one capture happened.
	if files := scap4Files(t, env); len(files) != 0 {
		t.Errorf("refusal left screenshot file(s) %v, want none", files)
	}
	if len(groundSnapshots.snapshots) != 0 {
		t.Errorf("refusal registered %d snapshot(s), want none", len(groundSnapshots.snapshots))
	}
	if env.captures != 1 {
		t.Errorf("captures = %d, want exactly 1", env.captures)
	}
}

// --- P2-2: input windowInfo union ---

func TestInputXdotoolOnlySensitiveRefusesAllOps(t *testing.T) {
	// Clean tree, sensitive window visible only to xdotool
	// (Qt, no AT-SPI bridge) on GNOME: every guarded op
	// refuses with a true, title-free reason and zero
	// dispatch. type/key reach the sensitive check and name
	// the category; cursor click/scroll/drag cannot dispatch
	// on GNOME at all (atspiclick560), so the earlier
	// desktop-capability gate is the true reason — demanding
	// the password-manager wording there would force a
	// pointless AT-SPI walk for an op that can never run.
	// Move stays allowed beside a verified sensitive window
	// on a cursor-oracle desktop (position is not an effect).
	ops := []struct{ args, want string }{
		{`{"op": "type", "text": "secret"}`, "password manager"},
		{`{"op": "key", "key": "Return"}`, "password manager"},
		{`{"op": "click", "x": 1500, "y": 900}`, "not available on this desktop"},
		{`{"op": "scroll", "x": 1500, "y": 900, "delta_y": 3}`, "not available on this desktop"},
		{`{"op": "drag", "from_x": 1500, "from_y": 900, "to_x": 1600, "to_y": 950}`, "not available on this desktop"},
	}
	for _, op := range ops {
		args := op.args
		resetGroundSnapshots()
		registerFreshGrounding()
		env := newFakeInputEnv(t)
		env.setSessionEnv(t, "WAYLAND_DISPLAY", "wayland-1")
		env.setSessionEnv(t, "XDG_CURRENT_DESKTOP", "GNOME")
		env.xdotoolTitles = []string{"Firefox", "Bitwarden — Vault"}
		err := env.callErr(t, args)
		if !strings.Contains(err.Error(), op.want) {
			t.Errorf("ExecuteResult(%s) err = %v, want refusal containing %q", args, err, op.want)
		}
		if strings.Contains(err.Error(), "Bitwarden") {
			t.Errorf("ExecuteResult(%s) refusal names the title: %v", args, err)
		}
		if len(env.ydotoolCalls) != 0 {
			t.Errorf("ExecuteResult(%s): %d ydotool calls, want 0 (refused before acting)", args, len(env.ydotoolCalls))
		}
	}
	// Move is still allowed beside it.
	env := newFakeInputEnv(t)
	env.xdotoolTitles = []string{"Bitwarden — Vault"}
	res := env.call(t, `{"op": "move", "x": 960, "y": 540}`)
	if s := parseInputSummary(t, res); !s.Reached {
		t.Errorf("move summary = %+v, want reached", s)
	}
}

func TestInputKWinNonActiveSensitiveRefuses(t *testing.T) {
	// Clean tree, clean xdotool, but a NON-active KWin window
	// carries a sens flag: ground/screenshot refuse on it, so
	// type/key and point ops must too — the precise-box
	// exception does not apply (no tree box for it).
	kwin := []kwinWindow{
		{Class: "firefox", Active: true, FG: [4]int{0, 29, 1920, 1080}, CG: [4]int{0, 29, 1920, 1080}},
		{Class: "keepassxc", Active: false, FG: [4]int{100, 129, 800, 600}, CG: [4]int{100, 129, 800, 600}, Sens: "keepass"},
	}
	for _, args := range []string{
		`{"op": "type", "text": "secret"}`,
		`{"op": "key", "key": "Return"}`,
		`{"op": "click", "x": 1500, "y": 900}`,
		`{"op": "scroll", "x": 1500, "y": 900, "delta_y": 3}`,
	} {
		resetGroundSnapshots()
		registerFreshGrounding()
		env := newFakeInputEnv(t)
		env.kwinWindows = kwin
		err := env.callErr(t, args)
		if !strings.Contains(err.Error(), "password manager") {
			t.Errorf("ExecuteResult(%s) err = %v, want the password-manager refusal", args, err)
		}
		if len(env.ydotoolCalls) != 0 {
			t.Errorf("ExecuteResult(%s): %d ydotool calls, want 0", args, len(env.ydotoolCalls))
		}
	}
	// No tree either: xdotool clean, KWin non-active sens.
	env := newFakeInputEnv(t)
	env.treeErr = true
	env.xdotoolTitles = []string{"Firefox"}
	env.kwinWindows = kwin
	err := env.callErr(t, `{"op": "type", "text": "secret"}`)
	if !strings.Contains(err.Error(), "password manager") {
		t.Errorf("no-tree type err = %v, want the password-manager refusal", err)
	}
}

func TestInputKWinSensitiveMatchingTreeWindowKeepsPreciseBox(t *testing.T) {
	// The precise-box exception is for tree windows: a KWin
	// sens flag that uniquely matches the tree's sensitive
	// window (same class+size, corrected box) is that same
	// window — a click outside its corrected box stays allowed.
	resetGroundSnapshots()
	registerFreshGrounding()
	env := newFakeInputEnv(t)
	env.tree = sensitiveInputTreeJSON()
	env.kwinWindows = []kwinWindow{
		{Class: "keepassxc", Active: false, FG: [4]int{100, 129, 800, 600}, CG: [4]int{100, 129, 800, 600}, Sens: "keepass"},
		{Class: "firefox", Active: true, FG: [4]int{0, 29, 1920, 1080}, CG: [4]int{0, 29, 1920, 1080}},
	}
	res := env.call(t, `{"op": "click", "x": 500, "y": 110}`)
	if s := parseInputSummary(t, res); !s.Reached {
		t.Errorf("click outside the corrected sensitive box: summary = %+v, want reached", s)
	}
}

func TestInputKWinExtraSensitiveBeyondTreeRefusesClick(t *testing.T) {
	// Tree sensitive window precisely placed, PLUS another
	// KWin-only sensitive window: the extra one has no precise
	// box, so the click refuses outright even outside the
	// tree window's box.
	resetGroundSnapshots()
	registerFreshGrounding()
	env := newFakeInputEnv(t)
	env.tree = sensitiveInputTreeJSON()
	env.kwinWindows = []kwinWindow{
		{Class: "keepassxc", Active: false, FG: [4]int{100, 129, 800, 600}, CG: [4]int{100, 129, 800, 600}, Sens: "keepass"},
		{Class: "bitwarden", Active: false, FG: [4]int{1200, 100, 700, 500}, CG: [4]int{1200, 100, 700, 500}, Sens: "bitwarden"},
		{Class: "firefox", Active: true, FG: [4]int{0, 29, 1920, 1080}, CG: [4]int{0, 29, 1920, 1080}},
	}
	err := env.callErr(t, `{"op": "click", "x": 500, "y": 110}`)
	if !strings.Contains(err.Error(), "password manager") {
		t.Errorf("err = %v, want the password-manager refusal", err)
	}
	if got := len(env.clickCalls()); got != 0 {
		t.Errorf("got %d click calls, want 0", got)
	}
}

func TestInputXdotoolFailureActiveSensitiveRefusesType(t *testing.T) {
	// Same-class sweep, input leg: xdotool list fails, tree is
	// clean, but the active XWayland window is sensitive
	// (screenshot's fallback signal) — type refuses.
	env := newFakeInputEnv(t)
	env.xdotoolErr = true
	env.tool.shot.activeWindow = func(ctx context.Context) (string, error) {
		return "Bitwarden — Vault", nil
	}
	err := env.callErr(t, `{"op": "type", "text": "secret"}`)
	if !strings.Contains(err.Error(), "password manager") || strings.Contains(err.Error(), "Bitwarden") {
		t.Errorf("err = %v, want category-only password-manager refusal", err)
	}
	if len(env.ydotoolCalls) != 0 {
		t.Errorf("got %d ydotool calls, want 0", len(env.ydotoolCalls))
	}
}

func TestInputTypeRecheckRefusesNewNonActiveSensitive(t *testing.T) {
	// TOCTOU sweep: a non-active sensitive window appearing
	// between the type check and the keystrokes — the focus
	// re-check re-reads the KWin list, so it refuses on any
	// sens flag in that list, not only the active window's.
	env := newFakeInputEnv(t)
	env.kwinWindows = []kwinWindow{
		{Class: "firefox", Active: true, FG: [4]int{0, 29, 1920, 1080}, CG: [4]int{0, 29, 1920, 1080}},
	}
	calls := 0
	orig := env.tool.runKWinHelper
	env.tool.runKWinHelper = func(ctx context.Context, helperPath string) ([]byte, error) {
		calls++
		if calls > 1 {
			env.kwinWindows = []kwinWindow{
				{Class: "firefox", Active: true, FG: [4]int{0, 29, 1920, 1080}, CG: [4]int{0, 29, 1920, 1080}},
				{Class: "keepassxc", Active: false, FG: [4]int{100, 129, 800, 600}, CG: [4]int{100, 129, 800, 600}, Sens: "keepass"},
			}
		}
		return orig(ctx, helperPath)
	}
	err := env.callErr(t, `{"op": "type", "text": "secret"}`)
	if !strings.Contains(err.Error(), "password manager") {
		t.Errorf("err = %v, want the password-manager refusal from the focus re-check", err)
	}
	if len(env.ydotoolCalls) != 0 {
		t.Errorf("got %d ydotool calls, want 0", len(env.ydotoolCalls))
	}
}
