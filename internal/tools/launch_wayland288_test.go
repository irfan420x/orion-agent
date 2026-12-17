package tools

// r288 browser-first: Wayland window-evidence fallback.
// wmctrl enumerates X11/XWayland windows only; on a native
// Wayland session an empty/failed list is NOT proof no window
// opened. The result must say so in evidence fields and name
// the portal-screenshot fallback (pixels+vision = proof;
// process/session presence = hint only), never a false
// verified/none claim.

import (
	"strings"
	"testing"
)

func waylandSession(lt *launchTool) {
	lt.sessionEnv = func() launchSessionState {
		return launchSessionState{display: true, wayland: true}
	}
}

// Wayland + wmctrl succeeds empty + process unverified:
// window is not-checked (not "none seen"), method names the
// unreliable enumeration, fallback is one portal screenshot.
func TestLaunchWaylandEmptyWmctrlNotProofOfAbsence(t *testing.T) {
	lt, starts := urlHandlerTool("/usr/bin/xdg-open %U", "/usr/lib/opera/opera")
	waylandSession(lt)
	lt.windowScan = func() ([]string, bool) { return nil, true }
	msg := launchExec(t, lt, "https://example.com/", "url")
	if *starts != 1 {
		t.Fatalf("started %d, want 1: %q", *starts, msg)
	}
	wantContains(t, msg,
		"terminal state: unknown",
		"window=not-checked",
		"window-method=wmctrl-wayland-unreliable",
		"window-evidence-class=none",
		"fallback=portal-screenshot",
		"do not probe with wmctrl/xdotool",
	)
	if strings.Contains(msg, "window: none seen") {
		t.Errorf("empty wmctrl list on Wayland reported as proof of absence: %q", msg)
	}
}

// Wayland + wmctrl unavailable + process verified: process is
// a hint the window exists, never window proof.
func TestLaunchWaylandWmctrlFailProcessIsHintOnly(t *testing.T) {
	lt := folderTool()
	waylandSession(lt)
	lt.start = func(string, []string, []string) (int, error) { return 61001, nil }
	lt.procScan = appears(61002, "/usr/bin/nautilus --new-window /home/owner/Downloads")
	lt.windowScan = func() ([]string, bool) { return nil, false }
	msg := launchExec(t, lt, "/home/owner/Downloads", "file")
	wantContains(t, msg,
		"terminal state: verified",
		"evidence: process=verified",
		"window=not-checked",
		"window-method=wmctrl-wayland-unreliable",
		"window-evidence-class=hint",
		"fallback=portal-screenshot",
		"do NOT claim a window/tab is open",
	)
}

// Wayland + a bound wmctrl title (XWayland app) stays proof:
// no fallback needed.
func TestLaunchWaylandBoundTitleStaysProof(t *testing.T) {
	lt := folderTool()
	waylandSession(lt)
	lt.start = func(string, []string, []string) (int, error) { return 61001, nil }
	lt.procScan = appears(61002, "/usr/bin/nautilus --new-window /home/owner/Downloads")
	scans := 0
	lt.windowScan = func() ([]string, bool) {
		scans++
		if scans == 1 {
			return nil, true // baseline
		}
		return []string{"Downloads - Nautilus"}, true
	}
	msg := launchExec(t, lt, "/home/owner/Downloads", "file")
	wantContains(t, msg,
		"window=verified",
		"window-method=wmctrl",
		"window-evidence-class=proof",
		"fallback=none",
	)
}

// X11 + wmctrl empty stays authoritative "none seen".
func TestLaunchX11EmptyWmctrlStaysNoneSeen(t *testing.T) {
	lt := folderTool()
	lt.start = func(string, []string, []string) (int, error) { return 61001, nil }
	lt.procScan = appears(61002, "/usr/bin/nautilus --new-window /home/owner/Downloads")
	lt.windowScan = func() ([]string, bool) { return nil, true }
	msg := launchExec(t, lt, "/home/owner/Downloads", "file")
	wantContains(t, msg,
		"window: none seen",
		"window-method=wmctrl",
		"fallback=none",
	)
	if strings.Contains(msg, "portal-screenshot") {
		t.Errorf("X11 result must not direct to portal fallback: %q", msg)
	}
}

// Recovered WAYLAND_DISPLAY (Orion's own env lacks it): the
// screenshot tools would fail the same way, so no portal
// fallback direction — terminal claim limit stands.
func TestLaunchWaylandRecoveredDisplayNoPortalDirection(t *testing.T) {
	lt := folderTool()
	lt.sessionEnv = func() launchSessionState {
		return launchSessionState{display: true, wayland: true, recovered: []string{"WAYLAND_DISPLAY"}}
	}
	lt.start = func(string, []string, []string) (int, error) { return 61001, nil }
	lt.procScan = appears(61002, "/usr/bin/nautilus --new-window /home/owner/Downloads")
	lt.windowScan = func() ([]string, bool) { return nil, true }
	msg := launchExec(t, lt, "/home/owner/Downloads", "file")
	wantContains(t, msg,
		"window-method=wmctrl-wayland-unreliable",
		"window-evidence-class=hint",
		"fallback=none",
		"do not check with screenshot",
	)
}

// Wayland detection reads the effective (recovered) env.
func TestLaunchSessionStateWaylandFromEffectiveEnv(t *testing.T) {
	st := launchSessionStateFromEnv(
		[]string{"WAYLAND_DISPLAY=wayland-1", "DISPLAY=:0"}, []string{"WAYLAND_DISPLAY"})
	if !st.display || !st.wayland {
		t.Errorf("state = %+v, want display+wayland", st)
	}
	st = launchSessionStateFromEnv([]string{"DISPLAY=:0"}, nil)
	if !st.display || st.wayland {
		t.Errorf("state = %+v, want display, not wayland", st)
	}
}
