package tools

// P1 (fix2 re-review): a delegate default-handler Exec
// (xdg-open %U) whose real browser is not in the hardcoded
// launchBrowserNames list (Opera, Epiphany, Falkon,
// qutebrowser, Waterfox, Floorp, Pale Moon, Tor) read as
// "died" when that browser was already running, and the chain
// tried every fallback — repeated/wrong-browser opens.
// Expect must derive from the resolved handler entry (id/name)
// even when its Exec is a delegate, with the browser list as
// an expanded backstop only.

import (
	"errors"
	"os"
	"strings"
	"testing"
)

// Delegate handler (generic entry) + an already-running
// browser outside the old list: exactly one start, honest
// unverified — never the 20-method multi-launch chain.
func TestLaunchDelegateHandlerUnlistedBrowserAlreadyRunningNoDouble(t *testing.T) {
	for _, baseline := range []string{
		"/usr/lib/opera/opera",
		"/usr/bin/epiphany",
		"/usr/bin/falkon",
		"python3 /usr/bin/qutebrowser",
		"/usr/lib/waterfox/waterfox",
		"/opt/floorp/floorp",
		"/usr/lib/palemoon/palemoon",
		"/opt/tor-browser/torbrowser",
	} {
		lt, starts := urlHandlerTool("/usr/bin/xdg-open %U", baseline)
		msg := launchExec(t, lt, "https://example.com/", "url")
		if *starts != 1 {
			t.Errorf("baseline %q: started %d candidates, want exactly 1: %q", baseline, *starts, msg)
		}
		wantContains(t, msg, "started", "verification: unverified", "do NOT claim it opened")
	}
}

// Entry-derived expect: a browser in no hardcoded list at all
// is still recognised from the resolved handler entry's
// id/name, whether the Exec is a delegate or a hand-off
// wrapper script.
func TestLaunchHandlerExpectDerivedFromEntry(t *testing.T) {
	for _, c := range []struct{ id, name, execLine, baseline string }{
		{"org.example.Zenith", "Zenith", "/usr/bin/xdg-open %U", "/opt/zenith/zenith"},
		{"opera", "Opera", "/usr/local/bin/browser-wrapper %U", "/usr/lib/opera/opera"},
		{"org.gnome.Epiphany", "GNOME Web", "/usr/bin/gio open %U", "/usr/bin/epiphany"},
		{"palemoon", "Pale Moon", "/usr/bin/xdg-open %U", "/usr/lib/palemoon/palemoon"},
	} {
		lt := launchTestTool()
		handlerDesktop(lt, "/fx/xdg/applications", c.id,
			"[Desktop Entry]\nType=Application\nName="+c.name+"\nExec="+c.execLine+"\n")
		lt.runQuery = queryReturns("xdg-settings", c.id+".desktop\n")
		lt.lookPath = func(name string) (string, error) { return "/usr/bin/" + name, nil }
		starts := 0
		lt.start = func(string, []string, []string) (int, error) { starts++; return 78000 + starts, nil }
		lt.pidAlive = func(int) bool { return false }
		lt.procScan = func() []launchProc { return []launchProc{{PID: 78002, Cmd: c.baseline}} }
		msg := launchExec(t, lt, "https://example.com/", "url")
		if starts != 1 {
			t.Errorf("entry %s Exec %q: started %d candidates, want exactly 1: %q", c.id, c.execLine, starts, msg)
		}
		wantContains(t, msg, "started", "verification: unverified")
	}
}

// Innocent positive: delegate hands off to a NEW unlisted
// browser process — verifies on that process, once.
func TestLaunchDelegateHandlerVerifiesViaNewUnlistedBrowser(t *testing.T) {
	lt, starts := urlHandlerTool("/usr/bin/xdg-open %U", "/usr/bin/xdg-open https://example.com/")
	lt.procScan = appears(78102, "/usr/lib/opera/opera https://example.com/")
	msg := launchExec(t, lt, "https://example.com/", "url")
	if *starts != 1 {
		t.Fatalf("started %d candidates, want exactly 1: %q", *starts, msg)
	}
	wantContains(t, msg, "launched", "verification: process", "opera")
}

// r305 supersedes the old fallthrough expectation (Atlas recipe
// da0a4724): a URL launch is ONE started attempt. A dead
// delegate hand-off is honest unknown — never a respawn chain
// (the groq 6-method loop). Start failures still fall through
// (TestLaunchFallsThroughToNextCandidate).
func TestLaunchDeadDelegateURLIsOneAttemptUnknown(t *testing.T) {
	lt, starts := urlHandlerTool("/usr/bin/xdg-open %U", "/usr/bin/unrelated-daemon")
	lt.procScan = func() []launchProc { return nil }
	lt.pidAlive = func(pid int) bool { return false }
	msg := launchExec(t, lt, "https://example.com/", "url")
	if *starts != 1 {
		t.Fatalf("started %d candidates, want exactly 1 (no spawn loop): %q", *starts, msg)
	}
	wantContains(t, msg, "started", "verification: unverified", "do NOT claim it opened")
}

// P2-4: the gtk-launch app candidate inherited a nil expect
// when the desktop Exec was a delegate, so it stopped the
// chain unverified (double-launch claim) even with nothing
// running. It must carry the entry-derived expect: dead
// entry + dead gtk-launch fall through to the binary.
func TestLaunchGtkLaunchDelegateExecExpectFromEntry(t *testing.T) {
	lt := launchTestTool()
	desktop := []byte("[Desktop Entry]\nType=Application\nName=Firefox\nExec=/usr/bin/xdg-open %U\n")
	lt.readDir = func(dir string) ([]os.DirEntry, error) {
		if dir == "/fx/xdg/applications" {
			return []os.DirEntry{fakeDirEntry{"firefox.desktop"}}, nil
		}
		return nil, os.ErrNotExist
	}
	lt.readFile = func(path string) ([]byte, error) {
		if path == "/fx/xdg/applications/firefox.desktop" {
			return desktop, nil
		}
		return nil, os.ErrNotExist
	}
	lt.lookPath = func(name string) (string, error) {
		switch name {
		case "gtk-launch", "firefox", "xdg-open":
			return "/usr/bin/" + name, nil
		}
		return "", errors.New("not found: " + name)
	}
	starts := 0
	lt.start = func(string, []string, []string) (int, error) { starts++; return 78200 + starts, nil }
	lt.pidAlive = func(pid int) bool { return pid == 78203 } // binary only
	lt.procScan = func() []launchProc { return nil }
	msg := launchExec(t, lt, "firefox", "app")
	if starts != 3 {
		t.Fatalf("started %d candidates, want 3 (desktop died, gtk-launch died, binary): %q", starts, msg)
	}
	wantContains(t, msg, "launched", "via binary", "skipped:", "gtk-launch")
	if strings.Contains(msg, "via gtk-launch") {
		t.Errorf("output %q stops at gtk-launch with nothing running", msg)
	}
}
