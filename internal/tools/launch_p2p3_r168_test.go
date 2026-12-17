package tools

// Round168 fix-forward (fix2 re-review remaining P2/P3):
// any-argv process match, wrapper/helper pid self-verify,
// single-token file/app window bind, flatpak/env derivation
// misses, unpinned verify identity, common/hyphen host titles,
// snap --shell / flatpak --command= inconsistency.

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
)

// P2-1: process identity is the effective program (argv0 /
// launcher inner), never an argument mentioning the token.
func TestLaunchProcMatchArgv0Only(t *testing.T) {
	cases := []struct {
		cmd    string
		expect []string
		want   bool
	}{
		{"/usr/bin/grep -r firefox /etc", []string{"firefox"}, false},
		{"/usr/bin/vim /home/owner/firefox/notes.txt", []string{"firefox"}, false},
		{"/usr/bin/tail -f /var/log/chrome/x.log", []string{"chrome"}, false},
		{"/opt/google/chrome/chrome --user-data-dir=/home/owner/firefox", []string{"firefox"}, false},
		{"/usr/lib/firefox/firefox -P default", []string{"firefox"}, true},
		{"firefox https://example.com/", []string{"firefox"}, true},
		{"/usr/bin/env FOO=1 /usr/bin/firefox %u", []string{"firefox"}, true},
		{"/usr/bin/snap run firefox", []string{"firefox"}, true},
		{"/usr/bin/flatpak run com.brave.Browser", []string{"brave"}, true},
		{"/usr/bin/systemd-run --user --scope -- /usr/bin/firefox", []string{"firefox"}, true},
		{"/usr/bin/xdg-open firefox", []string{"firefox"}, false},
		{"/usr/bin/python3 /usr/bin/myapp --flag", []string{"myapp"}, true},
		{"/usr/bin/python3 /opt/myapp/main.py", []string{"myapp"}, false},
		{"/snap/firefox/1234/usr/lib/firefox/firefox", []string{"firefox"}, true},
		{"TelegramDesktop", []string{"telegramdesktop"}, true},
	}
	for _, c := range cases {
		if _, ok := launchProcMatchToken(launchProc{PID: 1, Cmd: c.cmd}, c.expect); ok != c.want {
			t.Errorf("match %q expect %q = %v, want %v", c.cmd, c.expect, ok, c.want)
		}
	}
}

// P2-1 integration: an unrelated baseline process mentioning
// chrome is not "already running". r305: the URL launch is one
// started attempt ending honest unknown — the grep mention must
// not turn it into verified/already-running.
func TestLaunchBaselineArgvMentionNotAlreadyRunning(t *testing.T) {
	lt, starts := urlHandlerTool("/usr/bin/google-chrome-stable %U", "/usr/bin/grep -r chrome /etc")
	args, _ := json.Marshal(map[string]any{"target": "https://example.com/", "kind": "url", "wait_ms": 250})
	msg, err := lt.Execute(context.Background(), args)
	if err != nil {
		t.Fatalf("launch: %v", err)
	}
	if *starts != 1 {
		t.Errorf("starts=%d, want exactly 1 (r305 one attempt): %q", *starts, msg)
	}
	wantContains(t, msg, "verification: unverified", "do NOT claim it opened")
}

// P2-2: wrapper/helper Exec sustained pid is honest unverified
// stop — never verified, never a repeat-open chain.
func TestLaunchWrapperPidNotVerifiedNoRepeat(t *testing.T) {
	for _, c := range []struct{ execLine, baseline string }{
		{"/bin/sh -c 'sleep 100'", ""},
		{"/usr/bin/flatpak run com.brave.Browser %U", "/usr/bin/flatpak run com.brave.Browser"},
		{"/usr/bin/brave-browser-stable %U", "/bin/sh /usr/bin/brave-browser-stable"},
		{"/usr/bin/snap run --shell firefox", "/bin/bash"},
	} {
		lt, starts := urlHandlerTool(c.execLine, c.baseline)
		lt.pidAlive = func(int) bool { return true }
		if c.baseline == "" {
			lt.procScan = func() []launchProc { return nil }
		}
		msg := launchExec(t, lt, "https://example.com/", "url")
		if *starts != 1 {
			t.Errorf("Exec %q: started %d, want exactly 1: %q", c.execLine, *starts, msg)
		}
		if strings.Contains(msg, "verification: process") {
			t.Errorf("Exec %q: fake-verifies on wrapper pid: %q", c.execLine, msg)
		}
		wantContains(t, msg, "started", "verification: unverified")
	}
}

// P2-2 positive: flatpak handler verifies on the real app
// process appearing, once.
func TestLaunchFlatpakVerifiesViaAppProcess(t *testing.T) {
	lt, starts := urlHandlerTool("/usr/bin/flatpak run com.brave.Browser %U", "")
	lt.procScan = appears(81002, "/app/brave/brave --type=browser")
	msg := launchExec(t, lt, "https://example.com/", "url")
	if *starts != 1 {
		t.Fatalf("started %d, want 1: %q", *starts, msg)
	}
	wantContains(t, msg, "launched", "verification: process", "brave")
}

// P2-4/P3-3: expect derivation misses.
func TestLaunchExpectDerivationMisses(t *testing.T) {
	cases := []struct {
		exec []string
		want []string // nil = unknown expect
	}{
		{[]string{"FOO=1", "/usr/bin/firefox", "%U"}, []string{"firefox"}},
		{[]string{"/usr/bin/systemd-run", "--user", "--", "/usr/bin/firefox"}, []string{"firefox"}},
		{[]string{"/usr/bin/dbus-run-session", "--", "/usr/bin/firefox"}, []string{"firefox"}},
		{[]string{"/usr/bin/nohup", "/usr/bin/firefox"}, []string{"firefox"}},
		{[]string{"/bin/sh", "-c", "firefox %u"}, []string{"firefox"}},
		{[]string{"/usr/bin/kstart5", "firefox"}, []string{"firefox"}},
		{[]string{"/usr/bin/env", "-S", "firefox %u"}, []string{"firefox"}},
		{[]string{"/usr/bin/flatpak", "run", "--command=firefox --new-window", "org.mozilla.firefox"}, []string{"firefox"}},
		{[]string{"/usr/bin/flatpak", "run", "--command=", "org.mozilla.firefox"}, nil},
		{[]string{"/usr/bin/flatpak", "run", "--command", "", "org.mozilla.firefox"}, nil},
		{[]string{"/usr/bin/snap", "run", "--shell", "firefox"}, nil},
		{[]string{"/usr/bin/brave-browser-stable", "%U"}, []string{"brave"}},
		{[]string{"/usr/bin/google-chrome-stable", "%U"}, []string{"chrome"}},
		{[]string{"/usr/bin/firefox-developer-edition", "%U"}, []string{"firefox"}},
		{[]string{"/usr/bin/vivaldi-snapshot", "%U"}, []string{"vivaldi-bin", "vivaldi"}},
	}
	for _, c := range cases {
		got := launchExpectForExec(c.exec)
		if strings.Join(got, ",") != strings.Join(c.want, ",") {
			t.Errorf("launchExpectForExec(%q) = %q, want %q", c.exec, got, c.want)
		}
	}
	if got := launchWrapperExpect("telegram"); !containsStr(got, "telegramdesktop") {
		t.Errorf("telegram expect %q missing telegramdesktop", got)
	}
	if got := launchWrapperExpect("signal"); !containsStr(got, "signal-desktop") {
		t.Errorf("signal expect %q missing signal-desktop", got)
	}
}

func containsStr(xs []string, want string) bool {
	for _, x := range xs {
		if x == want {
			return true
		}
	}
	return false
}

// P3-1: baseline pid reused by the real app is a NEW process.
func TestLaunchBaselinePIDReuseIsNewProcess(t *testing.T) {
	lt, starts := urlHandlerTool("/usr/bin/firefox %U", "")
	scans := 0
	lt.procScan = func() []launchProc {
		scans++
		if scans == 1 {
			return []launchProc{{PID: 82002, Cmd: "/usr/bin/sleep 100"}}
		}
		return []launchProc{{PID: 82002, Cmd: "/usr/lib/firefox/firefox https://example.com/"}}
	}
	msg := launchExec(t, lt, "https://example.com/", "url")
	if *starts != 1 {
		t.Fatalf("started %d, want 1: %q", *starts, msg)
	}
	wantContains(t, msg, "launched", "verification: process", "firefox")
}

// P3-1: started pid whose cmdline changes identity mid-settle
// (PID reuse) does not sustain verification on that pid.
func TestLaunchPIDIdentityChangeNotSustained(t *testing.T) {
	lt := launchTestTool()
	desktop := []byte("[Desktop Entry]\nType=Application\nName=Firefox\nExec=/usr/bin/firefox\n")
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
		if name == "firefox" || name == "gtk-launch" {
			return "/usr/bin/" + name, nil
		}
		return "", errors.New("not found: " + name)
	}
	starts := 0
	lt.start = func(string, []string, []string) (int, error) { starts++; return 83000 + starts, nil }
	lt.pidAlive = func(int) bool { return true }
	scans := 0
	lt.procScan = func() []launchProc {
		scans++
		if scans <= 2 {
			return nil // baseline + first verify poll
		}
		if scans <= 4 {
			return []launchProc{{PID: 83001, Cmd: "/usr/lib/firefox/firefox"}}
		}
		return []launchProc{{PID: 83001, Cmd: "/usr/bin/sleep 100"}} // pid reused
	}
	msg := launchExec(t, lt, "firefox", "app")
	if strings.Contains(msg, "via desktop entry") && strings.Contains(msg, "verification: process") {
		t.Errorf("pid identity change sustained a fake verification: starts=%d %q", starts, msg)
	}
}

// P3-2: common host labels bind only as a whole title segment;
// hyphen labels must appear hyphenated/joined, not split words.
func TestLaunchHostCommonAndHyphenTitles(t *testing.T) {
	bind := []string{"google-chrome", "chrome"}
	cases := []struct {
		title string
		host  string
		want  bool
	}{
		{"Mail - Google Chrome", "mail", true},
		{"Mail settings - Google Chrome", "mail", false},
		{"Google Search - Google Chrome", "google", false},
		{"Google - Google Chrome", "google", true},
		{"BBC News - Google Chrome", "bbc", true},
		{"X - Google Chrome", "x", true},
		{"Project X - Google Chrome", "x", false},
		{"My-Bank - Google Chrome", "my-bank", true},
		{"MyBank - Google Chrome", "my-bank", true},
		{"My Bank - Google Chrome", "my-bank", false},
		{"Example Domain - Google Chrome", "example", true},
	}
	for _, c := range cases {
		if got := launchWindowBinds(c.title, bind, nil, []string{c.host}, true); got != c.want {
			t.Errorf("bind title %q host %q = %v, want %v", c.title, c.host, got, c.want)
		}
	}
}

// P2-3: a generic file name alone does not bind an unrelated
// new window; file name + handler name together do.
func TestLaunchFileGenericNameWindowBind(t *testing.T) {
	for _, c := range []struct {
		title string
		want  bool
	}{
		{"notes.txt - Something Else", false},
		{"notes.txt - gedit", true},
	} {
		lt := launchTestTool()
		handlerDesktop(lt, "/fx/xdg/applications", "org.gnome.gedit",
			"[Desktop Entry]\nType=Application\nName=gedit\nExec=/usr/bin/gedit %U\n")
		lt.stat = func(string) (os.FileInfo, error) { return fakeFileInfo{}, nil }
		lt.runQuery = func(_ context.Context, name string, args ...string) (string, error) {
			if name == "xdg-mime" && len(args) > 0 && args[0] == "query" && len(args) > 1 && args[1] == "filetype" {
				return "text/plain\n", nil
			}
			if name == "xdg-mime" {
				return "org.gnome.gedit.desktop\n", nil
			}
			return "", errors.New("no query: " + name)
		}
		lt.lookPath = func(name string) (string, error) { return "/usr/bin/" + name, nil }
		started := false
		lt.start = func(string, []string, []string) (int, error) { started = true; return 84001, nil }
		lt.pidAlive = func(int) bool { return false }
		lt.procScan = func() []launchProc { return []launchProc{{PID: 84002, Cmd: "/usr/bin/gedit"}} }
		lt.windowScan = func() ([]string, bool) {
			if !started {
				return []string{"Terminal"}, true
			}
			return []string{"Terminal", c.title}, true
		}
		msg := launchExec(t, lt, "/home/owner/notes.txt", "file")
		if got := strings.Contains(msg, "window: verified"); got != c.want {
			t.Errorf("title %q window verified=%v want %v: %q", c.title, got, c.want, msg)
		}
	}
}

// P2-3: a generic app name alone does not bind an unrelated
// new window.
func TestLaunchAppGenericNameWindowBind(t *testing.T) {
	lt := launchTestTool()
	desktop := []byte("[Desktop Entry]\nType=Application\nName=Files\nExec=/usr/bin/nautilus --new-window\n")
	lt.readDir = func(dir string) ([]os.DirEntry, error) {
		if dir == "/fx/xdg/applications" {
			return []os.DirEntry{fakeDirEntry{"org.gnome.Nautilus.desktop"}}, nil
		}
		return nil, os.ErrNotExist
	}
	lt.readFile = func(path string) ([]byte, error) {
		if path == "/fx/xdg/applications/org.gnome.Nautilus.desktop" {
			return desktop, nil
		}
		return nil, os.ErrNotExist
	}
	lt.lookPath = func(name string) (string, error) { return "/usr/bin/" + name, nil }
	started := false
	lt.start = func(string, []string, []string) (int, error) { started = true; return 85001, nil }
	lt.pidAlive = func(int) bool { return false }
	lt.procScan = func() []launchProc { return []launchProc{{PID: 85002, Cmd: "/usr/bin/nautilus"}} }
	lt.windowScan = func() ([]string, bool) {
		if !started {
			return []string{"Terminal"}, true
		}
		return []string{"Terminal", "Files - Something Else"}, true
	}
	msg := launchExec(t, lt, "files", "app")
	if strings.Contains(msg, "window: verified") {
		t.Errorf("generic app name bound an unrelated window: %q", msg)
	}
}
