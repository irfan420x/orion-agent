package tools

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// atspiclick560 (Atlas pivot 4b193ee7): on a known non-Plasma
// desktop (GNOME Wayland) the KWin cursor oracle can never
// answer, so pointer ops died in doMove->readCursor. A snapshot
// left-click must actuate via the AT-SPI Action interface
// instead (no oracle, no ydotool daemon, no cursor), impossible
// pointer ops must refuse fast with the working path named, and
// no input call may spawn the KWin helper where KWin cannot
// exist. Plasma/unknown cursor behaviour is pinned unchanged.

func gnomeInputEnv(t *testing.T) *fakeInputEnv {
	t.Helper()
	env := newFakeInputEnv(t)
	env.setSessionEnv(t, "WAYLAND_DISPLAY", "wayland-1")
	env.setSessionEnv(t, "XDG_CURRENT_DESKTOP", "GNOME")
	env.oracleErr = true // KWin can never answer here
	return env
}

func registerClick560Snapshot(role, name string) {
	resetGroundSnapshots()
	groundSnapshots.register("g-click560", 0, time.Now(), []groundElement{
		{ID: 1, Role: role, Name: name, Centre: groundPoint{X: 960, Y: 403}},
	}, nil)
}

func TestInputGNOMESnapshotClickViaAtspiAction(t *testing.T) {
	registerClick560Snapshot("push button", "Play")
	env := gnomeInputEnv(t)
	// No ydotool daemon: the AT-SPI path must not need it.
	env.tool.socketPath = func() (string, error) { return env.socketPath + "-absent", nil }
	var got atspiClickRequest
	env.tool.runAtspiClick = func(ctx context.Context, req atspiClickRequest) (atspiClickResult, error) {
		got = req
		return atspiClickResult{Acted: true, Action: "click", Clicks: req.Clicks}, nil
	}
	res := env.call(t, `{"op":"click","snapshot_id":"g-click560","element_id":1}`)
	sum := parseInputSummary(t, res)
	if sum.ClickVia != "atspi_action" {
		t.Errorf("click_via = %q, want atspi_action (summary %+v)", sum.ClickVia, sum)
	}
	if sum.ClickVerified {
		t.Errorf("click_verified = true: do_action return is a hint, not proof of effect")
	}
	if !strings.Contains(sum.Warning, "AT-SPI") || !strings.Contains(sum.Warning, "verify") {
		t.Errorf("warning = %q, want honest AT-SPI verify-before-retry wording", sum.Warning)
	}
	if env.kwinCalls != 0 {
		t.Errorf("KWin helper calls = %d, want 0 on GNOME", env.kwinCalls)
	}
	if len(env.ydotoolCalls) != 0 {
		t.Errorf("ydotool calls = %d, want 0", len(env.ydotoolCalls))
	}
	if got.Role != "push button" || got.Name != "Play" || got.Clicks != 1 {
		t.Errorf("helper request = %+v, want push button/Play/1", got)
	}
	if sum.Element == nil || sum.Element.ElementID != 1 {
		t.Errorf("element = %+v, want snapshot element 1", sum.Element)
	}
}

func TestInputGNOMESensitiveClickRefusedBeforeHelper(t *testing.T) {
	registerClick560Snapshot("push button", "Play")
	env := gnomeInputEnv(t)
	env.tree = sensitiveInputTreeJSON()
	called := false
	env.tool.runAtspiClick = func(ctx context.Context, req atspiClickRequest) (atspiClickResult, error) {
		called = true
		return atspiClickResult{Acted: true, Action: "click", Clicks: 1}, nil
	}
	env.callErr(t, `{"op":"click","snapshot_id":"g-click560","element_id":1}`)
	if called {
		t.Errorf("AT-SPI click helper called on a sensitive screen")
	}
}

func TestInputGNOMEPointerOpsRefuseFastActionable(t *testing.T) {
	registerClick560Snapshot("push button", "Play")
	for _, args := range []string{
		`{"op":"move","x":100,"y":100}`,
		`{"op":"click","snapshot_id":"g-click560","element_id":1,"button":"right"}`,
		`{"op":"scroll","snapshot_id":"g-click560","element_id":1,"delta_y":3}`,
		`{"op":"drag","snapshot_id":"g-click560","element_id":1,"to_x":200,"to_y":200}`,
	} {
		env := gnomeInputEnv(t)
		called := false
		env.tool.runAtspiClick = func(ctx context.Context, req atspiClickRequest) (atspiClickResult, error) {
			called = true
			return atspiClickResult{Acted: true}, nil
		}
		err := env.callErr(t, args)
		if !strings.Contains(err.Error(), "snapshot") || !strings.Contains(err.Error(), "AT-SPI") {
			t.Errorf("%s: err = %v, want fast refusal naming snapshot AT-SPI click path", args, err)
		}
		if env.kwinCalls != 0 || len(env.ydotoolCalls) != 0 || called {
			t.Errorf("%s: kwin=%d ydotool=%d helper=%v, want all zero (fast refuse)", args, env.kwinCalls, len(env.ydotoolCalls), called)
		}
	}
}

func TestInputGNOMETypeNoKWinBurn(t *testing.T) {
	env := gnomeInputEnv(t)
	env.call(t, `{"op":"type","text":"hello"}`)
	if env.kwinCalls != 0 {
		t.Errorf("KWin helper calls = %d, want 0 on GNOME type", env.kwinCalls)
	}
	if len(env.ydotoolCalls) != 1 || env.ydotoolCalls[0].args[0] != "type" {
		t.Errorf("ydotool calls = %+v, want one type call", env.ydotoolCalls)
	}
}

func TestInputGNOMEClickHelperFailureVerbatim(t *testing.T) {
	registerClick560Snapshot("push button", "Play")
	env := gnomeInputEnv(t)
	env.tool.runAtspiClick = func(ctx context.Context, req atspiClickRequest) (atspiClickResult, error) {
		return atspiClickResult{}, errors.New(`element push button "Play" has no click action (actions: focus)`)
	}
	err := env.callErr(t, `{"op":"click","snapshot_id":"g-click560","element_id":1}`)
	if !strings.Contains(err.Error(), "has no click action") {
		t.Errorf("err = %v, want helper reason verbatim", err)
	}
}

// Innocent: Plasma snapshot click keeps the cursor path and
// never touches the AT-SPI click helper.
func TestInputPlasmaSnapshotClickStaysCursorPath(t *testing.T) {
	resetGroundSnapshots()
	registerSignInSnapshot()
	env := newFakeInputEnv(t)
	env.setSessionEnv(t, "WAYLAND_DISPLAY", "wayland-1")
	env.setSessionEnv(t, "XDG_CURRENT_DESKTOP", "KDE")
	env.kwinWindows = firefoxKWinWindow(0)
	env.tree = treeWithButtonJSON(910, 378, 100, 50)
	env.tool.runAtspiClick = func(ctx context.Context, req atspiClickRequest) (atspiClickResult, error) {
		t.Errorf("AT-SPI click helper called on Plasma")
		return atspiClickResult{}, nil
	}
	res := env.call(t, `{"op":"click","snapshot_id":"g-test-1","element_id":1}`)
	sum := parseInputSummary(t, res)
	if sum.ClickVia == "atspi_action" {
		t.Errorf("click_via = atspi_action on Plasma, want cursor path")
	}
	if len(env.clickCalls()) != 1 {
		t.Errorf("ydotool click calls = %d, want 1", len(env.clickCalls()))
	}
}
