package tools

// Sensitive-capture slice 3 (Nova, r195): shared union +
// screenshot post-check + discard + D10 title gate. Contract
// D6-D8/D10 screenshot legs, seams S3/S5. Negative+innocent
// pairs; session stated per test. Standalone has no AT-SPI
// walk until slice 5, so content is absent and the honest
// standalone label is "partial" (D8 matrix), never "ok".

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
)

// assertNoCaptureFiles fails if any file remains under the fake
// home's screenshot or staged-media dirs.
func assertNoCaptureFiles(t *testing.T, env *fakeScreenshotEnv) {
	t.Helper()
	for _, dir := range []string{
		filepath.Join(env.home, ".orion", "screenshots"),
		filepath.Join(env.home, "Pictures", "orion-screenshots"),
	} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue // never created: nothing written
		}
		for _, e := range entries {
			t.Errorf("file remains after discard: %s", filepath.Join(dir, e.Name()))
		}
	}
}

func countingAux(calls *int) AuxVisionDeps {
	return AuxVisionDeps{Provider: "deepseek", Model: "deepseek-flash",
		Describe: func(ctx context.Context, img []byte, mime, prompt string) (string, model.Usage, error) {
			*calls++
			return "a desktop", model.Usage{TotalTokens: 10}, nil
		}}
}

func gnomeWaylandEnv(t *testing.T) *fakeScreenshotEnv {
	t.Helper()
	env := newFakeScreenshotEnv(t)
	env.tool.getenv = func(key string) string {
		switch key {
		case "WAYLAND_DISPLAY":
			return "wayland-1"
		case "XDG_CURRENT_DESKTOP":
			return "GNOME"
		}
		return ""
	}
	return env
}

// S3 negative (X11): a sensitive title appearing between the
// pre-check and the post union discards the capture before
// encode/write/stage/aux — no final, staged or raw file, no
// aux call, category only.
func TestScreenshotPostTitleFlipDiscards(t *testing.T) {
	env := newFakeScreenshotEnv(t) // X11
	auxCalls := 0
	env.tool.aux = countingAux(&auxCalls)
	calls := 0
	env.tool.windowTitles = func(ctx context.Context) ([]string, error) {
		calls++
		if calls == 1 {
			return []string{"Firefox"}, nil
		}
		return []string{"Bitwarden — vault"}, nil
	}
	ctx := WithVisionInfo(context.Background(), "or-free", "or-free")
	_, err := env.tool.ExecuteResult(ctx, json.RawMessage(`{"send_to_user":true}`))
	if err == nil {
		t.Fatal("post-capture sensitive title = nil, want discard denial")
	}
	var terr *ToolError
	if !errors.As(err, &terr) || terr.Kind != "denied" {
		t.Errorf("error = %v, want denied ToolError", err)
	}
	if !strings.Contains(err.Error(), "password manager") {
		t.Errorf("refusal = %q, want category only", err.Error())
	}
	if strings.Contains(err.Error(), "Bitwarden") {
		t.Errorf("refusal leaks title %q", err.Error())
	}
	if env.captures != 1 {
		t.Errorf("captures = %d, want 1 (discard is post-capture)", env.captures)
	}
	if auxCalls != 0 {
		t.Errorf("aux calls = %d, want 0", auxCalls)
	}
	assertNoCaptureFiles(t, env)
}

// S3 negative (X11): tuple downgrade — pre xdotool list, post
// list failure with only the active window answering — discards
// even though every title seen was clean.
func TestScreenshotDowngradeListToActiveOnlyDiscards(t *testing.T) {
	env := newFakeScreenshotEnv(t) // X11
	calls := 0
	env.tool.windowTitles = func(ctx context.Context) ([]string, error) {
		calls++
		if calls == 1 {
			return []string{"Firefox"}, nil
		}
		return nil, errors.New("xdotool enumeration failed")
	}
	env.tool.activeWindow = func(ctx context.Context) (string, error) {
		return "Firefox", nil
	}
	_, err := env.tool.ExecuteResult(context.Background(), json.RawMessage(`{}`))
	if err == nil {
		t.Fatal("downgrade to active-only = nil, want discard denial")
	}
	var terr *ToolError
	if !errors.As(err, &terr) || terr.Kind != "denied" {
		t.Errorf("error = %v, want denied ToolError", err)
	}
	assertNoCaptureFiles(t, env)
}

// S3 negative (NonPlasma): pre advisory xdotool list, post list
// failure — a downgrade discard, tree or no tree.
func TestScreenshotNonPlasmaPreListPostFailDiscards(t *testing.T) {
	env := gnomeWaylandEnv(t)
	calls := 0
	env.tool.windowTitles = func(ctx context.Context) ([]string, error) {
		calls++
		if calls == 1 {
			return []string{"Firefox"}, nil
		}
		return nil, errors.New("no XWayland windows")
	}
	env.tool.activeWindow = func(ctx context.Context) (string, error) {
		return "Firefox", nil
	}
	_, err := env.tool.ExecuteResult(context.Background(), json.RawMessage(`{}`))
	if err == nil {
		t.Fatal("NonPlasma pre-list post-fail = nil, want discard denial")
	}
	assertNoCaptureFiles(t, env)
}

// S3 negative (Plasma): KWin answering pre and failing post is
// verification lost mid-capture — discard, denied.
func TestScreenshotPlasmaKWinPostFailureDiscards(t *testing.T) {
	env := kdeWaylandEnv(t, []kwinWindow{{Class: "firefox", Active: true}}, nil)
	calls := 0
	env.tool.kwinWindows = func(ctx context.Context) ([]kwinWindow, error) {
		calls++
		if calls == 1 {
			return []kwinWindow{{Class: "firefox", Active: true}}, nil
		}
		return nil, errors.New("KWin helper failed")
	}
	_, err := env.tool.ExecuteResult(context.Background(), json.RawMessage(`{}`))
	if err == nil {
		t.Fatal("KWin post failure = nil, want discard denial")
	}
	var terr *ToolError
	if !errors.As(err, &terr) || terr.Kind != "denied" {
		t.Errorf("error = %v, want denied ToolError", err)
	}
	assertNoCaptureFiles(t, env)
}

// S3 negative (X11): screen locking mid-capture discards with
// the failed kind matching the pre-capture lock refusal.
// Probes: 1 pre-lock check, 2 pre union, 3 post union — locked
// only from the post probe (shotlock850 fixture correction;
// calls>1 locked at the pre union and never captured).
func TestScreenshotLockMidCaptureDiscards(t *testing.T) {
	env := newFakeScreenshotEnv(t) // X11
	calls := 0
	env.tool.screenLocked = func(ctx context.Context) (bool, bool) {
		calls++
		return calls >= 3, true
	}
	res, err := env.tool.ExecuteResult(context.Background(), json.RawMessage(`{}`))
	if err == nil {
		t.Fatal("lock mid-capture = nil, want discard")
	}
	var terr *ToolError
	if !errors.As(err, &terr) || terr.Kind != "execution" {
		t.Errorf("error = %v, want execution (failed) ToolError", err)
	}
	if env.captures != 1 || len(res.Images) != 0 {
		t.Errorf("captures=%d images=%d, want 1/0", env.captures, len(res.Images))
	}
	assertNoCaptureFiles(t, env)
}

// S3 negative (X11): lock known-unlocked pre, lock-unknown post
// is a tuple downgrade — discard.
func TestScreenshotLockUnknownPostDowngradeDiscards(t *testing.T) {
	env := newFakeScreenshotEnv(t) // X11
	calls := 0
	env.tool.screenLocked = func(ctx context.Context) (bool, bool) {
		calls++
		return false, calls == 1
	}
	_, err := env.tool.ExecuteResult(context.Background(), json.RawMessage(`{}`))
	if err == nil {
		t.Fatal("lock-unknown post after known pre = nil, want discard denial")
	}
	assertNoCaptureFiles(t, env)
}

// shotlock850 negative (X11->Wayland): session flips during
// capture; pre/post verdicts described the old session, so the
// capture discards with no image or file escaping.
func TestScreenshotSessionChangeMidCaptureDiscards(t *testing.T) {
	env := newFakeScreenshotEnv(t) // X11
	flipped := false
	env.tool.getenv = func(key string) string {
		switch key {
		case "DISPLAY":
			return ":1"
		case "WAYLAND_DISPLAY":
			if flipped {
				return "wayland-1"
			}
		}
		return ""
	}
	origExec := env.tool.execCmd
	env.tool.execCmd = func(ctx context.Context, name string, args ...string) (string, error) {
		out, err := origExec(ctx, name, args...)
		if name == "spectacle" && len(args) > 1 {
			flipped = true // session changes as capture returns
		}
		return out, err
	}
	res, err := env.tool.ExecuteResult(context.Background(), json.RawMessage(`{"send_to_user":true}`))
	if err == nil {
		t.Fatal("session change mid-capture = nil, want discard denial")
	}
	var terr *ToolError
	if !errors.As(err, &terr) || terr.Kind != "denied" {
		t.Errorf("error = %v, want denied ToolError", err)
	}
	if len(res.Images) != 0 {
		t.Errorf("discard returned %d image(s), want 0", len(res.Images))
	}
	if env.captures != 1 {
		t.Errorf("captures = %d, want 1", env.captures)
	}
	assertNoCaptureFiles(t, env)
}

// shotlock850 innocent pin (X11): lock unknown on every probe
// is the D8 partial proceed (label partial, never ok) — only a
// KNOWN pre state downgrading to unknown discards.
func TestScreenshotLockUnknownThroughoutPartial(t *testing.T) {
	env := newFakeScreenshotEnv(t) // X11
	env.tool.screenLocked = func(ctx context.Context) (bool, bool) {
		return false, false
	}
	s := parseSummary(t, env.call(t, `{}`))
	if s.SensitiveCheck != "partial" {
		t.Errorf("sensitive_check = %q, want partial (lock unknown)", s.SensitiveCheck)
	}
}

// S3 negative (X11): parent cancel at the post union surfaces
// as timeout kind, never masked as denied, file still deleted.
func TestScreenshotCancelPostDiscardsTimeout(t *testing.T) {
	env := newFakeScreenshotEnv(t) // X11
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	env.tool.windowTitles = func(c context.Context) ([]string, error) {
		calls++
		if calls == 1 {
			return []string{"Firefox"}, nil
		}
		cancel()
		return nil, context.Canceled
	}
	_, err := env.tool.ExecuteResult(ctx, json.RawMessage(`{}`))
	if err == nil {
		t.Fatal("cancel post = nil, want timeout discard")
	}
	var terr *ToolError
	if !errors.As(err, &terr) || terr.Kind != "timeout" {
		t.Errorf("error = %v, want timeout ToolError", err)
	}
	assertNoCaptureFiles(t, env)
}

// S3 negative (X11): parent cancel at the pre union is timeout,
// not a sensitive denial, and nothing is captured.
func TestScreenshotCancelPreTimeout(t *testing.T) {
	env := newFakeScreenshotEnv(t) // X11
	ctx, cancel := context.WithCancel(context.Background())
	env.tool.windowTitles = func(c context.Context) ([]string, error) {
		cancel()
		return nil, context.Canceled
	}
	_, err := env.tool.ExecuteResult(ctx, json.RawMessage(`{}`))
	if err == nil {
		t.Fatal("cancel pre = nil, want timeout")
	}
	var terr *ToolError
	if !errors.As(err, &terr) || terr.Kind != "timeout" {
		t.Errorf("error = %v, want timeout ToolError", err)
	}
	if env.captures != 0 {
		t.Errorf("captures = %d, want 0", env.captures)
	}
}

// S5 negative (X11, D10 screenshot leg): the active title
// fetched for the summary flips sensitive after the post union
// — discard + denied, title absent from the error, no file.
func TestScreenshotActiveTitleFlipGateDiscards(t *testing.T) {
	env := newFakeScreenshotEnv(t) // X11, list clean pre+post
	env.tool.activeWindow = func(ctx context.Context) (string, error) {
		return "Bitwarden — vault", nil
	}
	_, err := env.tool.ExecuteResult(context.Background(), json.RawMessage(`{"send_to_user":true}`))
	if err == nil {
		t.Fatal("sensitive active title at summary fetch = nil, want discard denial")
	}
	var terr *ToolError
	if !errors.As(err, &terr) || terr.Kind != "denied" {
		t.Errorf("error = %v, want denied ToolError", err)
	}
	if strings.Contains(err.Error(), "Bitwarden") {
		t.Errorf("refusal leaks title %q", err.Error())
	}
	assertNoCaptureFiles(t, env)
}

// S3/D6 pin: the verified mark skips both union legs including
// the lock leg; ground's label is carried unchanged.
func TestScreenshotVerifiedMarkSkipsUnionAndLock(t *testing.T) {
	env := newFakeScreenshotEnv(t)
	kwinCalls, titleCalls, lockCalls := 0, 0, 0
	env.tool.kwinWindows = func(ctx context.Context) ([]kwinWindow, error) {
		kwinCalls++
		return nil, errors.New("must not be called")
	}
	env.tool.windowTitles = func(ctx context.Context) ([]string, error) {
		titleCalls++
		return nil, errors.New("must not be called")
	}
	env.tool.screenLocked = func(ctx context.Context) (bool, bool) {
		lockCalls++
		return true, true // would refuse if consulted
	}
	res, err := env.tool.ExecuteResult(
		WithSensitiveVerified(context.Background(), "partial"),
		json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("verified capture = %v, want nil", err)
	}
	if kwinCalls != 0 || titleCalls != 0 || lockCalls != 0 {
		t.Errorf("union source calls kwin=%d titles=%d lock=%d, want 0/0/0",
			kwinCalls, titleCalls, lockCalls)
	}
	if s := parseSummary(t, res); s.SensitiveCheck != "partial" {
		t.Errorf("sensitive_check = %q, want ground's carried label partial", s.SensitiveCheck)
	}
}

// S3 innocent (X11): clean pre+post captures; standalone
// content is absent until slice 5, so the label is partial.
func TestScreenshotCleanPrePostPartialLabel(t *testing.T) {
	env := newFakeScreenshotEnv(t) // X11
	s := parseSummary(t, env.call(t, `{}`))
	if s.SensitiveCheck != "partial" {
		t.Errorf("sensitive_check = %q, want partial (no content walk standalone yet)", s.SensitiveCheck)
	}
	if s.FocusedWindow != "Kate — notes.txt" {
		t.Errorf("focused_window = %q, want clean title present", s.FocusedWindow)
	}
	if _, err := os.Stat(s.File); err != nil {
		t.Errorf("final file missing: %v", err)
	}
}

// S3 innocent (NonPlasma): silent advisory source pre and post
// (same tuple) proceeds labelled partial — the GNOME portal
// shape must not refuse blind.
func TestScreenshotNonPlasmaSilentSameTupleProceeds(t *testing.T) {
	env := gnomeWaylandEnv(t)
	env.tool.windowTitles = func(ctx context.Context) ([]string, error) {
		return nil, errors.New("no XWayland windows")
	}
	env.tool.activeWindow = func(ctx context.Context) (string, error) {
		return "", errors.New("no active X window")
	}
	s := parseSummary(t, env.call(t, `{}`))
	if s.SensitiveCheck != "partial" {
		t.Errorf("sensitive_check = %q, want partial", s.SensitiveCheck)
	}
}

// S3 innocent (NonPlasma): a stronger post tuple never upgrades
// the label past pre — silent pre, advisory list post, partial.
func TestScreenshotStrongerPostNeverUpgrades(t *testing.T) {
	env := gnomeWaylandEnv(t)
	calls := 0
	env.tool.windowTitles = func(ctx context.Context) ([]string, error) {
		calls++
		if calls == 1 {
			return nil, errors.New("no XWayland windows")
		}
		return []string{"Firefox"}, nil
	}
	env.tool.activeWindow = func(ctx context.Context) (string, error) {
		return "", errors.New("no active X window")
	}
	s := parseSummary(t, env.call(t, `{}`))
	if s.SensitiveCheck != "partial" {
		t.Errorf("sensitive_check = %q, want partial (never upgrade past pre)", s.SensitiveCheck)
	}
}

// S3 innocent (X11 region): region capture proceeds and no raw
// full-screen capture-* file remains afterwards.
func TestScreenshotRegionRawRemoved(t *testing.T) {
	env := newFakeScreenshotEnv(t) // X11
	s := parseSummary(t, env.call(t, `{"region":{"x":0,"y":0,"width":100,"height":100}}`))
	if _, err := os.Stat(s.File); err != nil {
		t.Errorf("final file missing: %v", err)
	}
	entries, err := os.ReadDir(filepath.Join(env.home, ".orion", "screenshots"))
	if err != nil {
		t.Fatalf("read screenshots dir: %v", err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "capture-") {
			t.Errorf("raw capture file remains: %s", e.Name())
		}
	}
}

// S3 negative (X11): raw-delete failure on discard never
// rescues the capture — the denial stands and carries a
// cleanup note naming our own raw path.
func TestScreenshotDiscardRemoveFailureStands(t *testing.T) {
	env := newFakeScreenshotEnv(t) // X11
	calls := 0
	env.tool.windowTitles = func(ctx context.Context) ([]string, error) {
		calls++
		if calls == 1 {
			return []string{"Firefox"}, nil
		}
		return []string{"Bitwarden — vault"}, nil
	}
	env.tool.removeFile = func(path string) error {
		return errors.New("permission denied")
	}
	_, err := env.tool.ExecuteResult(context.Background(), json.RawMessage(`{}`))
	if err == nil {
		t.Fatal("discard with remove failure = nil, want denial standing")
	}
	var terr *ToolError
	if !errors.As(err, &terr) || terr.Kind != "denied" {
		t.Errorf("error = %v, want denied ToolError", err)
	}
	if !strings.Contains(err.Error(), "cleanup failed") ||
		!strings.Contains(err.Error(), "capture-") {
		t.Errorf("error = %q, want cleanup note naming the raw path", err.Error())
	}
	if strings.Contains(err.Error(), "Bitwarden") {
		t.Errorf("refusal leaks title %q", err.Error())
	}
}
