// Package tools — launch (owner order 2026-12-14): first-class
// app / file / URL opening with an ordered fallback chain and an
// honest report of what was tried.
//
// Coordinates are never the primary path: the old way (input
// clicks on a dock icon, or a KWin-only cursor oracle that hard-
// fails on GNOME) is what broke the Firefox open on 2026-12-14
// (171k tokens, 12 steps, KWin oracle error on GNOME). This tool
// starts things the way a desktop session does:
//
//	app   : .desktop entry (Exec) → gtk-launch → flatpak run →
//	        snap run → direct binary → /bin/sh nohup
//	url   : default browser (.desktop Exec, snap-scoped) →
//	        xdg-open → gio open → known browser binary → nohup
//	file  : default handler for the mime type (inode/directory
//	        for a folder) → xdg-open → gio open → nohup
//	binary: the binary in PATH (or an absolute path) → nohup
//
// Snap apps (desktop entry under the snapd applications dir, an
// Exec/binary under /snap/, or `snap run`) are started through
// `systemd-run --user --scope` — the path proven manually on the
// owner's laptop 2026-12-15, after a direct snap launch died
// while reporting a live pid. When systemd-run is unavailable the
// direct launch is still tried, labelled as such, and held to
// the same verification; it never reports fake success.
//
// Every candidate in the chain is tried at most ONCE per call and
// the result names what was attempted, what failed and why — the
// model gets an actionable next step instead of an opaque error.
// A failed call does not retry itself: the error says do not
// repeat the same call; switch method (kind=binary with a full
// path, a different target spelling) or report it missing.
//
// Detached start: setsid, stdin/stdout to /dev/null, stderr
// captured bounded with the exit status (r305 — a failure names
// its reason), wait reaped in a goroutine. The environment is
// the daemon's own through the scrubEnv choke-point in default
// access (DISPLAY / WAYLAND_DISPLAY / DBUS_SESSION_BUS_ADDRESS /
// XAUTHORITY survive scrubbing and are what makes a GUI app
// appear on the owner's screen; the daemon's credentials do not
// — the browser auto fallback reaches a real chrome/firefox
// through this path, so an unscrubbed env here reopens audit
// P1-3); in full access it is os.Environ() intact, the owner's
// proven manual-launch recipe (r305). Nothing is launched with
// a model-supplied environment. When Orion itself runs
// outside the desktop session (CLI over SSH/systemd), missing
// session vars are recovered from the user's runtime dir
// (launchEnv/fillSessionEnv); with no session to recover, GUI
// kinds fail fast instead of walking the chain unverifiably.
//
// Verification: a pid alive at the first instant proves nothing
// (snap wrappers and xdg-open exit immediately — 2026-12-15 the
// result said "pid running" with no firefox process at all).
// "process" requires the started pid, or a new /proc process
// matching the candidate, still present after a settle period
// inside wait_ms. A candidate whose pid exited with no matching
// process by the deadline is a failure and the chain falls
// through to the next method — except kind=url, which is ONE
// started attempt verified up to a 15s cold-start wait, then
// honest unknown with the child's stderr reason (r305; the
// child is never killed on verify timeout). A new window title
// bound to the
// app (AT-SPI title+app on Wayland, wmctrl on X11, each the
// other's fallback, one source pinned per launch — r291) is
// reported separately; tab/media playback is
// never verified here. Every result carries a claim limit: what
// the model may and may not claim from it.
//
// RiskClass: destructive (execs local programs). Plan mode
// refuses it; it stays in the child registry, where the
// deny-by-default child gate denies it (ClassDestructive with no
// approval surface in a child turn) — unlike the other exec-class
// tools it is not registry-excluded.
package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/irfan/orion/internal/accessmode"
	"github.com/irfan/orion/internal/launchargs"
	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
)

func init() {
	RegisterFactory("launch", func(deps ToolDeps) (Tool, error) {
		lt := newLaunchTool()
		lt.mode = deps.AccessMode
		return lt, nil
	})
}

const (
	launchDefaultWaitMs = 1200
	launchMaxWaitMs     = 5000
	launchMaxTargetLen  = 512
	launchMaxArgs       = 16
	launchMaxArgLen     = 256
	launchQueryTimeout  = 2 * time.Second
	// statecap33 r282: .desktop reads are bounded — a FIFO plant
	// in a user applications dir blocked plain os.ReadFile
	// forever and a huge/symlinked file loaded unbounded. Real
	// .desktop files are a few KiB; 1 MiB is generous.
	launchDesktopMaxBytes = 1 << 20
	// launchUnknownGuardWindow bounds the r286 no-relaunch
	// guard after an unknown terminal state.
	launchUnknownGuardWindow = 2 * time.Minute
	// launchAtspiTimeout bounds one AT-SPI windows-only helper
	// run (r291): enumeration only, no element walk.
	launchAtspiTimeout = 3 * time.Second
	// launchAtspiMaxWindows / launchAtspiMaxOutput cap the
	// helper result launch will parse (go-security-audit:
	// bounded output from a subprocess, never unbounded).
	launchAtspiMaxWindows = 256
	launchAtspiMaxOutput  = 256 * 1024
	// launchQueryMaxOutput caps launchRunQueryMode stdout
	// (r321b): wmctrl/xdg-mime answers are lines, flatpak/snap
	// lists are far under 1 MiB. Oversized output is refused
	// whole; callers already treat an error as unavailable.
	launchQueryMaxOutput = 1 << 20
)

// launchUnknownGuardState is the r286 no-relaunch guard state:
// kind+target -> time of the last unknown (unverified, no bound
// window) terminal state. A repeat launch of the same kind+target
// inside launchUnknownGuardWindow is refused in code instead of
// opening again: the prose "do NOT relaunch" alone produced the
// relaunch loop in the ChatGPT 7-task audit.
//
// r295: the state is package-level shared, not per-instance.
// Production has several launchTool instances — the registry
// "launch" tool and the browser auto/navigate fallback
// (browserLaunchURL) — and per-instance maps let the loop just
// alternate paths (launch unknown -> browser auto relaunches ->
// launch relaunches). Every newLaunchTool points at
// launchUnknownGuardShared; tests replace it with a fresh state
// (launchTestTool) for isolation.
type launchUnknownGuardState struct {
	mu sync.Mutex
	at map[string]time.Time
}

var launchUnknownGuardShared = &launchUnknownGuardState{}

// blocked reports whether key is inside the guard window at now;
// an expired entry is dropped.
func (g *launchUnknownGuardState) blocked(key string, now time.Time) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	at, ok := g.at[key]
	if !ok {
		return false
	}
	if now.Sub(at) < launchUnknownGuardWindow {
		return true
	}
	delete(g.at, key)
	return false
}

// arm records an unknown terminal state for key at now, dropping
// expired entries so the map stays bounded.
func (g *launchUnknownGuardState) arm(key string, now time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.at == nil {
		g.at = map[string]time.Time{}
	}
	for k, at := range g.at {
		if now.Sub(at) >= launchUnknownGuardWindow {
			delete(g.at, k)
		}
	}
	g.at[key] = now
}

type launchTool struct {
	mu sync.Mutex // serialises attempts (a launch is a user-visible action)
	// guard is the shared r286/r295 no-relaunch state (see
	// launchUnknownGuardState). newLaunchTool sets the shared
	// package state; nil (a hand-built tool) also means shared.
	guard *launchUnknownGuardState
	// mode is the owner access mode for the D7d denylist seam.
	mode accessmode.Mode

	// Seams, overridable in tests. Defaults run the real system.
	start func(cmd string, args []string, extraEnv []string) (int, error)
	// startShell runs one POSIX-sh script that must echo the
	// background pid on success (the nohup fallback): unlike a
	// detached /bin/sh start, it reports "command not found" as an
	// error instead of a false success (owner live check
	// 2026-12-14: a missing app must not report "launched").
	startShell func(ctx context.Context, script string) (int, error)
	lookPath   func(string) (string, error)
	readDir    func(string) ([]os.DirEntry, error)
	readFile   func(string) ([]byte, error)
	stat       func(string) (os.FileInfo, error)
	procScan   func() []launchProc
	// pidAlive and windowScan are the verification seams.
	// windowScan returns current window titles and whether a
	// window list could be read at all (false = not checked,
	// e.g. Wayland without wmctrl — reported honestly).
	pidAlive   func(int) bool
	windowScan func() ([]string, bool)
	// atspiScan lists AT-SPI windows (title+app) for the r291
	// fallback chain; false = helper unavailable.
	atspiScan func() ([]atspiWindow, bool)
	// Window-source pinning for one launch (r291), guarded by
	// mu: the baseline scan picks ONE enumeration source
	// (windowSource) and post-launch scans use only it, so a
	// pre-existing window visible to the other source never
	// looks new. windowMethod is the evidence-field name of
	// the source actually used ("atspi", "wmctrl",
	// "unavailable"); empty when a test seam replaced the
	// whole chain.
	windowSource        string
	windowBaselineTaken bool
	windowMethod        string
	now                 func() time.Time
	runQuery            func(ctx context.Context, name string, args ...string) (string, error)
	getenv              func(string) string
	// sessionEnv reports the effective graphical-session state
	// after recovery (see fillSessionEnv): whether a display is
	// reachable at all, and which vars had to be recovered
	// because Orion's own environment lacked them (CLI run
	// outside the desktop session).
	sessionEnv func() launchSessionState
	// coldStartWait floors the URL verify wait (r305): a snap
	// browser stub exits at once and the main process can take
	// seconds to appear; 5s read that as died and respawned the
	// next method. Production 15s; zero (tests) = wait_ms only.
	coldStartWait time.Duration
	// childReason reports a started child's bounded stderr tail
	// + exit status (r305), "" when nothing was captured.
	childReason func(pid int) string
}

type launchProc struct {
	PID int
	Cmd string
}

// guardState returns the tool's no-relaunch guard, defaulting a
// nil field (hand-built tool) to the shared package state so no
// construction path can accidentally get a private guard.
func (t *launchTool) guardState() *launchUnknownGuardState {
	if t.guard != nil {
		return t.guard
	}
	return launchUnknownGuardShared
}

func newLaunchTool() *launchTool {
	lt := &launchTool{
		guard:         launchUnknownGuardShared,
		coldStartWait: 15 * time.Second,
		childReason:   launchChildReason,
		lookPath:      launchLookPath1233,
		readDir:       os.ReadDir,
		// statecap33 r282: bounded regular-file read; follows
		// symlink-to-regular (flatpak/snap exports) exactly as
		// os.ReadFile did, refuses FIFO/non-regular/over-cap.
		readFile: func(path string) ([]byte, error) {
			return readRegularFileBounded(path, launchDesktopMaxBytes)
		},
		stat:     os.Stat,
		procScan: launchScanProcs,
		pidAlive: launchPIDAlive,
		now:      time.Now,
		getenv:   os.Getenv,
	}
	// Mode-aware seams read lt.mode at call time (r305): the
	// factory sets it after construction, and full access must
	// launch with the intact desktop session env, not the
	// Default scrub.
	lt.start = func(cmd string, args []string, extraEnv []string) (int, error) {
		return launchStartDetachedMode(lt.mode, cmd, args, extraEnv)
	}
	lt.startShell = func(ctx context.Context, script string) (int, error) {
		return launchStartShellMode(ctx, lt.mode, script)
	}
	lt.runQuery = func(ctx context.Context, name string, args ...string) (string, error) {
		return launchRunQueryMode(ctx, lt.mode, name, args...)
	}
	lt.sessionEnv = func() launchSessionState { _, st := launchEnvMode(lt.mode); return st }
	lt.windowScan = lt.scanWindowTitles
	lt.atspiScan = lt.scanAtspiWindows
	return lt
}

// scanWindowTitles is the r291 window-enumeration fallback
// chain. wmctrl sees X11/XWayland windows only and is missing
// on the owner's GNOME Wayland laptop, so launch verification
// was blind there (terminal unknown, token burn) although the
// vendored AT-SPI helper already lists native windows. Chain:
// Wayland -> AT-SPI first (native windows), wmctrl only when
// AT-SPI is unavailable (r288 unreliable + portal hint then
// stands); X11 -> wmctrl first (authoritative), AT-SPI when
// wmctrl is unavailable. Both unavailable = not checked, never
// an invented empty desktop; the portal-screenshot hint is
// the last fallback (launch never captures pixels itself).
//
// ONE source is pinned per launch: the baseline scan chooses
// it and post-launch scans use only it. Diffing titles across
// sources would make pre-existing windows look new (false
// verified). A pinned source failing post-launch is honest
// not-checked.
func (t *launchTool) scanWindowTitles() ([]string, bool) {
	wayland := t.sessionEnv != nil && t.sessionEnv().wayland
	if !t.windowBaselineTaken {
		t.windowBaselineTaken = true
		order := []string{"wmctrl", "atspi"}
		if wayland {
			order = []string{"atspi", "wmctrl"}
		}
		for _, src := range order {
			if titles, ok := t.scanWindowSource(src); ok {
				t.windowSource = src
				t.windowMethod = src
				return titles, true
			}
		}
		t.windowSource = ""
		t.windowMethod = "unavailable"
		return nil, false
	}
	if t.windowSource == "" {
		return nil, false
	}
	return t.scanWindowSource(t.windowSource)
}

// scanWindowSource runs one enumeration source. AT-SPI windows
// are encoded title+"\x00"+app so verify can bind on title+app
// with the same rules as a wmctrl title while reporting the
// clean title.
func (t *launchTool) scanWindowSource(src string) ([]string, bool) {
	if src == "atspi" {
		if t.atspiScan == nil {
			return nil, false
		}
		wins, ok := t.atspiScan()
		if !ok {
			return nil, false
		}
		titles := make([]string, 0, len(wins))
		for _, w := range wins {
			title := launchSanitizeWindowText(w.Title)
			app := launchSanitizeWindowText(w.App)
			if title == "" && app == "" {
				continue
			}
			titles = append(titles, title+"\x00"+app)
		}
		return titles, true
	}
	return t.scanWmctrlTitles()
}

// scanWmctrlTitles lists window titles via wmctrl -l (X11 /
// XWayland). No wmctrl, or it failing, means "not checked".
func (t *launchTool) scanWmctrlTitles() ([]string, bool) {
	p, err := t.lookPath("wmctrl")
	if err != nil {
		return nil, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), launchQueryTimeout)
	defer cancel()
	out, err := t.runQuery(ctx, p, "-l")
	if err != nil {
		return nil, false
	}
	var titles []string
	for _, line := range strings.Split(out, "\n") {
		// wmctrl -l: <id> <desktop> <host> <title...>
		f := strings.Fields(line)
		if len(f) >= 4 {
			titles = append(titles, strings.Join(f[3:], " "))
		}
	}
	return titles, true
}

// scanAtspiWindows runs the vendored AT-SPI helper in
// windows-only mode (depth 0, node cap 1: windows are
// enumerated before any subtree walk, so this lists title+app
// without the multi-second element walk ground pays). The
// helper is the same embedded script ground installs under
// ~/.orion (0600, atomic); argv is fixed, no model input
// selects the binary or arguments, the environment is the
// scrubbed launch env with session recovery (so a CLI run
// outside the session still reaches the session bus), stdout
// is capped, and the process group is killed on timeout.
// Any failure is "unavailable", never an empty desktop.
//
// r333: timeout-only kill orphaned grandchildren when the
// helper exited first (pipe-detached on a clean scan,
// pipe-holding blocking Wait until the full timeout) — the
// residual named r332B, same class as ground r326. WaitDelay
// bounds the pipe wait at 2s after the helper exits; the
// group is killed unconditionally before every return below
// (ESRCH-safe; a one-shot enumeration helper has no
// legitimate surviving descendant). Stdout is read via
// snapshot(): after WaitDelay expiry a copy goroutine may
// still write, so direct buffer reads would race.
func (t *launchTool) scanAtspiWindows() ([]atspiWindow, bool) {
	py, err := t.lookPath("python3")
	if err != nil {
		return nil, false
	}
	helper, err := installEmbeddedHelper(os.UserHomeDir, groundHelperFile, atspiHelperSource)
	if err != nil {
		return nil, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), launchAtspiTimeout)
	defer cancel()
	cmd := exec.Command(py, helper, "0", "1")
	cmd.Env = launchQueryEnv()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdoutBuf := &bytes.Buffer{}
	stdout := &cappedWriter{buf: stdoutBuf, limit: launchAtspiMaxOutput}
	stderr := &cappedWriter{buf: &bytes.Buffer{}, limit: 4 * 1024}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Start(); err != nil {
		return nil, false
	}
	killGroup := func() {
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-ctx.Done():
		killGroup()
		<-done
		killGroup()
		return nil, false
	case err := <-done:
		killGroup()
		if err != nil {
			return nil, false
		}
	}
	output, exceeded, _ := stdout.snapshot()
	if exceeded {
		return nil, false
	}
	var out struct {
		Windows []atspiWindow `json:"windows"`
	}
	if err := json.Unmarshal([]byte(output), &out); err != nil || out.Windows == nil {
		return nil, false
	}
	if len(out.Windows) > launchAtspiMaxWindows {
		out.Windows = out.Windows[:launchAtspiMaxWindows]
	}
	return out.Windows, true
}

// launchSanitizeWindowText caps a window title/app string and
// strips control characters: titles are reported back in the
// launch result, so a newline/NUL in a title must not forge
// result lines or break the title/app encoding.
func launchSanitizeWindowText(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > 200 {
		s = string(r[:200])
	}
	return s
}

// launchDecodeWindow splits a scan entry into title and app
// (app empty for wmctrl titles).
func launchDecodeWindow(entry string) (title, app string) {
	if i := strings.IndexByte(entry, 0); i >= 0 {
		return entry[:i], entry[i+1:]
	}
	return entry, ""
}

// launchSessionState is the effective graphical-session state
// for a launch: display reachable (DISPLAY or WAYLAND_DISPLAY
// present after recovery), whether that display is Wayland
// (wmctrl enumeration unreliable there, r288), and the vars
// recovery had to supply.
type launchSessionState struct {
	display   bool
	wayland   bool
	recovered []string
}

// launchSessionStateFromEnv derives the session state from the
// EFFECTIVE env (after recovery): WAYLAND_DISPLAY may have
// been recovered from the runtime dir and be absent from
// Orion's own environment, so os.Getenv cannot decide this.
func launchSessionStateFromEnv(env, recovered []string) launchSessionState {
	st := launchSessionState{recovered: recovered}
	for _, kv := range env {
		switch {
		case strings.HasPrefix(kv, "WAYLAND_DISPLAY=") && len(kv) > len("WAYLAND_DISPLAY="):
			st.display = true
			st.wayland = true
		case strings.HasPrefix(kv, "DISPLAY=") && len(kv) > len("DISPLAY="):
			st.display = true
		}
	}
	return st
}

// launchSessionProbe abstracts the filesystem facts session-env
// recovery reads, so the fill logic is testable without a real
// desktop session.
type launchSessionProbe struct {
	uid     int
	home    string
	stat    func(string) (os.FileMode, bool)
	readDir func(string) []string
}

func realLaunchSessionProbe() launchSessionProbe {
	home, _ := os.UserHomeDir()
	return launchSessionProbe{
		uid:  os.Getuid(),
		home: home,
		stat: func(p string) (os.FileMode, bool) {
			fi, err := os.Stat(p)
			if err != nil {
				return 0, false
			}
			return fi.Mode(), true
		},
		readDir: func(p string) []string {
			ents, err := os.ReadDir(p)
			if err != nil {
				return nil
			}
			names := make([]string, 0, len(ents))
			for _, e := range ents {
				names = append(names, e.Name())
			}
			return names
		},
	}
}

// launchEnv is the environment every launch child and query
// helper runs with: the scrubbed daemon env (audit P1-3) with
// missing graphical-session vars recovered from the user's own
// runtime dir. A CLI run outside the desktop session (SSH,
// systemd, nohup) otherwise hands the handler and the wmctrl
// window scan an env with no display and no session bus, so
// both the open and its verification fail however healthy the
// desktop is (CLI Downloads verify FAIL, 2026-12-16).
func launchEnv() ([]string, launchSessionState) {
	return launchEnvMode(accessmode.Default)
}

// launchEnvMode is launchEnv under an access mode (r305, Atlas
// recipe): full access gets os.Environ() intact — DISPLAY /
// WAYLAND_DISPLAY / XDG_RUNTIME_DIR / DBUS / XDG_CURRENT_DESKTOP
// exactly as the owner's manual launch inherits them; the old
// code forced the Default scrub even in full mode, so the child
// env differed from the proven manual recipe. fillSessionEnv
// only ADDS missing session vars (socket evidence), never
// removes or overrides, so intact stays intact. Default mode
// keeps scrub + fill unchanged (audit P1-3).
func launchEnvMode(mode accessmode.Mode) ([]string, launchSessionState) {
	// r254: DBUS_SESSION_BUS_ADDRESS kept by name — a GUI app
	// needs the daemon's own session bus; fillSessionEnv only
	// recovers a default runtime-dir bus when it is missing.
	env, recovered := fillSessionEnv(scrubEnvKeepingMode(mode, "DBUS_SESSION_BUS_ADDRESS"), realLaunchSessionProbe())
	// launchpath1232: ~/.local/bin on the child PATH
	// (path1216 shape, both modes). The daemon PATH passed
	// verbatim has no ~/.local/bin when the daemon started
	// outside a login shell, so the launched child — the
	// auto-launched Firefox included — spawned helpers and
	// protocol handlers with user tools "not found" although
	// shell_exec finds the same bare names. Only PATH gains
	// the one directory a login profile would add; every
	// session var stays exactly as the r305 recipe left it,
	// and an explicit extraEnv PATH still wins (appended
	// after this base in launchStartDetachedMode).
	env = shellEnv1216(env)
	// r307: launched children must register on AT-SPI (see
	// launch_a11y307.go) — normalize in both modes.
	env = normalizeLaunchA11yEnv(env)
	return env, launchSessionStateFromEnv(env, recovered)
}

// launchQueryEnv is the environment for launch's internal query
// helpers (wmctrl, xdg-mime, flatpak/snap list, AT-SPI scan):
// scrubbed in BOTH modes (r314 P0-4 env split). These are Orion
// internals like the desktop screenshot/ground/input helpers,
// not the owner's launched app, so the r305 full-access verbatim
// recipe does not apply to them — secret-named vars and
// SSH_AUTH_SOCK never reach a query helper. Session vars survive
// the scrub (DBUS kept by name) and missing ones are recovered
// by fillSessionEnv, so display/bus reach is unchanged.
func launchQueryEnv() []string {
	env, _ := fillSessionEnv(scrubEnvKeeping("DBUS_SESSION_BUS_ADDRESS"), realLaunchSessionProbe())
	// launchquery1233: ~/.local/bin on the query PATH
	// (path1216 shape). The daemon PATH passed verbatim has
	// no ~/.local/bin when the daemon started outside a
	// login shell, so a user-installed query helper — and
	// its own children — was "not found" although shell_exec
	// finds the same bare name. Scrub runs first, so this
	// cannot resurrect a secret; session vars are untouched.
	env = shellEnv1216(env)
	return normalizeLaunchA11yEnv(env)
}

// launchLookPath1233 is launch's bare-name resolution: against
// the query env's PATH (~/.local/bin guaranteed, launchquery1233),
// not the daemon PATH exec.LookPath would use. It backs the
// tool's lookPath seam — launch target, desktop-Exec command,
// gtk-launch/flatpak/snap, wmctrl, python3, systemd-run — so a
// user-installed binary only in ~/.local/bin resolves exactly
// as shell_exec finds it. Slash names keep exec.LookPath
// semantics via lookPathInEnv1227.
func launchLookPath1233(name string) (string, error) {
	return lookPathInEnv1227(name, launchQueryEnv())
}

// fillSessionEnv adds only allowlisted session vars that are
// missing AND whose socket/file actually exists: the runtime
// dir, its session bus and Wayland sockets, the lowest X11
// socket, and an Xauthority file. A present var is never
// overridden and nothing is invented without evidence; no
// credential-shaped var is ever added.
func fillSessionEnv(env []string, p launchSessionProbe) ([]string, []string) {
	have := map[string]bool{}
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok && v != "" {
			have[k] = true
		}
	}
	out := append([]string{}, env...)
	var recovered []string
	add := func(k, v string) {
		if have[k] || v == "" {
			return
		}
		out = append(out, k+"="+v)
		have[k] = true
		recovered = append(recovered, k)
	}
	runtime := ""
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "XDG_RUNTIME_DIR="); ok {
			runtime = v
		}
	}
	if runtime == "" && p.uid >= 0 {
		cand := "/run/user/" + strconv.Itoa(p.uid)
		if mode, ok := p.stat(cand); ok && mode.IsDir() {
			runtime = cand
			add("XDG_RUNTIME_DIR", runtime)
		}
	}
	isSocket := func(path string) bool {
		mode, ok := p.stat(path)
		return ok && mode&os.ModeSocket != 0
	}
	if runtime != "" {
		if isSocket(filepath.Join(runtime, "bus")) {
			add("DBUS_SESSION_BUS_ADDRESS", "unix:path="+filepath.Join(runtime, "bus"))
		}
		names := p.readDir(runtime)
		sort.Strings(names)
		for _, name := range names {
			if strings.HasPrefix(name, "wayland-") && !strings.HasSuffix(name, ".lock") &&
				isSocket(filepath.Join(runtime, name)) {
				add("WAYLAND_DISPLAY", name)
				break
			}
		}
	}
	if !have["DISPLAY"] {
		names := p.readDir("/tmp/.X11-unix")
		sort.Strings(names)
		for _, name := range names {
			if len(name) > 1 && name[0] == 'X' && isSocket(filepath.Join("/tmp/.X11-unix", name)) {
				if _, err := strconv.Atoi(name[1:]); err == nil {
					add("DISPLAY", ":"+name[1:])
					break
				}
			}
		}
	}
	if have["DISPLAY"] && !have["XAUTHORITY"] {
		if runtime != "" {
			names := p.readDir(runtime)
			sort.Strings(names)
			for _, name := range names {
				if strings.HasPrefix(name, "xauth_") {
					if _, ok := p.stat(filepath.Join(runtime, name)); ok {
						add("XAUTHORITY", filepath.Join(runtime, name))
						break
					}
				}
			}
		}
		if !have["XAUTHORITY"] && p.home != "" {
			cand := filepath.Join(p.home, ".Xauthority")
			if _, ok := p.stat(cand); ok {
				add("XAUTHORITY", cand)
			}
		}
	}
	return out, recovered
}

func (t *launchTool) Name() string { return "launch" }

func (t *launchTool) RiskClass() permissions.Class { return permissions.ClassDestructive }

func (t *launchTool) Description() string {
	return "Open an app, file, folder or URL with fallbacks (desktop entry, gtk-launch, flatpak, snap, binary, nohup; file/URL via handler, xdg-open, gio, browser/nohup). Returns method, pid, verified vs not verified (tab/media playback never verified), terminal state (verified/unknown), evidence (window-method, window-evidence-class proof/hint/none, fallback). Window check: AT-SPI on Wayland, wmctrl on X11, each falling back to the other; neither = not-checked (never proof nothing opened), fallback=portal-screenshot (visual-only). Unknown is not success; same target cannot relaunch for 2 minutes - screenshot/ground once. Claim limit: never claim open/playing beyond the verified line. Failure lists tries + next action. No input clicks. Egress: metadata/loopback targets are refused outright; detected network/script argv needs fresh approval with hash-bound script identity (heuristic, not containment); a plain public URL keeps normal rule behaviour."
}

func (t *launchTool) Definition() model.ToolDefinition {
	return model.ToolDefinition{
		Name:        t.Name(),
		Description: t.Description(),
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"target": map[string]any{"type": "string", "description": "App name or .desktop id (e.g. \"firefox\", \"org.gnome.Nautilus\"), a file path, a URL (http/https), or a program name/path for kind=binary."},
				"kind":   map[string]any{"type": "string", "description": "auto (default: URL → file → app → binary) | app | file | url | binary"},
				"args": map[string]any{
					"type":        "array",
					"items":       map[string]any{"type": "string"},
					"description": "Extra arguments appended to the program (app/binary only, max 16).",
				},
				"wait_ms": map[string]any{"type": "integer", "description": "How long to wait for process/window confirmation (default 1200, max 5000, 0 = do not wait)."},
			},
			"required": []string{"target"},
		},
	}
}

func (t *launchTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	a, perr := launchargs.Parse(args)
	if perr != nil {
		return "", &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: perr}
	}
	// Egress seam (slice 5, D7c/D7d): denylist + D2 + bound
	// identity re-checked before any candidate is built.
	if err := t.verifyLaunchIdentity(ctx, a); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", &ToolError{Tool: t.Name(), Kind: "timeout", Err: err}
	}
	waitMs := a.WaitMs
	if waitMs == 0 {
		waitMs = launchDefaultWaitMs
	}
	msg, err := t.launchTarget(ctx, a.Kind, a.Target, a.Args, waitMs)
	if err != nil {
		return "", &ToolError{Tool: t.Name(), Kind: "execution", Err: err}
	}
	return msg, nil
}

// launchTarget runs the ordered fallback chain for one target and
// returns the human-readable outcome. It is also called by the
// browser tool's auto action (real browser window fallback).
func (t *launchTool) launchTarget(ctx context.Context, kind, target string, extra []string, waitMs int) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if kind == "" {
		kind = "auto"
	}
	if waitMs == 0 {
		waitMs = launchDefaultWaitMs
	}
	if kind == "auto" {
		kind = t.detectKind(target)
	}
	if kind == "file" {
		// Bare home-folder name ("Downloads"): resolve to the
		// real path so candidates, bind tokens and the report
		// all name the folder actually opened.
		if p, ok := t.bareHomeDir(target); ok {
			target = p
		}
	}
	if kind == "file" {
		p := launchResolveFile(target)
		if _, err := t.stat(p); err != nil {
			return "", fmt.Errorf("launch %q: file not found (%v) — next: check the path with file_list/file_read, then open it with kind=app and args=[<path>]; do not call launch again with the same target and kind", target, err)
		}
	}

	// Session-env gate: a GUI open with no reachable display
	// cannot succeed and cannot be verified — walking the
	// fallback chain and then sending the model to
	// screenshot/ground (which need the same env) is the token
	// loop behind the CLI Downloads verify failures. Fail fast
	// in one terminal message. kind=binary may be a headless
	// program and is exempt.
	sess := launchSessionState{display: true}
	if t.sessionEnv != nil {
		sess = t.sessionEnv()
	}
	if kind != "binary" && !sess.display {
		return "", fmt.Errorf("launch %q: no graphical session environment — neither DISPLAY nor WAYLAND_DISPLAY is set for Orion and no desktop session was found to recover one from, so no window can open or be verified from here. do not retry this launch and do not check with screenshot, ground, wmctrl or shell probes: they need the same missing session env and will fail the same way. Tell the user plainly it could not be opened from this session; it needs Orion running inside the logged-in desktop session (or the desktop logged in first)", target)
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	// r286 no-relaunch guard: an unknown terminal state for
	// this kind+target inside the guard window is terminal —
	// refuse in code, do not open again. Verified results
	// never record here, so they never block.
	guardKey := kind + "\x00" + target
	if t.guardState().blocked(guardKey, t.now()) {
		return "", fmt.Errorf("launch %q: terminal state: unknown from the previous attempt moments ago — not relaunching the same target; check once with screenshot or ground, then tell the user it could not be confirmed (do not repeat this launch)", target)
	}

	attempts := t.candidates(ctx, kind, target, extra)
	if len(attempts) == 0 {
		return "", fmt.Errorf("launch %q: nothing to try (kind=%s). %s", target, kind, launchHint(target, kind))
	}

	// r305: a URL launch verifies up to the cold-start wait
	// (15s production): a snap browser stub exits immediately
	// and the main process appears seconds later; the old 5s
	// cap read that as died and spawned the next method (the
	// 6-method groq loop). The child is never killed on verify
	// timeout — verify only polls.
	effectiveWaitMs := waitMs
	if kind == "url" && t.coldStartWait > 0 {
		if cw := int(t.coldStartWait / time.Millisecond); cw > effectiveWaitMs {
			effectiveWaitMs = cw
		}
	}
	baseline := t.procScan()
	// r291: fresh window-source pin for this launch.
	t.windowSource, t.windowBaselineTaken, t.windowMethod = "", false, ""
	baseWindows, baseWindowsOK := t.windowScan()
	var fails []launchFail
	for _, c := range attempts {
		if err := ctx.Err(); err != nil {
			fails = append(fails, launchFail{c.mode, "cancelled: " + err.Error()})
			break
		}
		var pid int
		var err error
		startedArgv := append([]string{c.cmd}, c.args...)
		scope := c.directCmd != ""
		if c.script != "" {
			pid, err = t.startShell(ctx, c.script)
		} else {
			pid, err = t.start(c.cmd, c.args, c.env)
		}
		if err != nil && c.directCmd != "" {
			// systemd-run itself failed to start: name it and
			// try the direct snap launch under the same
			// verification instead of silently losing the method.
			fails = append(fails, launchFail{c.mode, "systemd-run failed to start: " + err.Error()})
			pid, err = t.start(c.directCmd, c.directArgs, c.env)
			if err == nil {
				c.mode = strings.Replace(c.mode, " via systemd-run --user --scope", " (systemd-run failed: direct launch)", 1)
				startedArgv = append([]string{c.directCmd}, c.directArgs...)
				scope = false // pid is the direct program again, not a scope
				c.directCmd = ""
			}
		}
		if err != nil {
			fails = append(fails, launchFail{c.mode, err.Error()})
			continue
		}
		bind, bindAlso := launchBindTokens(c)
		// Pid evidence: a delegate pid proves nothing. A direct
		// app binary / systemd scope / nohup pid sustained is
		// process evidence. A wrapper/launcher pid (flatpak,
		// snap, env, sh, brave-browser-stable) sustained is
		// only honest unverified — the app itself must appear
		// in the process scan to verify, and its absence must
		// not read as died and repeat the open.
		pidMode := launchPIDWrapper
		switch {
		case c.delegate:
			pidMode = launchPIDNone
		case c.script != "":
			pidMode = launchPIDTrust
		case scope && len(launchExpectForExec(startedArgv)) > 0:
			// Scope supervisor exits with the app — unless the
			// scoped command is not the app at all (snap run
			// --shell), where its pid proves only a shell.
			pidMode = launchPIDTrust
		default:
			if prog := launchEffectiveProgram(startedArgv); len(prog) > 0 {
				base := strings.ToLower(filepath.Base(prog[0]))
				channelWrapper := false
				for _, suf := range []string{"-stable", "-beta", "-dev", "-nightly", "-esr", "-snapshot", "-developer-edition"} {
					channelWrapper = channelWrapper || strings.HasSuffix(base, suf)
				}
				for _, tok := range c.expect {
					if base == strings.ToLower(tok) {
						pidMode = launchPIDTrust
					}
				}
				// A real binary alias (google-chrome -> chrome)
				// sustained is evidence; a channel wrapper
				// script (brave-browser-stable) sustained is not.
				if !channelWrapper {
					for _, real := range launchWrapperExpect(base) {
						for _, tok := range c.expect {
							if real == strings.ToLower(tok) {
								pidMode = launchPIDTrust
							}
						}
					}
				}
			}
		}
		v := t.verify(pid, pidMode, c.expect, bind, bindAlso, c.hostBind, c.requireHost, c.exactTitle, baseline, baseWindows, baseWindowsOK, time.Duration(effectiveWaitMs)*time.Millisecond)
		if v.state == launchDied && v.windowTitle == "" && kind != "url" {
			// Started, then exited with no matching process and
			// no new bound window: that method failed (the
			// 2026-12-15 snap death). Fall through instead of
			// reporting a launch. A bound window means the app
			// opened (hand-off) — retrying would double-launch.
			// URL launches never fall through once started
			// (r305 one-attempt rule below).
			why := fmt.Sprintf("started pid %d exited, no matching process within %dms", pid, effectiveWaitMs)
			if v.windowUnbound != "" {
				why += fmt.Sprintf("; new window %q seen but not bound to this app", v.windowUnbound)
			}
			if reason := t.childReasonText(pid); reason != "" {
				why += "; child: " + reason
			}
			fails = append(fails, launchFail{c.mode, why})
			continue
		}
		// r305: a URL launch is ONE started attempt. Candidates
		// that failed to start above may fall through (nothing
		// spawned); once one starts, the outcome is verified or
		// honest unknown with the child's stderr reason — never
		// another spawn (Atlas recipe; groq 6-method loop).
		var b strings.Builder
		headline := "started"
		if v.state == launchVerified || v.windowTitle != "" {
			headline = "launched"
		}
		fmt.Fprintf(&b, "%s %q via %s: pid %d", headline, target, c.mode, pid)
		if c.note != "" {
			fmt.Fprintf(&b, " (%s)", c.note)
		}
		b.WriteString(launchVerifyReport(v, effectiveWaitMs, sess))
		if v.state != launchVerified && v.windowTitle == "" {
			if reason := t.childReasonText(pid); reason != "" {
				fmt.Fprintf(&b, "; child: %s", reason)
			}
		}
		if len(sess.recovered) > 0 {
			fmt.Fprintf(&b, "; session env recovered from the desktop session (missing from Orion's own environment): %s", strings.Join(sess.recovered, ", "))
		}
		if len(fails) > 0 {
			fmt.Fprintf(&b, "; skipped: %s", launchFormatFails(fails))
		}
		if v.state != launchVerified && v.windowTitle == "" {
			// Unknown terminal state: arm the shared
			// no-relaunch guard for this kind+target
			// (r286, shared across instances r295).
			t.guardState().arm(guardKey, t.now())
		}
		return b.String(), nil
	}
	return "", fmt.Errorf(
		"launch %q failed — tried %d method(s): %s. next: %s (do not repeat this same call; pick another method or tell the owner it is not installed)",
		target, len(fails), launchFormatFails(fails), launchHint(target, kind))
}

// childReasonText is the nil-safe childReason seam read.
func (t *launchTool) childReasonText(pid int) string {
	if t.childReason == nil {
		return ""
	}
	return launchOneLine(t.childReason(pid))
}

type launchFail struct{ mode, why string }

func launchFormatFails(fs []launchFail) string {
	parts := make([]string, 0, len(fs))
	for _, f := range fs {
		parts = append(parts, fmt.Sprintf("%s: %s", f.mode, launchOneLine(f.why)))
	}
	return strings.Join(parts, " | ")
}

func launchOneLine(s string) string {
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\n", " "), "\r", " ")
	s = strings.TrimSpace(s)
	if len(s) > 220 {
		s = s[:220] + "…"
	}
	return s
}

// detectKind resolves kind=auto: URL → file → app → binary.
// A target that names neither a URL nor an existing path is tried
// as an app name first (the common case: "firefox").
func (t *launchTool) detectKind(target string) string {
	if u, err := url.Parse(target); err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" {
		return "url"
	}
	if strings.HasPrefix(target, "file://") {
		return "file"
	}
	if strings.HasPrefix(target, "/") || strings.HasPrefix(target, "~/") || strings.HasPrefix(target, "./") {
		return "file"
	}
	if strings.HasSuffix(strings.ToLower(target), ".desktop") {
		return "app"
	}
	if _, ok := t.bareHomeDir(target); ok {
		// "Downloads" / "Documents": a bare name that is an
		// existing directory under HOME is that folder, not an
		// app/binary hunt (the CLI Downloads proof case).
		return "file"
	}
	if _, err := t.lookPath(target); err == nil {
		// A program on PATH with that exact name is a binary,
		// but an app name can share a binary name ("firefox") —
		// the app candidates (desktop entry → flatpak → snap →
		// binary → nohup) still cover it, so app is the richer
		// try list. Binary is the fallback inside it.
		return "app"
	}
	return "app"
}

// bareHomeDir resolves a bare folder name (no separator, not
// "." or "..") to $HOME/<name> when that path exists and is a
// directory. Anything else — app names, missing folders,
// traversal shapes — does not resolve, so app detection is
// unchanged for them.
func (t *launchTool) bareHomeDir(target string) (string, bool) {
	if target == "" || target == "." || target == ".." ||
		strings.Contains(target, "/") || strings.Contains(target, "\\") {
		return "", false
	}
	home := ""
	if t.getenv != nil {
		home = t.getenv("HOME")
	}
	if home == "" {
		var err error
		if home, err = os.UserHomeDir(); err != nil || home == "" {
			return "", false
		}
	}
	p := filepath.Join(home, target)
	if filepath.Dir(p) != filepath.Clean(home) {
		return "", false
	}
	fi, err := t.stat(p)
	if err != nil || !fi.IsDir() {
		return "", false
	}
	return p, true
}

type launchCandidate struct {
	mode   string
	cmd    string
	args   []string
	env    []string
	expect []string // process name tokens that confirm it started
	// bind tokens a new window title must contain to count as
	// this app's window; defaults to expect (+ note) when empty.
	bind []string
	// hostBind: URL host label; a new window binds only when
	// the title carries BOTH the host label and a bind token
	// (real browser titles: "Example Domain - Google Chrome").
	// Either alone binds unrelated windows.
	hostBind []string
	// requireHost: URL launches always require the host label
	// in a binding title, even when short/generic (bbc, x,
	// mail, news) or unknown (IP host) — dropping it let a
	// browser token alone bind any new browser window.
	requireHost bool
	// bindAlso: second independent token group a new window
	// title must ALSO carry (disjoint from bind) — a generic
	// file name alone binds unrelated windows.
	bindAlso []string
	note     string
	// exactTitle: directory targets only — a NEW window whose
	// title is exactly the folder basename binds (the real
	// Files/Dolphin/Thunar folder title). The generic-token
	// bindAlso rule still governs every non-exact title, so
	// "Downloads - Firefox" never binds a Downloads launch.
	exactTitle string
	// directCmd/directArgs: the unscoped form of a snap
	// candidate, retried (labelled) if systemd-run fails to start.
	directCmd  string
	directArgs []string
	// snap marks a snap app: maybeScope wraps it in
	// systemd-run --user --scope before it is tried.
	snap     bool
	delegate bool // hands off to the real app; its pid is not evidence
	// script is the nohup fallback: a POSIX-sh script that checks
	// the command exists (command -v), starts it with nohup in the
	// background and echoes the pid. cmd/args are unused then.
	script string
}

// Browser process tokens (never delegates xdg-open/gio).
// Backstop only: the resolved handler entry's own tokens
// (launchEntryExpect) come first, so a browser in no list is
// still recognised; this list covers a delegate handler whose
// entry does not name the real browser behind it. A missing
// token reads an already-running browser as "died" and the
// chain multi-launches, so err wide.
var launchBrowserNames = []string{"google-chrome", "google-chrome-stable", "chrome", "chromium", "chromium-browser", "firefox", "brave", "vivaldi", "vivaldi-bin", "msedge", "zen", "zen-browser", "thorium", "thorium-browser", "librewolf", "opera", "epiphany", "falkon", "qutebrowser", "waterfox", "floorp", "palemoon", "torbrowser", "midori", "konqueror", "seamonkey", "basilisk", "icecat", "netsurf", "dillo", "luakit", "nyxt", "vimb", "badwolf", "ladybird", "ungoogled-chromium"}

func (t *launchTool) candidates(ctx context.Context, kind, target string, extra []string) []launchCandidate {
	switch kind {
	case "url":
		return t.urlCandidates(ctx, target)
	case "file":
		return t.fileCandidates(ctx, target)
	case "binary":
		return t.binaryCandidates(target, extra)
	case "app":
		return t.appCandidates(ctx, target, extra)
	}
	return nil
}

// launchEffectiveProgram returns the program an Exec/command
// line actually runs, skipping an `env` prefix (options and
// VAR=value assignments — the real snapd form is
// `env BAMF_DESKTOP_FILE_HINT=... /snap/bin/firefox %u`, where
// Exec[0]="env" is not the app). Returns the remaining argv.
func launchEffectiveProgram(argv []string) []string {
	// Leading VAR=value assignments without env (seen in real
	// desktop Exec lines) are not the program either.
	for len(argv) > 0 && launchIsEnvAssignment(argv[0]) {
		argv = argv[1:]
	}
	if len(argv) == 0 || filepath.Base(argv[0]) != "env" {
		return argv
	}
	rest := argv[1:]
	for len(rest) > 0 {
		tok := rest[0]
		switch {
		case tok == "--":
			return rest[1:]
		case tok == "-u" || tok == "--unset" || tok == "-C" || tok == "--chdir" || tok == "-a" || tok == "--argv0":
			// env options with a separate value token: the value
			// (/tmp in `env -C /tmp firefox`) is not the program.
			if len(rest) < 2 {
				return nil
			}
			rest = rest[2:]
		case tok == "-S" || tok == "--split-string":
			// env -S 'firefox %u': the program is the split
			// string's first field, remaining fields its args.
			if len(rest) < 2 {
				return nil
			}
			return append(strings.Fields(rest[1]), rest[2:]...)
		case strings.HasPrefix(tok, "--split-string="):
			return append(strings.Fields(strings.TrimPrefix(tok, "--split-string=")), rest[1:]...)
		case strings.HasPrefix(tok, "-S") && len(tok) > 2:
			return append(strings.Fields(tok[2:]), rest[1:]...)
		case strings.HasPrefix(tok, "-"):
			rest = rest[1:] // -i, -0, --ignore-environment, --unset=X, …
		case launchIsEnvAssignment(tok):
			rest = rest[1:]
		default:
			return rest
		}
	}
	return nil
}

// Launcher programs that run another program: expect/match
// must come from the inner command, never the launcher name
// (its sustained pid/process is not the app).
var launchLauncherPrograms = map[string]bool{
	"systemd-run": true, "dbus-run-session": true,
	"nohup": true, "setsid": true, "kstart": true,
	"kstart5": true, "kstart6": true, "nice": true,
	"stdbuf": true, "timeout": true, "ionice": true,
	"chrt": true, "taskset": true, "flock": true,
}

// launchLauncherInner returns the command a launcher runs, or
// nil when it cannot be located honestly. systemd-run /
// dbus-run-session: after "--", else first non-option (options
// with separate values are skipped only when known). Shells:
// sh -c 'cmd …' → cmd fields. Others: first non-option token
// (timeout's duration is skipped).
func launchLauncherInner(prog []string) []string {
	if len(prog) == 0 {
		return nil
	}
	base := strings.ToLower(filepath.Base(prog[0]))
	args := prog[1:]
	switch base {
	case "sh", "bash", "zsh", "dash", "fish", "ksh":
		for i, a := range args {
			if (a == "-c" || a == "-lc" || a == "-cl") && i+1 < len(args) {
				return strings.Fields(args[i+1])
			}
		}
		return nil
	case "systemd-run", "dbus-run-session":
		for i, a := range args {
			if a == "--" {
				return args[i+1:]
			}
		}
		// No --: options may carry separate values; only a
		// plain first non-option after known flags is safe.
		for len(args) > 0 && strings.HasPrefix(args[0], "-") {
			switch args[0] {
			case "--user", "--system", "--scope", "--wait", "--collect", "--quiet", "-q":
				args = args[1:]
			default:
				return nil
			}
		}
		return args
	case "timeout":
		for len(args) > 0 && strings.HasPrefix(args[0], "-") {
			args = args[1:]
		}
		if len(args) > 1 {
			return args[1:] // skip duration
		}
		return nil
	default:
		if !launchLauncherPrograms[base] {
			return nil
		}
		for len(args) > 0 {
			a := args[0]
			if a == "--" {
				return args[1:]
			}
			if strings.HasPrefix(a, "-") {
				args = args[1:]
				continue
			}
			if launchIsEnvAssignment(a) {
				args = args[1:]
				continue
			}
			return args
		}
		return nil
	}
}

func launchIsShell(base string) bool {
	switch base {
	case "sh", "bash", "zsh", "dash", "fish", "ksh":
		return true
	}
	return false
}

func launchIsInterpreter(base string) bool {
	for _, p := range []string{"python", "perl", "ruby", "node", "php", "lua", "tclsh", "wish"} {
		if base == p || strings.HasPrefix(base, p+"3") || strings.HasPrefix(base, p+"2") {
			return true
		}
	}
	return false
}

func launchIsEnvAssignment(tok string) bool {
	name, _, ok := strings.Cut(tok, "=")
	if !ok || name == "" {
		return false
	}
	for i, r := range name {
		if r == '_' || ('a' <= r && r <= 'z') || ('A' <= r && r <= 'Z') || (i > 0 && '0' <= r && r <= '9') {
			continue
		}
		return false
	}
	return true
}

// launchExpectForExec derives the process tokens that confirm an
// Exec line started, from its effective program: `env …
// /snap/bin/firefox` → "firefox" (never "env"), `snap run
// firefox` → "firefox", `flatpak run --branch=stable
// --command=brave-browser com.brave.Browser` → "brave" (options
// are parsed, never mistaken for the app), and wrapper binaries
// map to their real process name (brave-browser-stable→brave,
// vivaldi-stable→vivaldi-bin, microsoft-edge-stable→msedge,
// google-chrome-stable→chrome). A wrong token makes an
// already-running handler look dead and the chain multi-launches.
func launchExpectForExec(argv []string) []string {
	prog := launchEffectiveProgram(argv)
	if len(prog) == 0 {
		return nil
	}
	base := strings.ToLower(filepath.Base(prog[0]))
	if launchDelegatePrograms[base] {
		return nil // a hand-off helper is never the app process
	}
	switch base {
	case "snap":
		if len(prog) > 1 && prog[1] == "run" {
			// snap run --shell <snap> opens a shell, not the
			// app: no expect token (honest unverified).
			for _, a := range prog[2:] {
				if !strings.HasPrefix(a, "-") {
					break
				}
				if a == "--shell" || strings.HasPrefix(a, "--shell=") {
					return nil
				}
			}
			if name := launchFirstNonOption(prog[2:]); name != "" {
				// snap run <snap>[.<app>] — process is the snap name.
				return launchWrapperExpect(strings.Split(name, ".")[0])
			}
			return nil
		}
		return nil
	case "flatpak":
		if len(prog) > 1 && prog[1] == "run" {
			return launchFlatpakExpect(prog[2:])
		}
		return nil
	}
	if launchLauncherPrograms[base] || launchIsShell(base) {
		if inner := launchLauncherInner(prog); len(inner) > 0 {
			return launchExpectForExec(inner)
		}
		return nil // launcher with unknown inner: never its own name
	}
	if launchIsInterpreter(base) && len(prog) > 1 && !strings.HasPrefix(prog[1], "-") {
		return launchWrapperExpect(filepath.Base(prog[1]))
	}
	return launchWrapperExpect(base)
}

// launchDelegatePrograms are hand-off helpers: they ask the
// desktop/default handler to open something and exit (or exec
// the real browser). As a handler/desktop Exec they must be
// marked delegate — their own sustained pid is zero evidence
// and their exit is not a death to retry past.
var launchDelegatePrograms = map[string]bool{
	"gtk-launch": true, "xdg-open": true, "gio": true,
	"exo-open": true, "x-www-browser": true, "sensible-browser": true,
	"www-browser": true, "gnome-open": true,
	"kde-open": true, "kde-open5": true, "kde-open6": true,
}

// launchIsDelegateExec reports whether an Exec/command line
// runs a hand-off helper (behind an env prefix too).
func launchIsDelegateExec(argv []string) bool {
	prog := launchEffectiveProgram(argv)
	if len(prog) == 0 {
		return false
	}
	return launchDelegatePrograms[strings.ToLower(filepath.Base(prog[0]))]
}

// launchWrapperExpect maps a wrapper/binary name to the REAL
// process name(s) it runs — never the wrapper name itself when
// a mapping is known (a sustained brave-browser-stable wrapper
// script is not Brave running). Unknown names map to
// themselves; generic channel suffixes are stripped.
func launchWrapperExpect(base string) []string {
	base = strings.ToLower(filepath.Base(base))
	switch {
	case strings.Contains(base, "chrome"):
		return []string{"chrome"}
	case strings.HasPrefix(base, "brave"):
		return []string{"brave"}
	case strings.HasPrefix(base, "vivaldi"):
		return []string{"vivaldi-bin", "vivaldi"}
	case strings.HasPrefix(base, "microsoft-edge") || base == "msedge" || base == "edge":
		return []string{"msedge"}
	case strings.HasPrefix(base, "chromium"):
		return []string{"chromium"}
	case strings.HasPrefix(base, "firefox"):
		return []string{"firefox"}
	case base == "opera" || strings.HasPrefix(base, "opera-"):
		return []string{"opera"}
	case base == "zen" || strings.HasPrefix(base, "zen-"):
		return []string{"zen"}
	case strings.HasPrefix(base, "thorium"):
		return []string{"thorium"}
	case strings.HasPrefix(base, "librewolf"):
		return []string{"librewolf"}
	case strings.HasPrefix(base, "epiphany"):
		return []string{"epiphany"}
	case strings.HasPrefix(base, "falkon"):
		return []string{"falkon"}
	case strings.HasPrefix(base, "qutebrowser"):
		return []string{"qutebrowser"}
	case strings.HasPrefix(base, "waterfox"):
		return []string{"waterfox"}
	case strings.HasPrefix(base, "floorp"):
		return []string{"floorp"}
	case strings.HasPrefix(base, "palemoon"):
		return []string{"palemoon"}
	case strings.HasPrefix(base, "tor-browser") || strings.HasPrefix(base, "torbrowser"):
		return []string{"torbrowser"}
	case strings.HasPrefix(base, "midori"):
		return []string{"midori"}
	case strings.HasPrefix(base, "konqueror"):
		return []string{"konqueror"}
	case strings.HasPrefix(base, "seamonkey"):
		return []string{"seamonkey"}
	case base == "telegram" || base == "telegram-desktop":
		return []string{"telegramdesktop", "telegram"}
	case base == "signal" || base == "signal-desktop":
		return []string{"signal-desktop", "signal"}
	}
	for _, suf := range []string{"-developer-edition", "-stable", "-beta", "-dev", "-nightly", "-esr", "-snapshot", "-bin", "-browser"} {
		if strings.HasSuffix(base, suf) && len(base) > len(suf) {
			return launchWrapperExpect(strings.TrimSuffix(base, suf))
		}
	}
	return []string{base}
}

// launchFirstNonOption returns the first non-flag token.
func launchFirstNonOption(args []string) string {
	for _, a := range args {
		if a == "--" {
			continue
		}
		if !strings.HasPrefix(a, "-") {
			return a
		}
	}
	return ""
}

// flatpak run options that take a separate value token.
var launchFlatpakValueOptions = map[string]bool{
	"--branch": true, "--arch": true, "--env": true,
	"--filesystem": true, "--nofilesystem": true,
	"--socket": true, "--nosocket": true,
	"--device": true, "--nodevice": true,
	"--share": true, "--unshare": true,
	"--talk-name": true, "--no-talk-name": true,
	"--own-name": true, "--no-own-name": true,
	"--system-talk-name": true, "--system-no-talk-name": true,
	"--system-own-name": true, "--system-no-own-name": true,
	"--add-policy": true, "--remove-policy": true,
	"--require-version": true, "--installation": true,
	"--runtime": true, "--runtime-version": true,
	"--sdk": true, "--sdk-version": true, "--app": true,
	"--cwd": true, "--instance-id": true,
	"--allow": true, "--disallow": true, "--allow-if": true,
	"--persist": true, "--unset-env": true, "--env-fd": true,
	"--parent-pid": true, "--app-path": true, "--usr-path": true,
}

// flatpak run boolean options (no value token). Any other
// long option without "=" is unknown: it may take a value, so
// the app id cannot be located honestly — nil expect, never a
// guessed token (its value) that reads as died/multi-launches.
var launchFlatpakFlagOptions = map[string]bool{
	"--user": true, "--system": true, "--devel": true,
	"--die-with-parent": true, "--file-forwarding": true,
	"--no-documents-portal": true, "--log-session-bus": true,
	"--log-system-bus": true, "--parent-expose-pids": true,
	"--parent-share-pids": true, "--sandbox": true,
	"--help": true, "--version": true,
}

// launchFlatpakExpect parses `flatpak run` options to the app
// id / --command: the first non-option token is the app id and
// everything after it is app arguments. --command names the
// real binary and wins. No app id → nil expect (honest
// unverified, never a guessed token that reads as died).
func launchFlatpakExpect(args []string) []string {
	var command, appID string
	commandSet := false
	for i := 0; i < len(args) && appID == ""; i++ {
		tok := args[i]
		switch {
		case tok == "--":
			if i+1 < len(args) {
				appID = args[i+1]
			}
		case strings.HasPrefix(tok, "--command="):
			command, commandSet = strings.TrimPrefix(tok, "--command="), true
		case tok == "--command":
			commandSet = true
			if i+1 < len(args) {
				command = args[i+1]
				i++
			}
		case strings.HasPrefix(tok, "--"):
			if strings.Contains(tok, "=") {
				// self-contained value, whatever the option
			} else if launchFlatpakValueOptions[tok] {
				i++ // skip the option's value
			} else if !launchFlatpakFlagOptions[tok] {
				return nil // unknown: may take a value
			}
		case strings.HasPrefix(tok, "-") && tok != "-":
			// short flag, no separate value in flatpak run
		default:
			appID = tok
		}
	}
	if commandSet {
		// --command names the real binary; an empty command
		// (either form) is unknown, never the app-id guess.
		// A command with arguments: first field is the binary.
		fields := strings.Fields(command)
		if len(fields) == 0 {
			return nil
		}
		return launchWrapperExpect(fields[0])
	}
	if appID != "" {
		return launchFlatpakIDExpect(appID)
	}
	return nil
}

// launchFlatpakIDExpect maps a flatpak app id to its process:
// known ids first, else the last segment — unless that segment
// is generic (Browser/Client/Desktop/App), where the previous
// segment names the app (com.brave.Browser→brave,
// org.telegram.desktop→telegram, com.spotify.client→spotify).
func launchFlatpakIDExpect(id string) []string {
	switch strings.ToLower(id) {
	case "com.brave.browser":
		return launchWrapperExpect("brave")
	case "com.vivaldi.vivaldi":
		return launchWrapperExpect("vivaldi")
	case "com.microsoft.edge":
		return launchWrapperExpect("msedge")
	case "com.google.chrome":
		return launchWrapperExpect("chrome")
	case "org.mozilla.firefox":
		return launchWrapperExpect("firefox")
	case "org.chromium.chromium":
		return launchWrapperExpect("chromium")
	case "com.opera.opera":
		return launchWrapperExpect("opera")
	}
	parts := strings.Split(strings.ToLower(id), ".")
	name := parts[len(parts)-1]
	if len(parts) > 1 {
		switch name {
		case "browser", "client", "desktop", "app", "application", "stable":
			name = parts[len(parts)-2]
		}
	}
	return launchWrapperExpect(name)
}

// launchMergeExpect dedupes expect token lists, order kept.
func launchMergeExpect(lists ...[]string) []string {
	var out []string
	seen := map[string]bool{}
	for _, l := range lists {
		for _, tok := range l {
			if tok != "" && !seen[tok] {
				seen[tok] = true
				out = append(out, tok)
			}
		}
	}
	return out
}

// Generic entry id/name words that name no process: deriving
// an expect token from them could match an unrelated baseline
// process and stop the chain on a false "already running".
var launchGenericEntryTokens = map[string]bool{
	"handler": true, "browser": true, "web": true,
	"default": true, "application": true, "app": true,
	"client": true, "desktop": true, "stable": true,
	"launcher": true, "open": true, "opener": true,
	"internet": true, "gnome": true, "kde": true,
	"webbrowser": true, "defaultbrowser": true,
	"internetbrowser": true,
}

// launchEntryExpect derives process tokens from a desktop
// entry itself — its id (org.gnome.Epiphany→epiphany,
// google-chrome→chrome, snap firefox_firefox→firefox) and
// its Name concatenated (Pale Moon→palemoon, Opera→opera) —
// independent of the Exec line. This is what recognises the
// real app when the Exec is a delegate (xdg-open %U) or a
// hand-off wrapper: without it, an already-running browser
// outside the hardcoded list read as "died" and the fallback
// chain multi-launched (20 methods in the Opera probe).
func launchEntryExpect(e launchDesktopEntry) []string {
	var out []string
	if id := strings.Split(e.ID, "_")[0]; id != "" {
		for _, tok := range launchFlatpakIDExpect(id) {
			if !launchGenericEntryTokens[tok] {
				out = append(out, tok)
			}
		}
	}
	var name strings.Builder
	for _, r := range strings.ToLower(e.Name) {
		if ('a' <= r && r <= 'z') || ('0' <= r && r <= '9') {
			name.WriteRune(r)
		}
	}
	if n := name.String(); len(n) >= 3 && !launchGenericEntryTokens[n] {
		out = launchMergeExpect(out, launchWrapperExpect(n))
	}
	return out
}

// launchEntryCandidateExpect: Exec-derived tokens merged with
// entry-derived ones. A delegate Exec contributes nothing
// (its pid/process is never the app); the entry names the app.
func launchEntryCandidateExpect(e launchDesktopEntry) []string {
	expect := launchExpectForExec(e.Exec)
	if launchIsDelegateExec(e.Exec) {
		expect = nil
	}
	return launchMergeExpect(expect, launchEntryExpect(e))
}

// launchIsSnapCmd reports whether a command line is a snap app:
// a binary under /snap/, `snap run …`, or either behind an
// `env VAR=…` desktop Exec prefix. Detection is by the actual
// command, never by the app's friendly name.
func launchIsSnapCmd(cmd string, args []string) bool {
	prog := launchEffectiveProgram(append([]string{cmd}, args...))
	if len(prog) == 0 {
		return false
	}
	if strings.HasPrefix(prog[0], "/snap/") {
		return true
	}
	return filepath.Base(prog[0]) == "snap" && len(prog) > 1 && prog[1] == "run"
}

// maybeScope wraps a snap candidate in `systemd-run --user
// --scope` (the manual launch proven on the owner's laptop).
// Without systemd-run the candidate stays direct but is labelled
// honestly; strict verification then decides success, so an
// unavailable scope can never become a fake "launched".
func (t *launchTool) maybeScope(c launchCandidate) launchCandidate {
	if c.script != "" || (!c.snap && !launchIsSnapCmd(c.cmd, c.args)) {
		return c
	}
	p, err := t.lookPath("systemd-run")
	if err != nil {
		c.mode += " (snap; systemd-run unavailable: direct launch)"
		return c
	}
	c.mode += " via systemd-run --user --scope"
	c.directCmd, c.directArgs = c.cmd, c.args
	c.args = append([]string{"--user", "--scope", "--", c.cmd}, c.args...)
	c.cmd = p
	return c
}

// defaultHandler resolves the entry a URL/file/folder opens in
// (xdg-settings/xdg-mime), tried first (snap-scoped) with real
// expect tokens the delegates inherit: dead handler falls
// through, already-running reports unverified, never fake success.
func (t *launchTool) defaultHandler(ctx context.Context, query string, args ...string) (launchDesktopEntry, bool) {
	qctx, cancel := context.WithTimeout(ctx, launchQueryTimeout)
	defer cancel()
	out, err := t.runQuery(qctx, query, args...)
	if err != nil {
		return launchDesktopEntry{}, false
	}
	id := strings.TrimSuffix(strings.TrimSpace(strings.Split(out, "\n")[0]), ".desktop")
	if id == "" || strings.ContainsAny(id, "/\\") {
		return launchDesktopEntry{}, false
	}
	for _, dir := range launchDesktopDirs(t) {
		raw, err := t.readFile(filepath.Join(dir, id+".desktop"))
		if err != nil {
			continue
		}
		e, ok := parseLaunchDesktop(raw, id)
		if !ok || e.Terminal {
			return launchDesktopEntry{}, false
		}
		e.Snap = dir == "/var/lib/snapd/desktop/applications" || launchIsSnapCmd(e.Exec[0], e.Exec[1:])
		return e, true
	}
	return launchDesktopEntry{}, false
}

// handlerCandidate: a delegate/helper Exec (xdg-open, gio
// open, gtk-launch, x-www-browser, …) is marked delegate and
// inherits fallbackExpect (browser tokens for a URL, nil for a
// file) — its pid proves nothing and its exit must not read
// as the app dying. requireHost is set for URL handlers.
func (t *launchTool) handlerCandidate(e launchDesktopEntry, arg string, bind, hostBind []string, requireHost bool, fallbackExpect []string) launchCandidate {
	cmd := e.Exec[0]
	if !strings.Contains(cmd, "/") {
		if p, err := t.lookPath(cmd); err == nil {
			cmd = p
		}
	}
	expect := launchExpectForExec(e.Exec)
	delegate := launchIsDelegateExec(e.Exec)
	if delegate {
		expect = fallbackExpect
	}
	if len(expect) > 0 || !delegate {
		// The entry names the real app even when the Exec is
		// a delegate/wrapper or its expect is underivable
		// (env -S, launcher): merge its tokens so an
		// already-running app is recognised, not read as
		// died. A nil expect from a file delegate (fallback
		// nil) stays nil — unverified-stop, never a guess.
		expect = launchMergeExpect(expect, launchEntryExpect(e))
	}
	return t.maybeScope(launchCandidate{mode: "default handler " + e.ID, cmd: cmd,
		args:   append(append([]string{}, e.Exec[1:]...), arg),
		expect: expect, bind: bind, hostBind: hostBind, requireHost: requireHost, note: e.Name, snap: e.Snap, delegate: delegate})
}

// launchHostBind: the registrable host label a browser title
// may carry ("example" in "Example Domain - Google Chrome").
// Only the second-level label counts (subdomain labels bind
// unrelated windows), but short/generic labels (bbc, x, mail,
// news) are still returned: a URL launch requires the label
// in the title together with a browser/handler token, and
// dropping it let the browser token alone bind any new
// browser window. An IP/single-label host has no label —
// requireHost then means no title binds, honestly unverified.
func launchHostBind(raw string) []string {
	u, err := url.Parse(raw)
	if err != nil || net.ParseIP(u.Hostname()) != nil {
		return nil
	}
	labels := strings.Split(strings.TrimSuffix(strings.ToLower(u.Hostname()), "."), ".")
	if len(labels) < 2 {
		return nil
	}
	i := len(labels) - 2
	if len(labels) >= 3 && launchSecondLevelSuffix[labels[len(labels)-2]+"."+labels[len(labels)-1]] {
		i = len(labels) - 3
	}
	if labels[i] == "" {
		return nil
	}
	return []string{labels[i]}
}

var launchSecondLevelSuffix = map[string]bool{
	"co.uk": true, "org.uk": true, "ac.uk": true, "gov.uk": true,
	"com.au": true, "net.au": true, "org.au": true, "co.nz": true,
	"com.br": true, "com.bd": true, "com.in": true, "co.in": true,
	"com.sg": true, "com.my": true, "com.ph": true, "com.vn": true,
	"com.tr": true, "co.jp": true, "co.kr": true, "com.cn": true,
	"com.tw": true, "com.hk": true, "com.mx": true, "com.ar": true,
	"com.co": true, "com.pe": true, "com.eg": true, "com.pk": true,
	"com.ng": true, "co.za": true, "com.ua": true, "com.pl": true,
}

// delegateCandidates: xdg-open/gio hand-off candidates.
func (t *launchTool) delegateCandidates(arg string, expect, bind, hostBind []string, requireHost bool, note string) []launchCandidate {
	var out []launchCandidate
	for _, d := range []struct {
		mode, bin string
		args      []string
	}{{"xdg-open", "xdg-open", []string{arg}}, {"gio open", "gio", []string{"open", arg}}} {
		if p, err := t.lookPath(d.bin); err == nil {
			out = append(out, launchCandidate{mode: d.mode, cmd: p, args: d.args, expect: expect, bind: bind, hostBind: hostBind, requireHost: requireHost, note: note, delegate: true})
		}
	}
	return out
}

func (t *launchTool) urlCandidates(ctx context.Context, raw string) []launchCandidate {
	expect, note := launchBrowserNames, ""
	var out []launchCandidate
	hostBind := launchHostBind(raw)
	if e, ok := t.defaultHandler(ctx, "xdg-settings", "get", "default-web-browser"); ok {
		note = e.Name
		if launchIsDelegateExec(e.Exec) {
			// Delegate Exec: the entry (id/name) names the
			// browser; the wide list is only a backstop for
			// an entry that does not. Either way an
			// already-running Opera/Epiphany/… is recognised
			// instead of reading as died and multi-launching.
			expect = launchMergeExpect(launchEntryExpect(e), launchBrowserNames)
		} else if exp := launchEntryCandidateExpect(e); len(exp) > 0 {
			expect = exp
		}
		out = append(out, t.handlerCandidate(e, raw, nil, hostBind, true, expect))
	}
	out = append(out, t.delegateCandidates(raw, expect, expect, hostBind, true, note)...)
	for _, name := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "firefox", "brave-browser", "brave-browser-stable", "vivaldi", "vivaldi-stable", "microsoft-edge", "microsoft-edge-stable", "zen-browser", "zen", "thorium-browser", "thorium", "librewolf", "opera", "epiphany", "falkon", "qutebrowser", "waterfox", "floorp", "palemoon", "midori", "konqueror", "seamonkey"} {
		if p, err := t.lookPath(name); err == nil {
			exp := launchWrapperExpect(name)
			out = append(out, t.maybeScope(launchCandidate{mode: "browser " + name, cmd: p, args: launchBrowserCandidateArgs(name, raw), expect: exp, bind: exp, hostBind: hostBind, requireHost: true}))
		}
	}
	return append(out, launchCandidate{mode: "shell nohup", script: launchShellScript("xdg-open", []string{raw}),
		expect: expect, bind: expect, hostBind: hostBind, requireHost: true, note: note, delegate: true})
}

// launchResolveFile turns ~/… and file:// URLs into a plain path.
func launchResolveFile(path string) string {
	resolved := path
	if strings.HasPrefix(resolved, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			resolved = filepath.Join(home, resolved[2:])
		}
	}
	if strings.HasPrefix(resolved, "file://") {
		if u, err := url.Parse(resolved); err == nil && u.Path != "" {
			resolved = u.Path
		}
	}
	return resolved
}

func (t *launchTool) fileCandidates(ctx context.Context, path string) []launchCandidate {
	resolved := launchResolveFile(path)
	bind := []string{filepath.Base(resolved)}
	mime := "inode/directory"
	if fi, err := t.stat(resolved); err != nil || !fi.IsDir() {
		mime = ""
		qctx, cancel := context.WithTimeout(ctx, launchQueryTimeout)
		if out, err := t.runQuery(qctx, "xdg-mime", "query", "filetype", resolved); err == nil {
			if m := strings.TrimSpace(strings.Split(out, "\n")[0]); strings.Contains(m, "/") {
				mime = m
			}
		}
		cancel()
	}
	var expect []string
	note := ""
	var out []launchCandidate
	if mime != "" {
		if e, ok := t.defaultHandler(ctx, "xdg-mime", "query", "default", mime); ok {
			note = e.Name
			if !launchIsDelegateExec(e.Exec) {
				expect = launchEntryCandidateExpect(e)
			}
			out = append(out, t.handlerCandidate(e, resolved, bind, nil, false, nil))
		}
	}
	// A generic/short file name alone binds unrelated windows:
	// it must appear together with a handler token. With no
	// handler token known, no window bind at all (honest).
	var bindAlso []string
	if launchFileBindWeak(bind[0]) {
		bindAlso = launchMergeExpect(expect, []string{note})
		if len(bindAlso) == 0 {
			bind = nil
		}
	}
	exactTitle := ""
	if mime == "inode/directory" {
		exactTitle = filepath.Base(resolved)
	}
	for i := range out {
		out[i].bindAlso = bindAlso
		out[i].exactTitle = exactTitle
	}
	delegates := t.delegateCandidates(resolved, expect, bind, nil, false, note)
	for i := range delegates {
		delegates[i].bindAlso = bindAlso
		delegates[i].exactTitle = exactTitle
	}
	out = append(out, delegates...)
	return append(out, launchCandidate{mode: "shell nohup", script: launchShellScript("xdg-open", []string{resolved}),
		expect: expect, bind: bind, bindAlso: bindAlso, note: note, exactTitle: exactTitle, delegate: true})
}

// launchBinaryCandidate: a helper binary (xdg-open & co) is a
// delegate with no expect token — its pid is not evidence.
func launchBinaryCandidate(p string, extra []string) launchCandidate {
	if launchIsDelegateExec([]string{p}) {
		return launchCandidate{mode: "binary", cmd: p, args: extra, delegate: true}
	}
	return launchCandidate{mode: "binary", cmd: p, args: extra, expect: launchWrapperExpect(filepath.Base(p))}
}

func (t *launchTool) binaryCandidates(target string, extra []string) []launchCandidate {
	var out []launchCandidate
	if p, err := t.lookPath(target); err == nil {
		out = append(out, t.maybeScope(launchBinaryCandidate(p, extra)))
	}
	if strings.HasPrefix(target, "/") || strings.HasPrefix(target, "~/") {
		p := target
		if strings.HasPrefix(p, "~/") {
			if home, err := os.UserHomeDir(); err == nil {
				p = filepath.Join(home, p[2:])
			}
		}
		if fi, err := t.stat(p); err == nil && !fi.IsDir() {
			out = append(out, t.maybeScope(launchBinaryCandidate(p, extra)))
		}
	}
	out = append(out, launchCandidate{
		mode:   "shell nohup",
		script: launchShellScript(target, extra),
		expect: launchWrapperExpect(filepath.Base(target)),
	})
	return out
}

// appCandidates builds the app chain: matched .desktop entries
// (Exec), gtk-launch, flatpak run, snap run, direct binary, shell
// nohup. gtk-launch is only added when a matching desktop id was
// found (it needs the id, not a friendly name).
func (t *launchTool) appCandidates(ctx context.Context, target string, extra []string) []launchCandidate {
	var out []launchCandidate
	entries := t.findDesktopEntries(target)
	for _, e := range entries {
		if e.Terminal {
			continue // launching an interactive terminal from a daemon is not a desktop-open
		}
		if len(e.Exec) == 0 {
			continue
		}
		cmd := e.Exec[0]
		if !strings.Contains(cmd, "/") {
			if p, err := t.lookPath(cmd); err == nil {
				cmd = p
			}
		}
		args := append(append([]string{}, e.Exec[1:]...), extra...)
		// Hand-off Exec: expect the app named by the entry
		// (org.mozilla.firefox→firefox), never the helper.
		expect := launchEntryCandidateExpect(e)
		delegate := launchIsDelegateExec(e.Exec)
		out = append(out, t.maybeScope(launchCandidate{mode: "desktop entry " + e.ID, cmd: cmd, args: args, expect: expect, note: e.Name, snap: e.Snap, delegate: delegate}))
	}
	if len(entries) > 0 {
		if p, err := t.lookPath("gtk-launch"); err == nil {
			out = append(out, t.maybeScope(launchCandidate{mode: "gtk-launch", cmd: p, args: []string{entries[0].ID}, expect: launchEntryCandidateExpect(entries[0]), note: entries[0].Name, snap: entries[0].Snap, delegate: true}))
		}
	}
	if p, err := t.lookPath("flatpak"); err == nil {
		if id := t.flatpakAppID(ctx, target); id != "" {
			// Merge entry/target tokens: the id-derived token
			// alone misses real process names
			// (org.gnome.TextEditor->texteditor vs
			// gnome-text-editor), reading already-running as died.
			exp := launchMergeExpect(launchFlatpakIDExpect(id), launchWrapperExpect(target))
			if len(entries) > 0 {
				exp = launchMergeExpect(exp, launchEntryExpect(entries[0]))
			}
			out = append(out, launchCandidate{mode: "flatpak run " + id, cmd: p, args: append([]string{"run", id}, extra...), expect: exp})
		}
	}
	if p, err := t.lookPath("snap"); err == nil {
		if name := t.snapName(ctx, target); name != "" {
			exp := launchMergeExpect(launchWrapperExpect(name), launchWrapperExpect(target))
			if len(entries) > 0 {
				exp = launchMergeExpect(exp, launchEntryExpect(entries[0]))
			}
			out = append(out, t.maybeScope(launchCandidate{mode: "snap run " + name, cmd: p, args: append([]string{"run", name}, extra...), expect: exp, snap: true}))
		}
	}
	if p, err := t.lookPath(target); err == nil {
		out = append(out, t.maybeScope(launchBinaryCandidate(p, extra)))
	}
	out = append(out, launchCandidate{
		mode:   "shell nohup",
		script: launchShellScript(target, extra),
		expect: launchWrapperExpect(filepath.Base(target)),
	})
	return out
}

type launchVerifyState int

const (
	launchVerified launchVerifyState = iota
	// launchUnverified: started, but nothing observable proves
	// it opened (no expect tokens, or a matching process was
	// already running). Reported plainly, never as success.
	launchUnverified
	// launchDied: the started pid exited and no new matching
	// process appeared by the deadline. The chain falls through.
	launchDied
)

type launchVerifyResult struct {
	state         launchVerifyState
	who           string // process evidence, when verified
	windowChecked bool
	windowNote    string // why the window was not checked
	windowTitle   string // a new window title bound to this app
	windowUnbound string // a new title that does not bind to this app
	// windowMethod names the enumeration actually used (r288,
	// r291): "atspi", "wmctrl", "wmctrl-unavailable",
	// "unavailable", or "wmctrl-wayland-unreliable" (Wayland:
	// wmctrl sees XWayland titles only, so no bound title
	// proves nothing).
	windowMethod string
	// windowWaylandUnreliable: no bound title on Wayland; the
	// only window proof left is portal-screenshot pixels +
	// vision (the screenshot tool owns that gate — launch
	// never captures pixels itself).
	windowWaylandUnreliable bool
}

// finishWindowEvidence stamps the r288/r291 method/reliability
// fields at every verify return past the window phase. preset
// is the chain source actually used ("" when a test seam
// replaced the chain: the r288 wmctrl naming then applies). A
// bound title is proof on any session. AT-SPI enumeration sees
// native Wayland windows, so a checked AT-SPI list is
// authoritative on Wayland too. Without AT-SPI, Wayland
// enumeration is unreliable: an empty wmctrl list is downgraded
// from "checked, none seen" to not-checked, because native
// Wayland windows are invisible to wmctrl, and the
// portal-screenshot fallback stands. X11 enumeration stays
// authoritative.
func (res *launchVerifyResult) finishWindowEvidence(wayland bool, preset string) {
	if preset != "" {
		res.windowMethod = preset
	}
	switch {
	case res.windowTitle != "":
		if res.windowMethod == "" {
			res.windowMethod = "wmctrl"
		}
	case res.windowMethod == "atspi" && res.windowChecked:
		// Authoritative, Wayland included: none seen means
		// none seen, no portal direction.
	case wayland:
		if res.windowMethod == "" || res.windowMethod == "wmctrl" {
			res.windowMethod = "wmctrl-wayland-unreliable"
		}
		res.windowWaylandUnreliable = true
		if res.windowChecked && res.windowUnbound == "" {
			res.windowChecked = false
			res.windowNote = "wmctrl cannot enumerate native Wayland windows (XWayland titles only) and AT-SPI enumeration was unavailable; an empty list is not proof no window opened"
		}
	case res.windowChecked:
		if res.windowMethod == "" {
			res.windowMethod = "wmctrl"
		}
	default:
		if res.windowMethod == "" {
			res.windowMethod = "wmctrl-unavailable"
		}
	}
}

// Pid evidence modes for verify.
type launchPIDMode int

const (
	launchPIDNone    launchPIDMode = iota // delegate: pid proves nothing
	launchPIDTrust                        // direct app/scope/nohup pid sustained = evidence
	launchPIDWrapper                      // wrapper pid sustained = unverified stop only
)

// verify polls the started pid and /proc for up to wait. Process
// evidence (trusted pid alive, or a new process whose effective
// program matches an expect token) must hold for the SAME
// identity (pid+cmdline) after a settle period — half the wait,
// capped at 600ms — so a wrapper that exits immediately, an
// identity swap, or a reused pid is not "running". Evidence
// first seen at the deadline edge is not sustained: polling
// extends up to one settle period past the deadline to prove
// it, or it does not count. A matching process already in the
// baseline (same pid AND cmdline) is "already running":
// unverified, not died, and not proof this launch opened
// anything. A wrapper pid sustained to the deadline with no
// app process is unverified-stop, never verified and never
// died (no false claim, no repeat open).
//
// Window evidence needs a successful baseline scan AND a new
// title bound to this app (bind tokens, plus bindAlso when
// set); an unbound new title is reported as such and grants no
// claim. The window scan grace-polls briefly past the process
// check, because a snap window can appear after the process
// evidence settles.
func (t *launchTool) verify(pid int, pidMode launchPIDMode, expect, bind, bindAlso, hostBind []string, requireHost bool, exactTitle string, baseline []launchProc, baseWindows []string, baseWindowsOK bool, wait time.Duration) launchVerifyResult {
	res := launchVerifyResult{state: launchUnverified}
	if wait <= 0 {
		return res
	}
	settle := wait / 2
	if settle > 600*time.Millisecond {
		settle = 600 * time.Millisecond
	}
	deadline := t.now().Add(wait)
	hardDeadline := deadline.Add(settle)
	baseIdentity := make(map[int]string, len(baseline))
	baseMatch := false
	for _, p := range baseline {
		baseIdentity[p.PID] = p.Cmd
		if launchProcMatches(p, expect) {
			baseMatch = true
		}
	}
	var firstSeen time.Time
	pinned := ""      // identity of the evidence being sustained
	pidIdentity := "" // last cmdline seen for the started pid
	pidDistrust := false
	var wrapperFirst time.Time
	wrapperIdentity := ""
	for {
		procs := t.procScan()
		byPID := make(map[int]launchProc, len(procs))
		for _, p := range procs {
			byPID[p.PID] = p
		}
		now := t.now()
		type evidence struct{ who, identity string }
		var cands []evidence
		// New matching process (not baseline identity).
		for _, p := range procs {
			if cmd, ok := baseIdentity[p.PID]; ok && cmd == p.Cmd {
				continue
			}
			if p.PID == pid && pidDistrust {
				continue
			}
			if tok, ok := launchProcMatchToken(p, expect); ok {
				cands = append(cands, evidence{fmt.Sprintf("%q (pid %d)", tok, p.PID), fmt.Sprintf("%d\x00%s", p.PID, p.Cmd)})
			}
		}
		wrapperAlive := false
		if pid > 0 && pidMode != launchPIDNone && t.pidAlive(pid) {
			identity := fmt.Sprintf("%d\x00", pid)
			if p, ok := byPID[pid]; ok {
				identity = fmt.Sprintf("%d\x00%s", pid, p.Cmd)
			}
			if pidIdentity != "" && identity != pidIdentity && !strings.HasSuffix(pidIdentity, "\x00") {
				// Started pid changed cmdline identity: pid
				// reuse (or self-exec). Its liveness no longer
				// proves anything; a matching app process in
				// the scan still can.
				pidDistrust = true
			}
			pidIdentity = identity
			if !pidDistrust {
				if pidMode == launchPIDTrust {
					cands = append(cands, evidence{fmt.Sprintf("pid %d", pid), identity})
				} else {
					wrapperAlive = true
					if wrapperIdentity != identity {
						wrapperIdentity = identity
						wrapperFirst = now
					}
				}
			}
		}
		if !wrapperAlive {
			wrapperIdentity = ""
			wrapperFirst = time.Time{}
		}
		who := ""
		for _, c := range cands {
			if c.identity == pinned {
				who = c.who
				break
			}
		}
		if who == "" && len(cands) > 0 {
			// New identity: settle clock restarts for it.
			pinned = cands[0].identity
			who = cands[0].who
			firstSeen = now
		}
		if who != "" {
			if firstSeen.IsZero() {
				firstSeen = now
			}
			if now.Sub(firstSeen) >= settle {
				res.state = launchVerified
				res.who = who
				break
			}
			if !now.Before(hardDeadline) {
				break // seen, but never sustained: unverified
			}
		} else {
			pinned = ""
			firstSeen = time.Time{}
			if !now.Before(deadline) {
				wrapperSustained := wrapperAlive && !wrapperFirst.IsZero() && now.Sub(wrapperFirst) >= settle
				if len(expect) > 0 && !baseMatch && !wrapperSustained {
					res.state = launchDied
				}
				break
			}
		}
		time.Sleep(40 * time.Millisecond)
	}
	// r288: Wayland from the effective session env (recovery
	// included), via the same seam launchTarget used.
	wayland := t.sessionEnv != nil && t.sessionEnv().wayland
	if !baseWindowsOK {
		res.windowNote = "baseline window scan unavailable (wmctrl and AT-SPI enumeration both unavailable)"
		res.finishWindowEvidence(wayland, t.windowMethod)
		return res
	}
	graceEnd := t.now().Add(400 * time.Millisecond)
	for scans := 0; ; scans++ {
		titles, ok := t.windowScan()
		if !ok {
			res.windowNote = "window enumeration failed after the baseline scan"
			res.finishWindowEvidence(wayland, t.windowMethod)
			return res
		}
		res.windowChecked = true
		for _, entry := range launchNewWindowTitles(baseWindows, titles) {
			// r291: AT-SPI entries carry title+app; exactTitle
			// compares the title, bind rules run on title+app
			// (same launchWindowBinds), the reported title is
			// clean. wmctrl entries have no app part.
			title, app := launchDecodeWindow(entry)
			bindText := title
			if app != "" {
				bindText = title + " " + app
			}
			if (exactTitle != "" && strings.EqualFold(strings.TrimSpace(title), exactTitle)) ||
				launchWindowBinds(bindText, bind, bindAlso, hostBind, requireHost) {
				res.windowTitle = title
				res.finishWindowEvidence(wayland, t.windowMethod)
				return res
			}
			if res.windowUnbound == "" {
				// An unbound sensitive title (bank/vault/OTP
				// window the user did not ask to open) is
				// withheld, never echoed to the model.
				if TitleLooksSensitive(bindText) {
					res.windowUnbound = "(sensitive window title withheld)"
				} else {
					res.windowUnbound = title
				}
			}
		}
		if scans >= 4 || !t.now().Before(graceEnd) {
			res.finishWindowEvidence(wayland, t.windowMethod)
			return res
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// Generic/common words that cannot bind a window alone: any
// unrelated new window may carry one ("Files - Something").
var launchGenericBindTokens = map[string]bool{
	"files": true, "file": true, "settings": true, "terminal": true,
	"code": true, "notes": true, "note": true, "music": true,
	"video": true, "videos": true, "photos": true, "photo": true,
	"pictures": true, "documents": true, "document": true,
	"home": true, "downloads": true, "download": true, "desktop": true,
	"browser": true, "mail": true, "calendar": true, "maps": true,
	"map": true, "weather": true, "clock": true, "calculator": true,
	"camera": true, "gallery": true, "store": true, "news": true,
	"chat": true, "messages": true, "contacts": true, "help": true,
	"about": true, "search": true, "login": true, "account": true,
	"profile": true, "dashboard": true, "editor": true, "viewer": true,
	"player": true, "manager": true, "explorer": true, "finder": true,
	"app": true, "application": true, "client": true, "web": true,
	"internet": true, "cloud": true, "drive": true, "system": true,
	"control": true, "panel": true, "center": true, "centre": true,
	"main": true, "index": true, "default": true, "general": true,
	"options": true, "preferences": true, "properties": true,
	"info": true, "status": true, "monitor": true, "tasks": true,
	"library": true, "media": true, "games": true, "tools": true,
	"office": true, "data": true, "report": true, "untitled": true,
	"new": true, "open": true, "save": true, "print": true,
	"test": true, "demo": true, "sample": true, "example": true,
	"tmp": true, "temp": true, "backup": true, "archive": true,
	"software": true, "update": true, "updates": true, "user": true,
	"users": true, "admin": true, "root": true, "work": true,
	"personal": true, "shared": true, "public": true, "private": true,
}

func launchBindTokenWeak(tok string) bool {
	joined := strings.Join(launchTitleWords(tok), "")
	return len(joined) < 4 || launchGenericBindTokens[joined]
}

// launchFileBindWeak: a generic/short file stem (notes.txt,
// Downloads, a.txt) cannot bind a window alone.
func launchFileBindWeak(name string) bool {
	stem := strings.TrimSuffix(name, filepath.Ext(name))
	joined := strings.Join(launchTitleWords(stem), "")
	return len(joined) < 5 || launchGenericBindTokens[joined]
}

// launchBindTokens resolves a candidate's window bind: strong
// (distinctive) tokens bind alone; weak-only tokens need two
// independent groups disjoint in the title, else no bind. URL
// launches keep host+bind two-factor as before. An explicit
// bindAlso (generic file name + handler) is kept as set.
func launchBindTokens(c launchCandidate) (bind, bindAlso []string) {
	bind = c.bind
	if len(bind) == 0 {
		bind = c.expect
	}
	if c.note != "" && len(c.bindAlso) == 0 {
		bind = append(append([]string{}, bind...), c.note)
	}
	if c.requireHost || len(c.bindAlso) > 0 {
		return bind, c.bindAlso
	}
	var strong, weak []string
	seen := map[string]bool{}
	for _, tok := range bind {
		if tok == "" || seen[strings.ToLower(tok)] {
			continue
		}
		seen[strings.ToLower(tok)] = true
		if launchBindTokenWeak(tok) {
			weak = append(weak, tok)
		} else {
			strong = append(strong, tok)
		}
	}
	if len(strong) > 0 {
		return strong, nil
	}
	if len(weak) >= 2 {
		return weak[:1], weak[1:]
	}
	return nil, nil
}

// launchWindowBinds: a URL launch (requireHost) binds only
// when the title carries BOTH the host label and a bind
// (browser/handler) token as separate words — either alone
// matches unrelated windows ("Example - Text Editor",
// "New Tab - Google Chrome" for bbc/mail/x/news/chrome.com).
// A host label that is part of a bind token (chrome/google in
// google-chrome) must appear again outside the browser-name
// phrase ("Chrome Web Store - Google Chrome"), so the browser
// token alone never satisfies the host. A common/short host
// label (mail, google, x) binds only as a whole title segment
// ("Mail - Chrome", not "Mail settings - Chrome"); a hyphen
// label must appear hyphenated or joined, not as split words
// ("My-Bank"/"MyBank", not "My Bank" for my-bank.com). No
// label (IP host) binds nothing. Without requireHost, bind
// tokens bind, plus bindAlso disjoint when set (generic file
// name + handler).
func launchWindowBinds(title string, bind, bindAlso, hostBind []string, requireHost bool) bool {
	words := launchTitleWords(title)
	if !requireHost {
		bindSpans := launchTitleMatchSpans(words, bind, 3)
		if len(bindSpans) == 0 {
			return false
		}
		if len(bindAlso) == 0 {
			return true
		}
		for _, a := range launchTitleMatchSpans(words, bindAlso, 3) {
			for _, b := range bindSpans {
				if a[1] <= b[0] || b[1] <= a[0] {
					return true
				}
			}
		}
		return false
	}
	if len(hostBind) == 0 {
		return false
	}
	hostSpans := launchHostTitleSpans(title, words, hostBind[0])
	bindSpans := launchTitleMatchSpans(words, bind, 3)
	if len(hostSpans) == 0 || len(bindSpans) == 0 {
		return false
	}
	hostWord := strings.Join(launchTitleWords(hostBind[0]), "")
	for _, tok := range bind {
		if strings.Join(launchTitleWords(tok), "") == hostWord {
			continue // the token IS the host word, not a phrase containing it
		}
		for _, w := range launchTitleWords(tok) {
			if w != hostWord {
				continue
			}
			// Host word is part of this phrase token: it must
			// also appear outside that phrase's spans (not
			// counting spans of the bare host token itself).
			outside := false
			for _, h := range hostSpans {
				overlap := false
				for _, b := range launchTitleMatchSpans(words, []string{tok}, 3) {
					if h[0] < b[1] && b[0] < h[1] {
						overlap = true
					}
				}
				if !overlap {
					outside = true
				}
			}
			if !outside {
				return false
			}
		}
	}
	for _, h := range hostSpans {
		for _, b := range bindSpans {
			if h[1] <= b[0] || b[1] <= h[0] {
				return true // disjoint host and browser words
			}
		}
	}
	return false
}

// Common host labels that appear in unrelated page titles:
// they bind only as a whole title segment. Distinctive labels
// (bbc, example, stackoverflow) keep word-span matching.
var launchCommonHostLabels = map[string]bool{
	"mail": true, "news": true, "home": true, "search": true,
	"login": true, "account": true, "google": true, "youtube": true,
	"facebook": true, "web": true, "online": true, "site": true,
	"page": true, "blog": true, "shop": true, "store": true,
	"video": true, "videos": true, "music": true, "maps": true,
	"drive": true, "docs": true, "cloud": true, "app": true,
	"apps": true, "api": true, "www": true, "free": true,
	"top": true, "best": true, "world": true, "life": true,
	"today": true, "times": true, "post": true, "press": true,
	"media": true, "info": true, "help": true, "about": true,
	"contact": true, "support": true, "download": true,
	"downloads": true, "files": true, "file": true,
	"documents": true, "photos": true, "calendar": true,
	"weather": true, "chat": true, "messages": true,
	"settings": true, "profile": true, "dashboard": true,
	"admin": true, "user": true, "users": true, "work": true,
	"personal": true, "shared": true, "public": true,
	"private": true, "data": true, "report": true, "live": true,
	"play": true, "watch": true, "read": true, "learn": true,
}

// launchHostTitleSpans: where the host label appears in the
// title under the common/hyphen rules above.
func launchHostTitleSpans(title string, words []string, label string) [][2]int {
	label = strings.ToLower(label)
	joined := strings.Join(launchTitleWords(label), "")
	if strings.Contains(label, "-") {
		// Hyphenated or single joined word in the raw title;
		// split words ("My Bank") do not count.
		var spans [][2]int
		wordIdx := 0
		for _, field := range strings.Fields(strings.ToLower(title)) {
			fw := launchTitleWords(field)
			trimmed := strings.Trim(field, ".,:;!?()[]{}\"'")
			if trimmed == label || (len(fw) == 1 && fw[0] == joined) {
				spans = append(spans, [2]int{wordIdx, wordIdx + len(fw)})
			}
			wordIdx += len(fw)
		}
		return spans
	}
	if len(joined) <= 2 || launchCommonHostLabels[joined] {
		// Common/short label: whole title segment only
		// (segments split on - — – | · :), segment words
		// joined == label.
		var spans [][2]int
		segments := strings.FieldsFunc(title, func(r rune) bool {
			switch r {
			case '-', '—', '–', '|', '·', ':':
				return true
			}
			return false
		})
		wordIdx := 0
		for _, seg := range segments {
			sw := launchTitleWords(seg)
			if strings.Join(sw, "") == joined && len(sw) > 0 {
				spans = append(spans, [2]int{wordIdx, wordIdx + len(sw)})
			}
			wordIdx += len(sw)
		}
		return spans
	}
	return launchTitleMatchSpans(words, []string{label}, 1)
}

// launchTitleMatchSpans returns every [start,end) word span
// where a token matches as whole word(s) concatenated
// ("google-chrome" → the span of "Google Chrome").
func launchTitleMatchSpans(words, bind []string, minLen int) [][2]int {
	var spans [][2]int
	for _, tok := range bind {
		want := strings.Join(launchTitleWords(tok), "")
		if len(want) < minLen {
			continue
		}
		for i := range words {
			acc := ""
			for j := i; j < len(words) && len(acc) < len(want); j++ {
				acc += words[j]
				if acc == want {
					spans = append(spans, [2]int{i, j + 1})
				}
			}
		}
	}
	return spans
}

// launchTitleBinds reports whether a window title names this
// app: a bind token appears as whole word(s) in the title
// ("google-chrome" binds "… - Google Chrome", "stackoverflow"
// binds "Stack Overflow", "firefox" binds "… — Mozilla
// Firefox"), never as a substring of another word ("bing"
// does not bind "Climbing", "example" does not bind "Examples").
func launchTitleBinds(title string, bind []string) bool {
	return len(launchTitleMatchSpans(launchTitleWords(title), bind, 3)) > 0
}

// launchTitleWords splits into lowercase alphanumeric words.
func launchTitleWords(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !(('a' <= r && r <= 'z') || ('0' <= r && r <= '9'))
	})
}

// launchProcMatchToken matches an expect token against a
// process's effective program only — argv0 basename, dotted
// suffix, or argv0 path component; env/launcher/shell inner
// command; snap/flatpak run derived expect; interpreter
// script basename. Arguments mentioning the token never match
// (grep -r firefox, vim ~/firefox/notes are not Firefox).
func launchProcMatchToken(p launchProc, expect []string) (string, bool) {
	if len(expect) == 0 {
		return "", false
	}
	prog := launchEffectiveProgram(strings.Fields(p.Cmd))
	if len(prog) == 0 {
		return "", false
	}
	base := strings.ToLower(filepath.Base(prog[0]))
	if (base == "snap" || base == "flatpak") && len(prog) > 1 && prog[1] == "run" {
		derived := launchExpectForExec(prog)
		for _, tok := range expect {
			for _, d := range derived {
				if strings.EqualFold(tok, d) {
					return tok, true
				}
			}
		}
		return "", false
	}
	if launchLauncherPrograms[base] || launchIsShell(base) {
		inner := launchLauncherInner(prog)
		if len(inner) == 0 {
			return "", false
		}
		return launchProcMatchToken(launchProc{PID: p.PID, Cmd: strings.Join(inner, " ")}, expect)
	}
	matchName := func(name, path string) (string, bool) {
		for _, tok := range expect {
			if tok == "" {
				continue
			}
			lt := strings.ToLower(tok)
			if name == lt || strings.HasSuffix(name, "."+lt) || strings.Contains(path, "/"+lt+"/") {
				return tok, true
			}
		}
		return "", false
	}
	if tok, ok := matchName(base, strings.ToLower(prog[0])); ok {
		return tok, true
	}
	if launchIsInterpreter(base) && len(prog) > 1 && !strings.HasPrefix(prog[1], "-") {
		return matchName(strings.ToLower(filepath.Base(prog[1])), "")
	}
	return "", false
}

func launchProcMatches(p launchProc, expect []string) bool {
	_, ok := launchProcMatchToken(p, expect)
	return ok
}

// launchNewWindowTitles returns titles not in the baseline
// (multiset difference), in scan order.
func launchNewWindowTitles(base, now []string) []string {
	seen := make(map[string]int, len(base))
	for _, title := range base {
		seen[title]++
	}
	var out []string
	for _, title := range now {
		if seen[title] > 0 {
			seen[title]--
			continue
		}
		out = append(out, title)
	}
	return out
}

// launchVerifyReport renders what was verified, what was not,
// and the claim limit the model must obey. Tab/media playback
// is never verified by launch, so it is always in the not-claim
// list; an unverified launch forbids the open claim outright.
// sess carries the session-env state: when DISPLAY /
// WAYLAND_DISPLAY had to be recovered for this launch,
// Orion's own environment still lacks them, so screenshot /
// ground / shell probes (which read that environment) will
// hard-fail — directing the model to them is the CLI
// Downloads verify loop (79,063 tokens at 6295dab). The
// claim limit is then terminal: same claim bounds, no
// impossible verification direction.
func launchVerifyReport(v launchVerifyResult, waitMs int, sess launchSessionState) string {
	recoveredDisplay := false
	for _, k := range sess.recovered {
		if k == "DISPLAY" || k == "WAYLAND_DISPLAY" {
			recoveredDisplay = true
		}
	}
	var b strings.Builder
	switch {
	case v.state == launchVerified:
		fmt.Fprintf(&b, "; verification: process %s running (sustained, not just started)", v.who)
	default:
		fmt.Fprintf(&b, "; verification: unverified — no sustained process confirmation within %dms", waitMs)
	}
	switch {
	case !v.windowChecked:
		note := v.windowNote
		if note == "" {
			note = "no window-list tool in this session"
		}
		fmt.Fprintf(&b, "; window: not checked (%s)", note)
	case v.windowTitle != "":
		fmt.Fprintf(&b, "; window: verified %q", v.windowTitle)
	case v.windowUnbound != "":
		fmt.Fprintf(&b, "; window: new window %q seen but not bound to this app (not verified)", v.windowUnbound)
	default:
		b.WriteString("; window: none seen")
	}
	b.WriteString("; tab/media playback: not verified")
	switch {
	case v.state != launchVerified && v.windowTitle == "" && recoveredDisplay:
		b.WriteString("; claim limit: do NOT claim it opened and do NOT claim success — Do NOT relaunch the same target and do not check with screenshot, ground or shell probes: the display was recovered for this launch only and those tools read Orion's own environment, which still lacks it, so they will fail the same way; tell the user plainly it could not be confirmed from this session")
	case v.state != launchVerified && v.windowTitle == "":
		b.WriteString("; claim limit: do NOT claim it opened and do NOT claim success — Do NOT relaunch the same target; check once with screenshot or ground first, then tell the user it could not be confirmed")
	case v.windowTitle == "" && recoveredDisplay:
		b.WriteString("; claim limit: you may say the process is running; do NOT claim a window/tab is open or media is playing, and do not check with screenshot, ground or shell probes: the display was recovered for this launch only and those tools read Orion's own environment, which still lacks it; tell the user plainly only the process is confirmed")
	case v.windowTitle == "":
		b.WriteString("; claim limit: you may say the process is running; do NOT claim a window/tab is open or media is playing — verify with screenshot or ground first")
	case recoveredDisplay:
		b.WriteString("; claim limit: you may say that window is open; do NOT claim media is playing, and do not check with screenshot, ground or shell probes: the display was recovered for this launch only and those tools read Orion's own environment, which still lacks it; tell the user plainly playback is unconfirmed")
	default:
		b.WriteString("; claim limit: you may say that window is open; do NOT claim media is playing — verify playback with screenshot or ground first")
	}
	// r286 explicit terminal state + evidence fields: the
	// verification truth must not be prose-only at the tool
	// boundary. verified = sustained process or bound window;
	// unknown = neither (honest, never success). Tab/media is
	// never verified by launch.
	terminal := "unknown"
	if v.state == launchVerified || v.windowTitle != "" {
		terminal = "verified"
	}
	procEvidence := "unverified"
	if v.state == launchVerified {
		procEvidence = "verified"
	}
	windowEvidence := "none"
	switch {
	case !v.windowChecked:
		windowEvidence = "not-checked"
	case v.windowTitle != "":
		windowEvidence = "verified"
	case v.windowUnbound != "":
		windowEvidence = "unbound"
	}
	fmt.Fprintf(&b, "; terminal state: %s; evidence: process=%s window=%s tab/media=not-verified",
		terminal, procEvidence, windowEvidence)
	// r288 window-evidence method/class/fallback: a bound title
	// is proof; a running process or an unbound title is only a
	// hint a window exists (session/cookie-style presence is
	// likewise hint, never proof). On Wayland with no bound
	// title, wmctrl enumeration cannot settle it — the fallback
	// is ONE portal-screenshot check (pixels+vision = proof,
	// visual-only), owned by the screenshot tool's gate. When
	// the display was recovered, that check cannot run from
	// Orion's own env, so no fallback is directed.
	method := v.windowMethod
	if method == "" {
		method = "none"
	}
	class := "none"
	switch {
	case v.windowTitle != "":
		class = "proof"
	case v.state == launchVerified || v.windowUnbound != "":
		class = "hint"
	}
	fallback := "none"
	if v.windowWaylandUnreliable && !recoveredDisplay {
		fallback = "portal-screenshot"
	}
	fmt.Fprintf(&b, "; window-method=%s window-evidence-class=%s fallback=%s", method, class, fallback)
	if fallback == "portal-screenshot" {
		b.WriteString("; fallback detail: check once with screenshot or ground (portal screenshot on Wayland; the pixels you see are the window proof, visual-only — tab/media still not verified); do not probe with wmctrl/xdotool, they cannot see native Wayland windows")
	}
	return b.String()
}

// launchHint is the actionable next step on failure (owner order:
// every failure returns a next-step hint).
func launchHint(target, kind string) string {
	base := "use shell_exec to run it directly (e.g. run the binary with its full path); check `ls /usr/share/applications/*.desktop` or `flatpak list` / `snap list` to see the app's real name"
	switch kind {
	case "url":
		base = "check the URL is reachable with web_fetch; open it in the browser with the browser tool (action=auto) or `xdg-open` via shell_exec"
	case "file":
		base = "check the path exists with file_list/file_read, then open it with the right app (launch kind=app + the app name and args=[the file])"
	case "binary":
		base = "check the binary name with shell_exec `command -v <name>` or use the full path (kind=binary, target=/full/path)"
	}
	return base + "; do not call launch again with the same target and kind"
}

// ---- desktop entries ------------------------------------------------

type launchDesktopEntry struct {
	ID       string
	Name     string
	Exec     []string
	Terminal bool
	// Snap: entry lives in the snapd applications dir or its
	// Exec is a snap command — scope-launch it.
	Snap bool
}

func launchDesktopDirs(t *launchTool) []string {
	home, _ := os.UserHomeDir()
	dataHome := t.getenv("XDG_DATA_HOME")
	if dataHome == "" && home != "" {
		dataHome = filepath.Join(home, ".local", "share")
	}
	dirs := []string{}
	add := func(d string) {
		if d == "" {
			return
		}
		for _, have := range dirs {
			if have == d {
				return
			}
		}
		dirs = append(dirs, d)
	}
	if dataHome != "" {
		add(filepath.Join(dataHome, "applications"))
	}
	if home != "" {
		add(filepath.Join(home, ".local", "share", "flatpak", "exports", "share", "applications"))
	}
	add("/var/lib/flatpak/exports/share/applications")
	add("/var/lib/snapd/desktop/applications")
	dataDirs := t.getenv("XDG_DATA_DIRS")
	if dataDirs == "" {
		dataDirs = "/usr/local/share:/usr/share"
	}
	for _, d := range strings.Split(dataDirs, ":") {
		add(filepath.Join(strings.TrimSpace(d), "applications"))
	}
	return dirs
}

// findDesktopEntries matches target against the desktop ids,
// Name fields and the Exec binary name; exact id/name matches
// come first, then contains-matches by id. Capped at 4 entries.
func (t *launchTool) findDesktopEntries(target string) []launchDesktopEntry {
	want := strings.ToLower(strings.TrimSpace(target))
	want = strings.TrimSuffix(want, ".desktop")
	if want == "" {
		return nil
	}
	type scored struct {
		e     launchDesktopEntry
		score int
	}
	var found []scored
	seenID := map[string]bool{}
	for _, dir := range launchDesktopDirs(t) {
		ents, err := t.readDir(dir)
		if err != nil {
			continue
		}
		for _, de := range ents {
			if de.IsDir() || !strings.HasSuffix(strings.ToLower(de.Name()), ".desktop") {
				continue
			}
			id := strings.TrimSuffix(de.Name(), ".desktop")
			if seenID[id] {
				continue
			}
			raw, err := t.readFile(filepath.Join(dir, de.Name()))
			if err != nil {
				continue
			}
			e, ok := parseLaunchDesktop(raw, id)
			if !ok {
				continue
			}
			e.Snap = dir == "/var/lib/snapd/desktop/applications" ||
				(len(e.Exec) > 0 && launchIsSnapCmd(e.Exec[0], e.Exec[1:]))
			score := 0
			lid := strings.ToLower(id)
			lname := strings.ToLower(e.Name)
			execBase := ""
			if prog := launchEffectiveProgram(e.Exec); len(prog) > 0 {
				execBase = strings.ToLower(filepath.Base(prog[0]))
			}
			switch {
			case lid == want:
				score = 100
			case lname == want:
				score = 90
			case execBase == want:
				score = 80
			case strings.HasSuffix(lid, "."+want) || strings.HasSuffix(lid, "-"+want):
				score = 60
			case strings.Contains(lid, want) || strings.Contains(lname, want):
				score = 40
			}
			if score == 0 {
				continue
			}
			seenID[id] = true
			found = append(found, scored{e: e, score: score})
		}
	}
	sort.SliceStable(found, func(i, j int) bool { return found[i].score > found[j].score })
	out := make([]launchDesktopEntry, 0, 4)
	for _, f := range found {
		if len(out) == 4 {
			break
		}
		out = append(out, f.e)
	}
	return out
}

// parseLaunchDesktop reads the [Desktop Entry] section: Name (first
// unlocalized), Exec (field codes stripped), Terminal. Type must be
// Application if present.
func parseLaunchDesktop(raw []byte, id string) (launchDesktopEntry, bool) {
	e := launchDesktopEntry{ID: id}
	inEntry := false
	sawSection := false
	typeSeen := ""
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimRight(line, "\r")
		s := strings.TrimSpace(line)
		if s == "" || strings.HasPrefix(s, "#") {
			continue
		}
		if strings.HasPrefix(s, "[") {
			if sawSection && inEntry {
				break // the [Desktop Entry] section ended
			}
			if s == "[Desktop Entry]" {
				inEntry = true
				sawSection = true
			} else {
				inEntry = false
			}
			continue
		}
		if !inEntry {
			continue
		}
		k, v, ok := strings.Cut(s, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		switch k {
		case "Name":
			if e.Name == "" {
				e.Name = v
			}
		case "Exec":
			e.Exec = launchSplitExec(v)
		case "Terminal":
			e.Terminal = strings.EqualFold(v, "true")
		case "Type":
			typeSeen = v
		}
	}
	if !sawSection || len(e.Exec) == 0 || (typeSeen != "" && typeSeen != "Application") {
		return launchDesktopEntry{}, false
	}
	return e, true
}

// launchSplitExec splits a .desktop Exec line the way the desktop
// entry spec quotes arguments, then strips the field codes (%f,
// %U, %i, … and %%). No shell expansion happens here.
func launchSplitExec(exec string) []string {
	var out []string
	var cur strings.Builder
	started := false
	inSingle, inDouble, escaped := false, false, false
	flush := func() {
		if started {
			out = append(out, cur.String())
			cur.Reset()
			started = false
		}
	}
	for _, r := range exec {
		if escaped {
			cur.WriteRune(r)
			started = true
			escaped = false
			continue
		}
		switch {
		case r == '\\' && !inSingle:
			if inDouble {
				cur.WriteRune(r)
				started = true
				continue
			}
			escaped = true
			started = true
		case r == '\'' && !inDouble:
			inSingle = !inSingle
			started = true
		case r == '"' && !inSingle:
			inDouble = !inDouble
			started = true
		case (r == ' ' || r == '\t') && !inSingle && !inDouble:
			flush()
		default:
			cur.WriteRune(r)
			started = true
		}
	}
	flush()
	// Field codes: a token that is only a field code is dropped; in
	// other tokens the code is removed (%U → "", %%) → %.
	cleaned := make([]string, 0, len(out))
	for _, tok := range out {
		if launchIsFieldCode(tok) {
			continue
		}
		tok = launchStripFieldCodes(tok)
		if tok == "" {
			continue
		}
		cleaned = append(cleaned, tok)
	}
	return cleaned
}

func launchIsFieldCode(tok string) bool {
	if len(tok) != 2 || tok[0] != '%' {
		return false
	}
	return strings.ContainsRune("fFuUdDnNickvm", rune(tok[1]))
}

func launchStripFieldCodes(tok string) string {
	if !strings.Contains(tok, "%") {
		return tok
	}
	var b strings.Builder
	for i := 0; i < len(tok); i++ {
		if tok[i] == '%' && i+1 < len(tok) {
			switch tok[i+1] {
			case '%':
				b.WriteByte('%')
				i++
				continue
			case 'f', 'F', 'u', 'U', 'd', 'D', 'n', 'N', 'i', 'c', 'k', 'v', 'm':
				i++
				continue
			}
		}
		b.WriteByte(tok[i])
	}
	return b.String()
}

func (t *launchTool) flatpakAppID(ctx context.Context, target string) string {
	qctx, cancel := context.WithTimeout(ctx, launchQueryTimeout)
	defer cancel()
	out, err := t.runQuery(qctx, "flatpak", "list", "--app", "--columns=application")
	if err != nil {
		return ""
	}
	want := strings.ToLower(strings.TrimSuffix(target, ".desktop"))
	for _, line := range strings.Split(out, "\n") {
		id := strings.TrimSpace(line)
		if id == "" {
			continue
		}
		lid := strings.ToLower(id)
		if lid == want || lid == want+".desktop" || lastSegment(lid) == want || strings.Contains(lid, want) {
			return id
		}
	}
	return ""
}

func (t *launchTool) snapName(ctx context.Context, target string) string {
	qctx, cancel := context.WithTimeout(ctx, launchQueryTimeout)
	defer cancel()
	out, err := t.runQuery(qctx, "snap", "list")
	if err != nil {
		return ""
	}
	want := strings.ToLower(target)
	lines := strings.Split(out, "\n")
	for i, line := range lines {
		if i == 0 {
			continue // header
		}
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		if strings.ToLower(f[0]) == want {
			return f[0]
		}
	}
	return ""
}

func lastSegment(id string) string {
	if i := strings.LastIndexAny(id, "./"); i >= 0 {
		return id[i+1:]
	}
	return id
}

// launchShellScript builds the nohup fallback: command -v proves
// the program exists (a missing one is an error, not a silent
// background failure), nohup starts it detached, and $! is echoed
// for process verification. The child's stderr goes to a mktemp
// file echoed after the pid (r305): discarding it made every
// failure reason guesswork. Reads are bounded-tail; the file is
// removed when the capture is pruned.
func launchShellScript(cmd string, args []string) string {
	var b strings.Builder
	b.WriteString("command -v ")
	b.WriteString(launchShellQuote(cmd))
	b.WriteString(" >/dev/null 2>&1 || { echo 'launch: command not found' >&2; exit 127; }; f=$(mktemp \"${TMPDIR:-/tmp}/orion-launch-stderr.XXXXXX\" 2>/dev/null) || f=/dev/null; nohup ")
	b.WriteString(launchShellQuote(cmd))
	if len(args) > 0 {
		b.WriteString(" ")
		b.WriteString(launchShellArgs(args))
	}
	b.WriteString(" >/dev/null 2>\"$f\" & echo $! $f")
	return b.String()
}

// ---- child stderr/exit capture (r305) ------------------------------
//
// Every started launch child registers a bounded stderr tail +
// exit status by pid, so a died/unknown result names WHY (snap
// stub error, missing library, profile lock) instead of "pid
// exited". Bounded: 4KiB tail per child, 32 children kept,
// oldest pruned (temp file removed). The drain goroutine means a
// chatty child never blocks on a full pipe; the child is never
// killed to collect this.
const (
	launchChildStderrCap = 4096
	launchChildKeep      = 32
)

type launchChildCapture struct {
	mu      sync.Mutex
	tail    []byte
	exitErr error
	done    chan struct{} // closed when Wait returns; nil for shell children
	file    string        // shell-child stderr temp file
}

var launchChildCaptures = struct {
	sync.Mutex
	m     map[int]*launchChildCapture
	order []int
}{m: map[int]*launchChildCapture{}}

func launchRegisterChild(pid int, c *launchChildCapture) {
	launchChildCaptures.Lock()
	defer launchChildCaptures.Unlock()
	if _, dup := launchChildCaptures.m[pid]; !dup {
		launchChildCaptures.order = append(launchChildCaptures.order, pid)
	}
	launchChildCaptures.m[pid] = c
	for len(launchChildCaptures.order) > launchChildKeep {
		old := launchChildCaptures.order[0]
		launchChildCaptures.order = launchChildCaptures.order[1:]
		if oc := launchChildCaptures.m[old]; oc != nil && oc.file != "" && oc.file != "/dev/null" {
			_ = os.Remove(oc.file)
		}
		delete(launchChildCaptures.m, old)
	}
}

func (c *launchChildCapture) appendTail(p []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.tail = append(c.tail, p...)
	if len(c.tail) > launchChildStderrCap {
		c.tail = append([]byte{}, c.tail[len(c.tail)-launchChildStderrCap:]...)
	}
}

// launchChildReason returns "exit status N; stderr: <tail>" for a
// registered child, whichever parts exist, "" when nothing was
// captured. A dead child whose Wait has not landed yet gets a
// brief bounded wait so the exit status is not lost to a race.
func launchChildReason(pid int) string {
	launchChildCaptures.Lock()
	c := launchChildCaptures.m[pid]
	launchChildCaptures.Unlock()
	if c == nil {
		return ""
	}
	if c.done != nil && !launchPIDAlive(pid) {
		select {
		case <-c.done:
		case <-time.After(250 * time.Millisecond):
		}
	}
	c.mu.Lock()
	tail := string(c.tail)
	exitErr := c.exitErr
	c.mu.Unlock()
	if tail == "" && c.file != "" && c.file != "/dev/null" {
		if f, err := os.Open(c.file); err == nil {
			if fi, err := f.Stat(); err == nil && fi.Size() > 0 {
				off := fi.Size() - launchChildStderrCap
				if off < 0 {
					off = 0
				}
				buf := make([]byte, fi.Size()-off)
				if _, err := f.ReadAt(buf, off); err == nil {
					tail = string(buf)
				}
			}
			_ = f.Close()
		}
	}
	var parts []string
	if exitErr != nil {
		parts = append(parts, exitErr.Error())
	}
	if s := strings.TrimSpace(tail); s != "" {
		parts = append(parts, "stderr: "+s)
	}
	return strings.Join(parts, "; ")
}

// launchStartShell runs the nohup script synchronously just long
// enough to learn the background pid (or the script's failure),
// then returns; the started program is not waited on.
func launchStartShell(ctx context.Context, script string) (int, error) {
	return launchStartShellMode(ctx, accessmode.Default, script)
}

func launchStartShellMode(ctx context.Context, mode accessmode.Mode, script string) (int, error) {
	c := exec.CommandContext(ctx, "/bin/sh", "-c", script)
	c.Env, _ = launchEnvMode(mode)
	out, err := c.Output()
	if err != nil {
		var ee *exec.ExitError
		reason := strings.TrimSpace(string(out))
		if errors.As(err, &ee) && len(ee.Stderr) > 0 {
			reason = strings.TrimSpace(string(ee.Stderr))
		}
		if reason == "" {
			reason = err.Error()
		}
		return 0, fmt.Errorf("shell: %s", launchOneLine(reason))
	}
	// "<pid> <stderr-file>" (r305); a bare pid still parses.
	fields := strings.Fields(strings.TrimSpace(string(out)))
	if len(fields) == 0 {
		return 0, fmt.Errorf("shell: no pid from the launcher (%q)", strings.TrimSpace(string(out)))
	}
	pid, perr := strconv.Atoi(fields[0])
	if perr != nil || pid <= 0 {
		return 0, fmt.Errorf("shell: no pid from the launcher (%q)", strings.TrimSpace(string(out)))
	}
	if len(fields) > 1 {
		launchRegisterChild(pid, &launchChildCapture{file: fields[1]})
	}
	return pid, nil
}

func launchShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func launchShellArgs(args []string) string {
	if len(args) == 0 {
		return ""
	}
	parts := make([]string, 0, len(args))
	for _, a := range args {
		parts = append(parts, launchShellQuote(a))
	}
	return strings.Join(parts, " ")
}

// ---- process helpers ------------------------------------------------

// launchStartDetached starts cmd with setsid, stdin/stdout on
// /dev/null and stderr captured bounded (r305), returns the pid
// and reaps it in the background (no zombies), recording the
// exit status for launchChildReason.
func launchStartDetached(cmd string, args []string, extraEnv []string) (int, error) {
	return launchStartDetachedMode(accessmode.Default, cmd, args, extraEnv)
}

func launchStartDetachedMode(mode accessmode.Mode, cmd string, args []string, extraEnv []string) (int, error) {
	c := exec.Command(cmd, args...)
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	c.Stdin, c.Stdout = nil, nil
	// Own pipe (not StderrPipe): Wait must not close the read
	// side before the drain goroutine has the tail.
	r, w, perr := os.Pipe()
	if perr != nil {
		c.Stderr = nil
	} else {
		c.Stderr = w
	}
	// Base env by access mode (r305): default = scrubbed (audit
	// P1-3) + recovered session vars; full = os.Environ() intact
	// + fill of missing session vars only. extraEnv is
	// internal-only and appended after, so an explicit override
	// wins over the base.
	base, _ := launchEnvMode(mode)
	// r307: re-normalize after extraEnv so a desktop Exec
	// env-prefix cannot re-disable AT-SPI for the child.
	c.Env = normalizeLaunchA11yEnv(append(base, extraEnv...))
	if err := c.Start(); err != nil {
		if r != nil {
			_ = r.Close()
			_ = w.Close()
		}
		return 0, err
	}
	pid := c.Process.Pid
	capChild := &launchChildCapture{done: make(chan struct{})}
	launchRegisterChild(pid, capChild)
	if r != nil {
		_ = w.Close() // parent copy; EOF when child side closes
		go func() {
			buf := make([]byte, 4096)
			for {
				n, err := r.Read(buf)
				if n > 0 {
					capChild.appendTail(buf[:n])
				}
				if err != nil {
					break
				}
			}
			_ = r.Close()
		}()
	}
	go func() {
		err := c.Wait()
		capChild.mu.Lock()
		capChild.exitErr = err
		capChild.mu.Unlock()
		close(capChild.done)
	}()
	return pid, nil
}

func launchScanProcs() []launchProc {
	ents, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	out := make([]launchProc, 0, 64)
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid <= 0 {
			continue
		}
		raw, err := os.ReadFile("/proc/" + e.Name() + "/cmdline")
		cmdline := ""
		if err == nil {
			cmdline = strings.TrimSpace(strings.ReplaceAll(string(raw), "\x00", " "))
		}
		if cmdline == "" {
			if c, err := os.ReadFile("/proc/" + e.Name() + "/comm"); err == nil {
				cmdline = strings.TrimSpace(string(c))
			}
		}
		if cmdline == "" {
			continue
		}
		out = append(out, launchProc{PID: pid, Cmd: cmdline})
	}
	return out
}

func launchPIDAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func launchRunQuery(ctx context.Context, name string, args ...string) (string, error) {
	return launchRunQueryMode(ctx, accessmode.Default, name, args...)
}

func launchRunQueryMode(ctx context.Context, mode accessmode.Mode, name string, args ...string) (string, error) {
	// launchquery1233: resolve against the query env's PATH
	// (~/.local/bin guaranteed), not the daemon PATH — a
	// user-installed xdg-mime/flatpak/snap was "not found"
	// although shell_exec finds the same bare name. An
	// already-resolved slash path keeps exec.LookPath
	// semantics via lookPathInEnv1227.
	env := launchQueryEnv()
	path, err := lookPathInEnv1227(name, env)
	if err != nil {
		return "", err
	}
	c := exec.CommandContext(ctx, path, args...)
	c.Env = env // scrubbed session env, so wmctrl can reach the display
	// Group-kill on cancel + bounded pipe wait (r321b, mirrors
	// screenshot defaultExecCmd / inputkill320b): bare
	// CommandContext kills only the direct child, then Output()
	// blocked on pipe EOF until a pipe-holding grandchild
	// exited — defeating the 2s query timeout and orphaning it.
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	c.Cancel = func() error {
		if c.Process != nil {
			return syscall.Kill(-c.Process.Pid, syscall.SIGKILL)
		}
		return nil
	}
	c.WaitDelay = 2 * time.Second
	stdoutBuf := &bytes.Buffer{}
	stdout := &cappedWriter{buf: stdoutBuf, limit: launchQueryMaxOutput}
	stderr := &cappedWriter{buf: &bytes.Buffer{}, limit: 16 * 1024}
	c.Stdout = stdout
	c.Stderr = stderr
	runErr := c.Run()
	// r326 (Vega 9ab3c7db): Cancel only fires while the direct
	// child is still running. When it exits first, WaitDelay
	// expiry returned ErrWaitDelay but the pipe-holding
	// grandchild survived orphaned. Kill the group
	// unconditionally before any return (success too: a
	// pipe-detached grandchild outlives a clean query, and a
	// query helper has no legitimate surviving descendant).
	// ESRCH (empty group) is a no-op.
	if c.Process != nil {
		_ = syscall.Kill(-c.Process.Pid, syscall.SIGKILL)
	}
	if runErr != nil {
		return "", runErr
	}
	if _, exceeded, total := stdout.snapshot(); exceeded {
		return "", fmt.Errorf("query %s output %d bytes exceeds %d-byte cap; refusing truncated result", name, total, launchQueryMaxOutput)
	}
	return stdoutBuf.String(), nil
}
