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
//	url   : xdg-open → gio open → known browser binary → nohup
//	file  : xdg-open → gio open → nohup (file must exist)
//	binary: the binary in PATH (or an absolute path) → nohup
//
// Every candidate in the chain is tried at most ONCE per call and
// the result names what was attempted, what failed and why — the
// model gets an actionable next step instead of an opaque error.
// A failed call does not retry itself: the error says do not
// repeat the same call; switch method (kind=binary with a full
// path, a different target spelling) or report it missing.
//
// Detached start: setsid, stdio to /dev/null, wait reaped in a
// goroutine. The environment is the daemon's own through the
// scrubEnv choke-point (DISPLAY / WAYLAND_DISPLAY /
// DBUS_SESSION_BUS_ADDRESS / XAUTHORITY survive scrubbing and
// are what makes a GUI app appear on the owner's screen; the
// daemon's credentials do not — the browser auto fallback
// reaches a real chrome/firefox through this path, so an
// unscrubbed env here reopens audit P1-3); nothing is launched
// with a model-supplied environment.
//
// Verification: "process" when the started pid is alive or a new
// process matching the candidate name shows up in /proc within
// wait_ms; otherwise the result says "unverified" and points at
// screenshot/ground rather than claiming success.
//
// RiskClass: destructive (execs local programs). Plan mode
// refuses it and the child registry excludes it like the other
// exec-class tools.
package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

	"github.com/irfan/orion/internal/launchargs"
	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
)

func init() {
	RegisterFactory("launch", func(deps ToolDeps) (Tool, error) { return newLaunchTool(), nil })
}

const (
	launchDefaultWaitMs = 1200
	launchMaxWaitMs     = 5000
	launchMaxTargetLen  = 512
	launchMaxArgs       = 16
	launchMaxArgLen     = 256
	launchQueryTimeout  = 2 * time.Second
)

type launchTool struct {
	mu sync.Mutex // serialises attempts (a launch is a user-visible action)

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
	now        func() time.Time
	runQuery   func(ctx context.Context, name string, args ...string) (string, error)
	getenv     func(string) string
}

type launchProc struct {
	PID int
	Cmd string
}

func newLaunchTool() *launchTool {
	return &launchTool{
		start:      launchStartDetached,
		startShell: launchStartShell,
		lookPath:   exec.LookPath,
		readDir:    os.ReadDir,
		readFile:   os.ReadFile,
		stat:       os.Stat,
		procScan:   launchScanProcs,
		now:        time.Now,
		runQuery:   launchRunQuery,
		getenv:     os.Getenv,
	}
}

func (t *launchTool) Name() string { return "launch" }

func (t *launchTool) RiskClass() permissions.Class { return permissions.ClassDestructive }

func (t *launchTool) Description() string {
	return "Open an app, file or URL on the desktop with fallbacks: app name or .desktop id (desktop entry → gtk-launch → flatpak → snap → binary → nohup), file or URL (xdg-open → gio open → browser/nohup). Returns the method that started it, the pid, and whether a process/window was confirmed; on failure lists what was tried and the next action. Do not use input clicks on icons to launch."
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
		p := launchResolveFile(target)
		if _, err := t.stat(p); err != nil {
			return "", fmt.Errorf("launch %q: file not found (%v) — next: check the path with file_list/file_read, then open it with kind=app and args=[<path>]; do not call launch again with the same target and kind", target, err)
		}
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	attempts := t.candidates(ctx, kind, target, extra)
	if len(attempts) == 0 {
		return "", fmt.Errorf("launch %q: nothing to try (kind=%s). %s", target, kind, launchHint(target, kind))
	}

	baseline := t.procScan()
	var fails []launchFail
	for _, c := range attempts {
		if err := ctx.Err(); err != nil {
			fails = append(fails, launchFail{c.mode, "cancelled: " + err.Error()})
			break
		}
		var pid int
		var err error
		if c.script != "" {
			pid, err = t.startShell(ctx, c.script)
		} else {
			pid, err = t.start(c.cmd, c.args, c.env)
		}
		if err != nil {
			fails = append(fails, launchFail{c.mode, err.Error()})
			continue
		}
		verified, who := t.verify(pid, c.expect, baseline, time.Duration(waitMs)*time.Millisecond)
		var b strings.Builder
		fmt.Fprintf(&b, "launched %q via %s: pid %d", target, c.mode, pid)
		if c.note != "" {
			fmt.Fprintf(&b, " (%s)", c.note)
		}
		if verified {
			fmt.Fprintf(&b, "; verification: process %s running", who)
		} else {
			fmt.Fprintf(&b, "; verification: unverified — no process/window confirmation within %dms (check with screenshot or ground)", waitMs)
		}
		if len(fails) > 0 {
			fmt.Fprintf(&b, "; skipped: %s", launchFormatFails(fails))
		}
		return b.String(), nil
	}
	return "", fmt.Errorf(
		"launch %q failed — tried %d method(s): %s. next: %s (do not repeat this same call; pick another method or tell the owner it is not installed)",
		target, len(fails), launchFormatFails(fails), launchHint(target, kind))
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

type launchCandidate struct {
	mode   string
	cmd    string
	args   []string
	env    []string
	expect []string // process name tokens that confirm it started
	note   string
	// script is the nohup fallback: a POSIX-sh script that checks
	// the command exists (command -v), starts it with nohup in the
	// background and echoes the pid. cmd/args are unused then.
	script string
}

var launchBrowserNames = []string{"xdg-open", "gio", "google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "firefox"}

func (t *launchTool) candidates(ctx context.Context, kind, target string, extra []string) []launchCandidate {
	switch kind {
	case "url":
		return t.urlCandidates(target)
	case "file":
		return t.fileCandidates(target)
	case "binary":
		return t.binaryCandidates(target, extra)
	case "app":
		return t.appCandidates(ctx, target, extra)
	}
	return nil
}

func (t *launchTool) urlCandidates(raw string) []launchCandidate {
	var out []launchCandidate
	if p, err := t.lookPath("xdg-open"); err == nil {
		out = append(out, launchCandidate{mode: "xdg-open", cmd: p, args: []string{raw}, expect: launchBrowserNames})
	}
	if p, err := t.lookPath("gio"); err == nil {
		out = append(out, launchCandidate{mode: "gio open", cmd: p, args: []string{"open", raw}, expect: launchBrowserNames})
	}
	for _, name := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "firefox"} {
		if p, err := t.lookPath(name); err == nil {
			out = append(out, launchCandidate{mode: "browser " + name, cmd: p, args: []string{raw}, expect: []string{name}})
		}
	}
	out = append(out, launchCandidate{
		mode:   "shell nohup",
		script: launchShellScript("xdg-open", []string{raw}),
		expect: launchBrowserNames,
	})
	return out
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

func (t *launchTool) fileCandidates(path string) []launchCandidate {
	resolved := launchResolveFile(path)
	var out []launchCandidate
	if p, err := t.lookPath("xdg-open"); err == nil {
		out = append(out, launchCandidate{mode: "xdg-open", cmd: p, args: []string{resolved}})
	}
	if p, err := t.lookPath("gio"); err == nil {
		out = append(out, launchCandidate{mode: "gio open", cmd: p, args: []string{"open", resolved}})
	}
	out = append(out, launchCandidate{
		mode:   "shell nohup",
		script: launchShellScript("xdg-open", []string{resolved}),
	})
	return out
}

func (t *launchTool) binaryCandidates(target string, extra []string) []launchCandidate {
	var out []launchCandidate
	if p, err := t.lookPath(target); err == nil {
		out = append(out, launchCandidate{mode: "binary", cmd: p, args: extra, expect: []string{filepath.Base(p)}})
	}
	if strings.HasPrefix(target, "/") || strings.HasPrefix(target, "~/") {
		p := target
		if strings.HasPrefix(p, "~/") {
			if home, err := os.UserHomeDir(); err == nil {
				p = filepath.Join(home, p[2:])
			}
		}
		if fi, err := t.stat(p); err == nil && !fi.IsDir() {
			out = append(out, launchCandidate{mode: "binary", cmd: p, args: extra, expect: []string{filepath.Base(p)}})
		}
	}
	out = append(out, launchCandidate{
		mode:   "shell nohup",
		script: launchShellScript(target, extra),
		expect: []string{filepath.Base(target)},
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
		out = append(out, launchCandidate{mode: "desktop entry " + e.ID, cmd: cmd, args: args, expect: []string{filepath.Base(e.Exec[0])}, note: e.Name})
	}
	if len(entries) > 0 {
		if p, err := t.lookPath("gtk-launch"); err == nil {
			out = append(out, launchCandidate{mode: "gtk-launch", cmd: p, args: []string{entries[0].ID}, expect: []string{filepath.Base(entries[0].Exec[0])}})
		}
	}
	if p, err := t.lookPath("flatpak"); err == nil {
		if id := t.flatpakAppID(ctx, target); id != "" {
			out = append(out, launchCandidate{mode: "flatpak run " + id, cmd: p, args: append([]string{"run", id}, extra...), expect: []string{strings.ToLower(lastSegment(id))}})
		}
	}
	if p, err := t.lookPath("snap"); err == nil {
		if name := t.snapName(ctx, target); name != "" {
			out = append(out, launchCandidate{mode: "snap run " + name, cmd: p, args: append([]string{"run", name}, extra...), expect: []string{name}})
		}
	}
	if p, err := t.lookPath(target); err == nil {
		out = append(out, launchCandidate{mode: "binary", cmd: p, args: extra, expect: []string{filepath.Base(p)}})
	}
	out = append(out, launchCandidate{
		mode:   "shell nohup",
		script: launchShellScript(target, extra),
		expect: []string{filepath.Base(target)},
	})
	return out
}

// verify polls /proc and the started pid for up to wait: "process"
// when the pid is alive or a new process matching one of the
// expected name tokens appeared. wait == 0 returns unverified.
func (t *launchTool) verify(pid int, expect []string, baseline []launchProc, wait time.Duration) (bool, string) {
	if wait <= 0 {
		return false, ""
	}
	deadline := t.now().Add(wait)
	basePIDs := make(map[int]bool, len(baseline))
	for _, p := range baseline {
		basePIDs[p.PID] = true
	}
	for {
		if pid > 0 && launchPIDAlive(pid) {
			// Settle recheck: a launcher that dies immediately
			// (snap-confine under NoNewPrivileges) must not read
			// as success — fake-success bug 2026-12-15.
			time.Sleep(400 * time.Millisecond)
			if launchPIDAlive(pid) {
				return true, fmt.Sprintf("pid %d", pid)
			}
			return false, ""
		}
		for _, p := range t.procScan() {
			if basePIDs[p.PID] {
				continue
			}
			for _, tok := range expect {
				if tok != "" && strings.Contains(strings.ToLower(p.Cmd), strings.ToLower(tok)) {
					return true, fmt.Sprintf("%q (pid %d)", tok, p.PID)
				}
			}
		}
		if t.now().After(deadline) {
			return false, ""
		}
		time.Sleep(80 * time.Millisecond)
	}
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
			score := 0
			lid := strings.ToLower(id)
			lname := strings.ToLower(e.Name)
			execBase := ""
			if len(e.Exec) > 0 {
				execBase = strings.ToLower(filepath.Base(e.Exec[0]))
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
// for process verification.
func launchShellScript(cmd string, args []string) string {
	var b strings.Builder
	b.WriteString("command -v ")
	b.WriteString(launchShellQuote(cmd))
	b.WriteString(" >/dev/null 2>&1 || { echo 'launch: command not found' >&2; exit 127; }; nohup ")
	b.WriteString(launchShellQuote(cmd))
	if len(args) > 0 {
		b.WriteString(" ")
		b.WriteString(launchShellArgs(args))
	}
	b.WriteString(" >/dev/null 2>&1 & echo $!")
	return b.String()
}

// launchStartShell runs the nohup script synchronously just long
// enough to learn the background pid (or the script's failure),
// then returns; the started program is not waited on.
func launchStartShell(ctx context.Context, script string) (int, error) {
	c := exec.CommandContext(ctx, "/bin/sh", "-c", script)
	c.Env = scrubEnv() // audit P1-3: no daemon credentials in the launched app (or its shell)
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
	pid, perr := strconv.Atoi(strings.TrimSpace(string(out)))
	if perr != nil || pid <= 0 {
		return 0, fmt.Errorf("shell: no pid from the launcher (%q)", strings.TrimSpace(string(out)))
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

// launchStartDetached starts cmd with setsid and stdio on /dev/null,
// returns the pid and reaps it in the background (no zombies).
// launchIsSnapTarget reports whether cmd is a snap binary or a
// `snap run` invocation. Snap apps need snap-confine, which the
// daemon's NoNewPrivileges=true blocks when started as a direct
// child (2026-12-14 root cause; fix was laptop-only and lost in
// the 2026-12-15 deploy — now in source).
func launchIsSnapTarget(cmd string, args []string) bool {
	if strings.HasPrefix(cmd, "/snap/") || strings.Contains(cmd, "/snapd/snap/") {
		return true
	}
	return filepath.Base(cmd) == "snap" && len(args) > 0 && args[0] == "run"
}

func launchStartDetached(cmd string, args []string, extraEnv []string) (int, error) {
	// Snap targets escape the daemon's NoNewPrivileges via a
	// transient user scope; systemd-run is the proven path.
	if launchIsSnapTarget(cmd, args) {
		if sr, err := exec.LookPath("systemd-run"); err == nil {
			args = append([]string{"--user", "--scope", "--quiet", "--", cmd}, args...)
			cmd = sr
		}
	}
	c := exec.Command(cmd, args...)
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	c.Stdin, c.Stdout, c.Stderr = nil, nil, nil
	// Base is always the scrubbed env (audit P1-3) — never nil
	// (full inheritance) and never os.Environ(). extraEnv is
	// internal-only and appended after, so an explicit override
	// wins over the scrubbed base.
	c.Env = append(scrubEnv(), extraEnv...)
	if err := c.Start(); err != nil {
		return 0, err
	}
	pid := c.Process.Pid
	go func() { _ = c.Wait() }()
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
	path, err := exec.LookPath(name)
	if err != nil {
		return "", err
	}
	c := exec.CommandContext(ctx, path, args...)
	c.Env = scrubEnv() // audit P1-3: query helpers get no daemon credentials either
	out, err := c.Output()
	return string(out), err
}
