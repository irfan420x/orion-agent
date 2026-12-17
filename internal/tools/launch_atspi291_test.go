package tools

// r291 browser-first: launch verify fallback chain. wmctrl is
// missing on the owner's GNOME Wayland laptop and cannot see
// native Wayland windows anyway; the vendored AT-SPI helper
// already lists them (title+app). The default window scan must
// fall back to AT-SPI (Wayland: AT-SPI primary), pin ONE source
// per launch (baseline and post scans from the same source, or
// pre-existing windows look new), and a new bound AT-SPI title
// is verified terminal proof — no portal screenshot needed.

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// atspiFolderTool: folder launch on Wayland, wmctrl missing,
// real fallback chain (windowScan restored to the default),
// AT-SPI seam scripted by the caller.
func atspiFolderTool() *launchTool {
	lt := folderTool()
	waylandSession(lt)
	lt.windowScan = lt.scanWindowTitles
	lt.lookPath = func(name string) (string, error) {
		if name == "wmctrl" {
			return "", errors.New("wmctrl not installed")
		}
		return "/usr/bin/" + name, nil
	}
	lt.start = func(string, []string, []string) (int, error) { return 61001, nil }
	return lt
}

func atspiScript(scans ...struct {
	wins []atspiWindow
	ok   bool
}) func() ([]atspiWindow, bool) {
	n := 0
	return func() ([]atspiWindow, bool) {
		i := n
		n++
		if i >= len(scans) {
			i = len(scans) - 1
		}
		return scans[i].wins, scans[i].ok
	}
}

// The Atlas live case: Downloads opened in Nautilus, no
// sustained process evidence, wmctrl missing. AT-SPI new bound
// title alone must reach verified terminal.
func TestLaunchWaylandAtspiBoundTitleVerified(t *testing.T) {
	for _, title := range []string{"Downloads", "Downloads (2)"} {
		lt := atspiFolderTool()
		lt.procScan = func() []launchProc { return nil }
		lt.atspiScan = atspiScript(
			struct {
				wins []atspiWindow
				ok   bool
			}{nil, true},
			struct {
				wins []atspiWindow
				ok   bool
			}{[]atspiWindow{{Title: title, App: "org.gnome.Nautilus", Role: "frame"}}, true},
		)
		msg := launchExec(t, lt, "/home/owner/Downloads", "file")
		wantContains(t, msg,
			"launched",
			`window: verified "`+title+`"`,
			"terminal state: verified",
			"window=verified",
			"window-method=atspi",
			"window-evidence-class=proof",
			"fallback=none",
		)
		if strings.Contains(msg, "portal-screenshot") {
			t.Errorf("AT-SPI proof must not direct to portal fallback: %q", msg)
		}
	}
}

// AT-SPI checked and empty on Wayland is authoritative (it sees
// native windows): none seen, no portal direction.
func TestLaunchWaylandAtspiEmptyIsNoneSeen(t *testing.T) {
	lt := atspiFolderTool()
	lt.procScan = appears(61002, "/usr/bin/nautilus --new-window /home/owner/Downloads")
	lt.atspiScan = func() ([]atspiWindow, bool) { return nil, true }
	msg := launchExec(t, lt, "/home/owner/Downloads", "file")
	wantContains(t, msg,
		"window: none seen",
		"window-method=atspi",
		"fallback=none",
	)
	if strings.Contains(msg, "portal-screenshot") {
		t.Errorf("AT-SPI checked-empty must not direct to portal: %q", msg)
	}
}

// A bound window that was already open at baseline is not proof
// this launch opened it.
func TestLaunchWaylandAtspiPreexistingNotProof(t *testing.T) {
	lt := atspiFolderTool()
	lt.procScan = appears(61002, "/usr/bin/nautilus --new-window /home/owner/Downloads")
	lt.atspiScan = func() ([]atspiWindow, bool) {
		return []atspiWindow{{Title: "Downloads", App: "org.gnome.Nautilus"}}, true
	}
	msg := launchExec(t, lt, "/home/owner/Downloads", "file")
	wantContains(t, msg, "window: none seen", "window-method=atspi")
	if strings.Contains(msg, "window=verified") {
		t.Errorf("pre-existing AT-SPI window claimed as launch proof: %q", msg)
	}
}

// Both sources unavailable on Wayland: not-checked + the one
// portal-screenshot fallback hint (r288 fields preserved).
func TestLaunchWaylandNoWindowSourcePortalFallback(t *testing.T) {
	lt := atspiFolderTool()
	lt.procScan = appears(61002, "/usr/bin/nautilus --new-window /home/owner/Downloads")
	lt.atspiScan = func() ([]atspiWindow, bool) { return nil, false }
	msg := launchExec(t, lt, "/home/owner/Downloads", "file")
	wantContains(t, msg,
		"window=not-checked",
		"window-evidence-class=hint",
		"fallback=portal-screenshot",
		"do NOT claim a window/tab is open",
	)
}

// Source pinning: baseline from AT-SPI, AT-SPI then fails —
// wmctrl titles post-launch must NOT be diffed against the
// AT-SPI baseline (pre-existing XWayland windows would look
// new). Honest not-checked instead.
func TestLaunchWindowSourcePinnedPerLaunch(t *testing.T) {
	lt := atspiFolderTool()
	lt.lookPath = func(name string) (string, error) { return "/usr/bin/" + name, nil }
	wmctrlQueries := 0
	lt.runQuery = func(_ context.Context, name string, _ ...string) (string, error) {
		if strings.HasSuffix(name, "xdg-mime") {
			return "org.gnome.Nautilus.desktop\n", nil
		}
		if strings.HasSuffix(name, "wmctrl") {
			wmctrlQueries++
			return "0x1 0 host Downloads - Nautilus\n", nil
		}
		return "", errors.New("no query: " + name)
	}
	lt.procScan = appears(61002, "/usr/bin/nautilus --new-window /home/owner/Downloads")
	lt.atspiScan = atspiScript(
		struct {
			wins []atspiWindow
			ok   bool
		}{nil, true},
		struct {
			wins []atspiWindow
			ok   bool
		}{nil, false},
	)
	msg := launchExec(t, lt, "/home/owner/Downloads", "file")
	wantContains(t, msg, "window=not-checked")
	if strings.Contains(msg, "window=verified") {
		t.Errorf("cross-source diff claimed verified: %q", msg)
	}
	if wmctrlQueries != 0 {
		t.Errorf("wmctrl queried %d times after AT-SPI baseline pin, want 0", wmctrlQueries)
	}
}

// An unbound sensitive AT-SPI title is withheld, never echoed.
func TestLaunchAtspiUnboundSensitiveTitleWithheld(t *testing.T) {
	lt := atspiFolderTool()
	lt.procScan = appears(61002, "/usr/bin/nautilus --new-window /home/owner/Downloads")
	lt.atspiScan = atspiScript(
		struct {
			wins []atspiWindow
			ok   bool
		}{nil, true},
		struct {
			wins []atspiWindow
			ok   bool
		}{[]atspiWindow{{Title: "Bitwarden Vault", App: "Bitwarden"}}, true},
	)
	msg := launchExec(t, lt, "/home/owner/Downloads", "file")
	wantContains(t, msg, "window=unbound", "withheld")
	if strings.Contains(msg, "Bitwarden") {
		t.Errorf("sensitive unbound title echoed: %q", msg)
	}
}

// X11: wmctrl stays primary; AT-SPI is not spawned when wmctrl
// answers.
func TestLaunchX11WmctrlPrimaryAtspiNotCalled(t *testing.T) {
	lt := folderTool()
	lt.windowScan = lt.scanWindowTitles
	lt.start = func(string, []string, []string) (int, error) { return 61001, nil }
	lt.procScan = appears(61002, "/usr/bin/nautilus --new-window /home/owner/Downloads")
	atspiCalls := 0
	lt.atspiScan = func() ([]atspiWindow, bool) { atspiCalls++; return nil, true }
	scans := 0
	lt.runQuery = func(_ context.Context, name string, _ ...string) (string, error) {
		if strings.HasSuffix(name, "xdg-mime") {
			return "org.gnome.Nautilus.desktop\n", nil
		}
		if strings.HasSuffix(name, "wmctrl") {
			scans++
			if scans == 1 {
				return "", nil
			}
			return "0x1 0 host Downloads - Nautilus\n", nil
		}
		return "", errors.New("no query: " + name)
	}
	msg := launchExec(t, lt, "/home/owner/Downloads", "file")
	wantContains(t, msg, "window=verified", "window-method=wmctrl")
	if atspiCalls != 0 {
		t.Errorf("AT-SPI called %d times on X11 with wmctrl answering, want 0", atspiCalls)
	}
}
