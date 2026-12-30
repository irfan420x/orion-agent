// Package tools — screenshot (computer-use tool 1 of 5, M1).
//
// screenshot captures the desktop and returns the image to the model
// as a ToolResult image, plus a JSON summary (focused window, cursor
// position, backend, file). It is read-only on the desktop —
// RiskClass Network, because the image is sent to the model provider
// (F-M2R-6) — and it takes NO input: no click, no key, no window
// control (plan §6.2 M1).
//
// Backends (M-F6): a session-aware chain of the desktop's own
// non-interactive capture tools, tried in desktop-preferred order
// with fall-through on probe AND capture failure — a backend that
// is installed but cannot capture on this compositor (grim on KDE,
// spectacle on GNOME) never dead-ends the tool while another works:
//
//  1. spectacle — KDE (Wayland + X11), proven non-interactive, no
//     portal dialog (M0/M1 live probes). The routine path on KDE.
//  2. grim — wlroots compositors (sway, Hyprland, …) via
//     wlr-screencopy, Wayland only.
//  3. portal — org.freedesktop.portal.Screenshot via the Python gi
//     helper (screenshot_portal.go). Preferred on GNOME, where GNOME
//     Shell denies the Screenshot D-Bus API gnome-screenshot
//     uses; fall-through elsewhere. May show the desktop's own
//     consent dialog.
//  4. gnome-screenshot — GNOME (Wayland + X11), fall-through
//     where the portal is absent or declined.
//  5. scrot — X11 only; never run on Wayland (it would capture the
//     XWayland root, not the desktop).
//
// Every backend writes a PNG into Orion's 0700 screenshot dir
// (the raw file itself is backend-created, so its mode is the
// process umask — the 0700 dir is what protects it; the finished
// screenshot Orion writes is 0600) and feeds the SAME downstream
// pipeline (raw-size + pixel bounds, crop, scale, format,
// per-image cap) behind the SAME gates (approval class, unattended
// refusal, sensitive-window check, shared capture budget) — the
// chain changes how pixels are obtained, never what is allowed.
// Capability is detected per call, never cached (plan §4.7-5);
// when nothing usable is installed the error names the session,
// the desktop, what was tried, and which package to install.
//
// NOT a backend: portal ScreenCast / PipeWire — proven end-to-end
// by the M1 W2 probe (granted node 92, BGRA 1920x1080 frames via
// the C consumer ~/orion-computer-use/m1/m1-pw-capture.c), but not
// vendored: there is no usable CLI/GStreamer/ffmpeg shortcut on
// the stock install, so it needs a native PipeWire consumer — Go
// cgo against libpipewire, or a vendored C helper with a build
// story for a repo that is otherwise pure stdlib with zero
// external deps — and every ScreenCast session costs the user a
// portal dialog click because grants do not persist (M1 W1), so
// it could never be the routine single-screenshot path anyway; it
// belongs to live-stream/continuous capture. The full limitation
// and fallback guidance live in docs/screenshot-wayland.md. KWin
// ScreenShot2 D-Bus was dead on the probed session
// (UnknownObject) and is not attempted.
//
// Cursor: screenshots on this laptop do NOT render the pointer
// (proven by the M1 W3 probe for both spectacle and PipeWire
// frames), so the tool reports the cursor position NUMERICALLY
// (xdotool getmouselocation) and marks cursor_visible_in_image
// false — the model must never be told to look for the pointer in
// the image. Focused window comes from xdotool too (XWayland
// windows only; a native Wayland window reports as unknown).
//
// Safety (plan §5.3, enforced in code, not prompt text):
//   - a password-manager / bank / payment / OTP window focused or
//     visible refuses the capture before anything is taken, and
//     the refusal never names or stores the sensitive content.
//     On Wayland the check unions xdotool (XWayland) with the
//     KWin window list (native Wayland, M-J1); Plasma and any
//     unclassifiable Wayland desktop fail closed when KWin
//     enumeration fails (a stripped env may be Plasma), only a
//     known non-Plasma Wayland desktop reports sensitive_check
//     "partial" honestly; malformed KWin output is an
//     enumeration failure, never an empty window list.
//     Standalone captures run the AT-SPI content walk in the
//     same union, before and after capture (sensitive-capture
//     slices 3+5): an innocent-titled sign-in/OTP form refuses
//     or discards exactly as in ground; a hit, a lost source, a
//     tuple downgrade or a mid-capture lock discards the
//     capture before encode/write/stage/aux, and the raw
//     full-screen file is deleted explicitly after any crop.
//     Tree unavailable (no AT-SPI backend) caps the label at
//     "partial", never "ok": "ok" is the D4 tuple —
//     (every-window, complete-reconciled, known-unlocked) —
//     and anything weaker is honestly "partial";
//   - screenshots stay local: finished files are 0600 in the
//     0700 ~/.orion/screenshots/ dir (the backend-created raw
//     file is umask inside that dir, removed after the call),
//     swept after 24h on the next capture (sweep-on-next-
//     capture retention, not a hard deletion deadline), and never
//     sent anywhere except inside the provider request that asked
//     for them;
//   - cron/unattended turns refuse outright (plan §11.3).
//
// Rate limits (plan §4.1, enforced here): min 1s between captures,
// max 15 per turn, max 120 per hour. The min interval is per tool
// instance; the per-turn/hour counting is the SHARED capture
// budget (F-A23W2-14 / F-M2R-16) — ground, screenshot and input
// charge one counter, parent and children together. The per-turn
// counter resets on BeginTurn, which the agent loop calls once
// per turn — but only for the budget's owner (see
// CaptureBudget): a child registry's tools never reset it.
package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"image/png"
	"io"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"github.com/irfan/orion/internal/accessmode"
	"github.com/irfan/orion/internal/filelock"
	"github.com/irfan/orion/internal/launchargs"
	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
)

func init() {
	RegisterFactory("screenshot", func(deps ToolDeps) (Tool, error) {
		t := newScreenshotToolWithBudgetMode(deps.CaptureBudget, deps.CaptureBudgetOwner, deps.AccessMode)
		t.media = deps.Media
		t.aux = deps.AuxVision
		// Standalone AT-SPI walk (sensitive-capture slice 5,
		// contract D11): only this factory wires it, from a
		// dedicated ground tool with a private budget that is
		// never charged (the input tool's precedent) — one
		// capture, one charge; the walk itself is free. Its
		// homeDir/lookPath/exec defaults are the real ones, and
		// the embedded AT-SPI helper is installed by the walk
		// itself. Embedded instances (ground/input) stay nil.
		g := newGroundTool()
		t.atspiTree = g.atspiTree
		return t, nil
	})
}

// Screenshot limits (plan §4.1). The per-turn/hour numbers alias
// the shared capture budget's default-mode numbers (F-A23W2-14;
// full lifts via captureLimits, P0-8): one limit across ground
// + screenshot + input, not one per tool. The min interval
// stays per tool instance in both modes.
const (
	screenshotMinInterval   = time.Second
	screenshotMaxPerTurn    = captureMaxPerTurn
	screenshotMaxPerHour    = captureMaxPerHour
	screenshotDefaultWidth  = 1280
	screenshotMinWidth      = 640
	screenshotMaxWidth      = 1920
	screenshotRetention     = 24 * time.Hour
	screenshotMaxScaleTries = 4
	// screenshotRawRetention bounds crash leftovers (F-M2R-33):
	// the raw spectacle PNG is removed by defer on a clean return,
	// but a killed process (or a crash between capture and return)
	// never runs the defer. Raw files therefore get a much shorter
	// retention than finished screenshots: a raw capture older than
	// an hour cannot belong to a live capture (one capture takes
	// seconds), so the next capture's prune sweep deletes it. The
	// "raw file never remains" claim is now true within an hour
	// even for kills, not only on clean returns. Finished
	// screenshot-* files keep the 24 h retention.
	screenshotRawRetention = time.Hour
	// screenshotMaxRawBytes bounds the raw backend PNG's
	// COMPRESSED size before decode (M-F6): 64 MiB is far above
	// a real 4K PNG screenshot. Compressed size alone does not
	// bound decode memory — a solid-colour 30000x30000 PNG is
	// well under 1 MiB and decodes to ~900M pixels — so
	// decodeCaptureImage also refuses above
	// screenshotMaxRawPixels at DecodeConfig, before allocating
	// (M-F6 review P2-2). The finished image is separately
	// capped at MaxImageBytes.
	screenshotMaxRawBytes = 64 << 20
	// screenshotMaxRawPixels caps decoded pixels: 64M covers
	// real multi-monitor captures (3x4K ≈ 25M, 8K ≈ 33M) while
	// bounding the decode allocation to ~512 MiB worst case
	// (64M px at 8 bytes/px for a 16-bit RGBA64 PNG).
	screenshotMaxRawPixels = 64_000_000
	// Exec bounds (M-F6 review P2-1), following the input/ground
	// per-call context.WithTimeout pattern: a hanging backend
	// probe or capture times out and falls through instead of
	// blocking the tool, and no exec buffers unbounded output.
	screenshotProbeTimeout   = 5 * time.Second
	screenshotCaptureTimeout = 15 * time.Second
	screenshotExecTimeout    = 5 * time.Second // xdotool / loginctl helpers
	// screenshotMaxExecOutput caps each exec stream (stdout and
	// stderr separately) in defaultExecCmd. 1 MiB is far above
	// a --version line or a window-title list; a spewing binary
	// is truncated, never buffered whole.
	screenshotMaxExecOutput = 1 << 20
	// screenshotMaxErrorOutput bounds backend output/error text
	// embedded in an error returned to the model.
	screenshotMaxErrorOutput = 512
)

// screenshotArgs is the tool's JSON arguments.
type screenshotArgs struct {
	Display  string   `json:"display"`   // primary | all | <name>
	Region   *region  `json:"region"`    // crop in pixels, optional
	Scale    *float64 `json:"scale"`     // 0.25–1.0, default 1.0
	Format   string   `json:"format"`    // jpeg (default) | png
	MaxWidth *int     `json:"max_width"` // default 1280, range 640–1920
	// SendToUser stages the capture in a MEDIA-sendable dir and
	// returns media_file + media_tag (F-A24-4, M-J1). Default
	// false: no screen copy ever leaves ~/.orion unless asked.
	SendToUser bool `json:"send_to_user"`
}

// region is a pixel crop rectangle.
type region struct {
	X      int `json:"x"`
	Y      int `json:"y"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

// screenshotSummary is the JSON text returned with the image.
type screenshotSummary struct {
	Backend              string     `json:"backend"`
	Session              string     `json:"session"` // wayland | x11
	File                 string     `json:"file"`
	Width                int        `json:"width"`
	Height               int        `json:"height"`
	Format               string     `json:"format"`
	SizeBytes            int        `json:"size_bytes"`
	Display              string     `json:"display"`
	FocusedWindow        string     `json:"focused_window,omitempty"`
	Cursor               *cursorPos `json:"cursor,omitempty"`
	CursorVisibleInImage bool       `json:"cursor_visible_in_image"`
	// SensitiveCheck is the honest D4 tuple label: "ok" only
	// for (every-window, complete-reconciled, known-unlocked);
	// "partial" for anything weaker that still proceeded.
	// Required-source failure refuses, so no summary carries
	// "unavailable" — the refusal is the label.
	SensitiveCheck string `json:"sensitive_check"` // ok | partial
	// MediaFile/MediaTag are set only with send_to_user:true
	// (F-A24-4): the staged MEDIA-sendable copy and the exact
	// MEDIA:<path> line to relay to the user.
	MediaFile string `json:"media_file,omitempty"`
	MediaTag  string `json:"media_tag,omitempty"`
	// MediaError is set instead of MediaFile/MediaTag when
	// send_to_user was asked but staging/sendability failed:
	// the capture still returns, honestly noting why no tag
	// is promised (M-J1 fix round 1).
	MediaError string `json:"media_error,omitempty"`
	// VisionRoute: "main" (image returned), "aux" (described by
	// the aux vision model; Description set, no image returned),
	// or "none" (no vision route; send_to_user only).
	VisionRoute string `json:"vision_route,omitempty"`
	AuxProvider string `json:"aux_provider,omitempty"`
	AuxModel    string `json:"aux_model,omitempty"`
	Description string `json:"description,omitempty"`
	// DescriptionError: aux describe failed; capture/media still
	// stand, usage still counted, and the result is typed Failed
	// (the model never saw the screen).
	DescriptionError string `json:"description_error,omitempty"`
}

// cursorPos is a numeric cursor position: screenshots on this laptop
// never render the pointer, so this — not the image — is the
// position proof.
type cursorPos struct {
	X int `json:"x"`
	Y int `json:"y"`
}

type screenshotTool struct {
	mu       sync.Mutex
	lastCall time.Time // per-tool min-interval only; turn/hour counting is the shared budget's

	// budget is the shared computer-use budget (F-A23W2-14):
	// ground, screenshot and input charge the same per-turn and
	// per-hour counters. budgetOwner says whether this tool's
	// BeginTurn resets it (parent registry only — a child
	// registry's tools share the budget but never reset it).
	budget      *CaptureBudget
	budgetOwner bool
	// mode is the shared owner access mode (slice 213). P0-8
	// (round 216): full lifts this tool's shared-budget limits
	// (captureLimits); the sensitive-window refusal stays in
	// both modes (named exception, computeruse.go).
	mode accessmode.Mode

	// media is the MEDIA delivery policy send_to_user staging
	// validates against before promising a media_tag.
	media MediaDeps
	aux   AuxVisionDeps

	// Per-exec timeouts (M-F6 review P2-1); fields so tests can
	// shrink them. Defaults are the screenshot*Timeout consts.
	probeTimeout   time.Duration
	captureTimeout time.Duration

	// Seams, overridable in tests. Defaults run the real backends.
	execCmd      func(ctx context.Context, name string, args ...string) (string, error)
	lookPath     func(name string) (string, error)
	getenv       func(string) string
	homeDir      func() (string, error)
	now          func() time.Time
	windowTitles func(ctx context.Context) ([]string, error)
	// kwinWindows enumerates the compositor's windows with their
	// sensitive flags (M-J1): the native-Wayland leg of the
	// sensitive check, reusing ground's KWin helper (captions
	// matched inside KWin, only the pattern leaves).
	kwinWindows  func(ctx context.Context) ([]kwinWindow, error)
	activeWindow func(ctx context.Context) (string, error)
	cursor       func(ctx context.Context) (cursorPos, bool)
	screenLocked func(ctx context.Context) (locked bool, checked bool)
	// portalCapture runs the portal Screenshot exchange and
	// writes the PNG to the raw path (screenshot_portal.go).
	portalCapture func(ctx context.Context, rawPath string) error
	// removeFile deletes the raw capture on discard and after
	// crop (sensitive-capture slice 3); a seam so tests can
	// inject a cleanup failure.
	removeFile func(path string) error
	// atspiTree is the standalone AT-SPI walk (sensitive-capture
	// slice 5, contract D11): same signature as
	// groundTool.atspiTree. Only the standalone registry factory
	// wires it; constructors leave it nil, so ground-embedded and
	// input-embedded instances can never claim content
	// verification (tuple content=absent) even unmarked.
	atspiTree func(ctx context.Context) (*atspiOutput, time.Duration, error)
}

func newScreenshotTool() *screenshotTool {
	return newScreenshotToolWithBudget(NewCaptureBudget(), true)
}

// newScreenshotToolWithBudget builds a screenshot tool charging
// budget (nil becomes a fresh private budget). owner says
// whether this tool's BeginTurn resets the budget — true for the
// parent registry's tool, false for a child registry's (and for
// ground's embedded instance, whose BeginTurn is never called).
func newScreenshotToolWithBudget(budget *CaptureBudget, owner bool) *screenshotTool {
	return newScreenshotToolWithBudgetMode(budget, owner, accessmode.Default)
}

func newScreenshotToolWithBudgetMode(budget *CaptureBudget, owner bool, mode accessmode.Mode) *screenshotTool {
	if budget == nil {
		budget = NewCaptureBudget()
	}
	t := &screenshotTool{
		budget:         budget,
		budgetOwner:    owner,
		mode:           mode,
		probeTimeout:   screenshotProbeTimeout,
		captureTimeout: screenshotCaptureTimeout,
		lookPath:       helperLookPath1234,
		getenv:         os.Getenv,
		homeDir:        os.UserHomeDir,
		now:            time.Now,
	}
	t.execCmd = defaultExecCmd
	t.windowTitles = t.defaultWindowTitles
	t.kwinWindows = t.defaultKWinWindows
	t.activeWindow = t.defaultActiveWindow
	t.cursor = t.defaultCursor
	t.screenLocked = t.defaultScreenLocked
	t.portalCapture = t.defaultPortalCapture
	t.removeFile = os.Remove
	return t
}

// defaultExecCmd runs a command and returns its combined output,
// each stream capped at screenshotMaxExecOutput via the shell
// tool's cappedWriter (M-F6 review P2-1): a spewing binary is
// truncated with a marker, never buffered unboundedly. Separate
// writers per stream, so each stream gets its own cap and stdout
// is reported before stderr (cappedWriter itself is mutex-safe for
// sharing; shell_exec shares one to preserve combined ordering).
// Callers bound the runtime with
// runBounded's per-call timeout; ctx cancellation kills the
// whole process GROUP (the shell tool's guard, shell.go): bare
// CommandContext kills only the direct child, then Run blocks
// on pipe EOF until a pipe-holding grandchild exits — defeating
// the timeout and orphaning the grandchild (M-F6 re-review P2).
// WaitDelay bounds the pipe wait regardless. Cancel only fires
// while the direct child is still running, so a helper that
// forks a grandchild and exits first orphaned it — pipe-holding
// after WaitDelay, pipe-detached on a clean return (r327, same
// class Vega probe-proved in launch/ground r326). No caller
// (backend probe/capture, xdotool, loginctl, AT-SPI import
// probe) has a legitimate surviving descendant, so the group is
// killed unconditionally after Run, before any return.
func defaultExecCmd(ctx context.Context, name string, args ...string) (string, error) {
	// groundpath1234: resolve against the helper env's PATH
	// (~/.local/bin guaranteed), not the daemon PATH — a
	// user-installed backend/python3 was "not found" although
	// shell_exec finds the same bare name. Slash names keep
	// exec.LookPath semantics via lookPathInEnv1227.
	env := helperEnv1234()
	path, err := lookPathInEnv1227(name, env)
	if err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, path, args...)
	// Scrubbed env (audit P1-3/P2-5): capture backends need
	// the desktop session (DISPLAY/WAYLAND_DISPLAY/
	// XDG_RUNTIME_DIR survive scrubEnv; DBUS_SESSION_BUS_ADDRESS
	// is kept by name, r254) but never the daemon's credentials.
	// r549: discovered session vars fill what the daemon env
	// lacked (sessionenv549.go). env is that plus the
	// groundpath1234 ~/.local/bin PATH guarantee above.
	cmd.Env = env
	launchargs.Group(cmd)
	cmd.Cancel = func() error {
		if cmd.Process != nil {
			return launchargs.Signal(-cmd.Process.Pid, syscall.SIGKILL)
		}
		return nil
	}
	cmd.WaitDelay = 2 * time.Second
	var stdoutBuf, stderrBuf bytes.Buffer
	stdout := &cappedWriter{buf: &stdoutBuf, limit: screenshotMaxExecOutput}
	stderr := &cappedWriter{buf: &stderrBuf, limit: screenshotMaxExecOutput}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	err = cmd.Run()
	// r327: kill the group unconditionally (ESRCH-safe no-op when
	// empty). Error semantics unchanged: ErrWaitDelay is still
	// returned for a pipe-holding grandchild, as r326 kept.
	if cmd.Process != nil {
		_ = launchargs.Signal(-cmd.Process.Pid, syscall.SIGKILL)
	}
	stdoutStr, stdoutExceeded, _ := stdout.snapshot()
	stderrStr, stderrExceeded, _ := stderr.snapshot()
	out := stdoutStr + stderrStr
	if stdoutExceeded || stderrExceeded {
		out += "\n[output truncated]"
	}
	return out, err
}

// runBounded runs one exec under a per-call timeout, the
// input/ground pattern (context.WithTimeout per call): a hanging
// probe, capture or helper is cut off at timeout and reported as
// a timeout, so the backend chain can fall through instead of
// blocking on a broken binary (M-F6 review P2-1).
func (t *screenshotTool) runBounded(ctx context.Context, timeout time.Duration, name string, args ...string) (string, error) {
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	out, err := t.execCmd(cctx, name, args...)
	if err != nil && ctx.Err() == nil && errors.Is(cctx.Err(), context.DeadlineExceeded) {
		return out, fmt.Errorf("%s timed out after %v: %w", name, timeout, err)
	}
	return out, err
}

// truncateForError bounds backend output/error text embedded in
// an error returned to the model (M-F6 review P2-1): verbatim
// stderr from a spewing binary must not flood the context.
func truncateForError(s string) string {
	s = strings.TrimSpace(s)
	if len(s) <= screenshotMaxErrorOutput {
		return s
	}
	return s[:screenshotMaxErrorOutput] + "… [truncated]"
}

func (t *screenshotTool) Name() string { return "screenshot" }

func (t *screenshotTool) Description() string {
	return "Take a screenshot of the desktop and return it as an image the model can see (on a text-only main model the capture is instead described by the configured aux vision model and returned as text), with a JSON summary (focused window, numeric cursor position, file). Read-only on the desktop: it takes no input and changes nothing on screen. DISCLOSURE: the captured image is sent to the model provider (data leaves this machine) — this call is gated and needs approval. The pointer is NOT visible in the screenshot image on this machine — use the numeric cursor position in the JSON, never look for the pointer in the picture. Refuses when a password manager, bank/payment app, one-time-code dialog or sign-in form (password/one-time-code element, whatever the window title) is focused or visible and not proven excluded — proven minimized, or proven outside a requested region (native Wayland windows included via KWin on Plasma and on unclassifiable Wayland desktops, which fail closed if KWin cannot verify); the same check re-runs as a post-capture re-check and a hit or verification downgrade discards and deletes the capture. The summary's sensitive_check is \"ok\" only when every window was checked completely and reconciled with the screen known unlocked, else \"partial\". Never runs in unattended (cron) turns. With send_to_user:true the capture is also staged to ~/Pictures/orion-screenshots and the summary carries media_tag — put that MEDIA: line in your reply to send the screenshot to the user; if staging or MEDIA sendability fails the summary carries media_error instead and no tag is promised. Backends: the desktop's own capture route, detected per call — spectacle (KDE), grim (wlroots Wayland), the xdg-desktop-portal Screenshot interface (preferred on GNOME, where the desktop may show its own consent dialog), gnome-screenshot (GNOME fall-through), scrot (X11) — with fall-through when one cannot capture on this compositor; portal ScreenCast/PipeWire streaming is not supported yet (it needs a portal dialog click per session)."
}

func (t *screenshotTool) Definition() model.ToolDefinition {
	return model.ToolDefinition{
		Name:        t.Name(),
		Description: t.Description(),
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"display": map[string]any{"type": "string", "description": "Which display to capture: \"primary\" (default). \"all\" and a display name are not supported yet."},
				"region": map[string]any{
					"type":        "object",
					"description": "Crop rectangle in screen pixels (for a zoomed view of a small target). Must lie inside the captured screen.",
					"properties": map[string]any{
						"x":      map[string]any{"type": "integer"},
						"y":      map[string]any{"type": "integer"},
						"width":  map[string]any{"type": "integer"},
						"height": map[string]any{"type": "integer"},
					},
					"required": []string{"x", "y", "width", "height"},
				},
				"scale":        map[string]any{"type": "number", "minimum": 0.25, "maximum": 1.0, "description": "Scale factor applied to the capture (0.25–1.0, default 1.0)."},
				"format":       map[string]any{"type": "string", "enum": []string{"jpeg", "png"}, "description": "Image format: \"jpeg\" (default, smaller) or \"png\"."},
				"max_width":    map[string]any{"type": "integer", "minimum": 640, "maximum": 1920, "description": "Longest side of the returned image in pixels (default 1280, range 640–1920). The capture is scaled down to fit."},
				"send_to_user": map[string]any{"type": "boolean", "description": "Stage the capture in a MEDIA-sendable directory (~/Pictures/orion-screenshots) and return media_file + media_tag, so the screenshot itself can be sent to the user with that MEDIA: line. Default false — without it the file stays in ~/.orion/screenshots, which MEDIA can never send from."},
			},
		},
	}
}

// RiskClass declares the tool Network (F-M2R-6): it only reads the
// screen and writes Orion's own 0600 screenshot file — never user
// files, never the shell, never the network directly — but the image
// it returns is sent to the model provider, so the capture is a
// gated, disclosed action, never silently auto-approved.
func (t *screenshotTool) RiskClass() permissions.Class { return permissions.ClassNetwork }

// BeginTurn resets the per-turn capture counter (see
// TurnResetter) — but only when this tool owns the shared
// budget (F-A23W2-14): a child registry's tools share the
// budget and must never reset it mid-parent-turn. Resetting is
// idempotent, so the parent registry's ground, screenshot and
// input tools may all call it.
func (t *screenshotTool) BeginTurn() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.budgetOwner {
		t.budget.BeginTurn()
	}
}

// Execute is the text-only Tool interface method: the same capture,
// returning only the JSON summary text.
func (t *screenshotTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	res, err := t.ExecuteResult(ctx, args)
	if err != nil {
		return "", err
	}
	return res.Text, nil
}

// ExecuteResult captures the screen and returns the JSON summary
// plus the image.
func (t *screenshotTool) ExecuteResult(ctx context.Context, args json.RawMessage) (ToolResult, error) {
	return t.executeResult(ctx, args, true)
}

// captureOutcome is the typed outcome of one capture
// (sensitive-capture slice 4, contract D9): the result plus the
// files written, present on the error path too whenever a file
// was written, so the caller (ground's embedded call) can
// always name the file a denial must delete. file is the final
// capture under ~/.orion/screenshots; mediaFile the staged
// send_to_user copy under ~/Pictures/orion-screenshots.
type captureOutcome struct {
	result    ToolResult
	file      string
	mediaFile string
}

// deleteCaptureFiles deletes a capture's final+staged files
// under the D9 per-kind allowlists and returns a cleanup note
// ("" when everything named was deleted or already gone). A
// path outside its own allowlist — symlink, non-regular, or
// canonicalising outside its root — is preserved and named in
// the note; the caller's refusal stands either way. Roots
// resolve through the homeDir seam, never the process home.
func deleteCaptureFiles(homeDir func() (string, error), remove func(string) error, file, mediaFile string) string {
	if file == "" && mediaFile == "" {
		return ""
	}
	home, err := homeDir()
	if err != nil || home == "" {
		return " (cleanup failed: cannot determine the home directory to verify the capture files for deletion)"
	}
	var notes []string
	for _, item := range []struct{ path, root string }{
		{file, filepath.Join(home, ".orion", "screenshots")},
		{mediaFile, filepath.Join(home, "Pictures", "orion-screenshots")},
	} {
		if item.path == "" {
			continue
		}
		if note := deleteAllowlistedCapture(item.path, item.root, home, remove); note != "" {
			notes = append(notes, note)
		}
	}
	if len(notes) == 0 {
		return ""
	}
	return " (" + strings.Join(notes, "; ") + ")"
}

// deleteAllowlistedCapture deletes path only when it is a
// regular, non-symlink file canonicalising under a root that
// resolves to exactly canonical-home + the root's lexical path
// under home (s4 review P3 + ff198 re-review residual:
// EvalSymlinks(root) alone would make a symlinked root's — or
// a symlinked parent's, e.g. Pictures or .orion — outside
// target "inside" by construction; home itself may
// legitimately be symlinked, so it is canonicalised first).
func deleteAllowlistedCapture(path, root, home string, remove func(string) error) string {
	info, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "" // already gone: the goal state
		}
		return fmt.Sprintf("cleanup failed: could not inspect the capture %s: %v", path, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return fmt.Sprintf("cleanup: %s is not a regular file and was preserved", path)
	}
	if rinfo, rerr := os.Lstat(root); rerr != nil || rinfo.Mode()&os.ModeSymlink != 0 {
		return fmt.Sprintf("cleanup: %s is outside the deletion allowlist (deletion root %s is a symlink or cannot be inspected) and was preserved", path, root)
	}
	canon, err := filepath.EvalSymlinks(path)
	if err != nil {
		return fmt.Sprintf("cleanup failed: could not resolve the capture %s: %v", path, err)
	}
	canonRoot, err := filepath.EvalSymlinks(root)
	if err != nil || canon == canonRoot || !within(canon, canonRoot) {
		return fmt.Sprintf("cleanup: %s is outside the deletion allowlist and was preserved", path)
	}
	rel, rerr := filepath.Rel(home, root)
	canonHome, herr := filepath.EvalSymlinks(home)
	if rerr != nil || herr != nil || rel == "." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) ||
		canonRoot != filepath.Join(canonHome, rel) {
		return fmt.Sprintf("cleanup: %s is outside the deletion allowlist (deletion root %s does not resolve under the home directory) and was preserved", path, root)
	}
	if rerr := remove(path); rerr != nil && !os.IsNotExist(rerr) {
		return fmt.Sprintf("cleanup failed: could not delete the capture %s: %v", path, rerr)
	}
	return ""
}

// executeResult runs the capture and returns only the result;
// the typed outcome (executeCapture) is for ground's embedded
// call, which must name the inner file on every denial (D9).
func (t *screenshotTool) executeResult(ctx context.Context, args json.RawMessage, charge bool) (ToolResult, error) {
	out, err := t.executeCapture(ctx, args, charge)
	return out.result, err
}

// executeCapture runs the capture. charge=false skips the shared
// budget charge: ground calls this for its embedded capture
// after already charging the shared budget for the grounding —
// one grounding is one capture, not two (F-A23W2-14). Everything
// else (unattended refusal, sensitive check, backend probe,
// min-interval) still runs: the embedded call is a real capture,
// just already paid for.
//
// Budget refund (contract D15, mirroring input): a charged call
// refused (denied) BEFORE capture was attempted — sensitive/
// unavailable union denial, the D11 no-vision pre-check —
// performed no capture, so its slot is refunded exactly once on
// the way out. Post-capture discard (pixels existed, incl. the
// send_to_user staging-failure no-vision leg), locked (failed
// kind), timeout/cancel and backend failure keep the slot:
// refunding those would invite probe loops. charge=false never
// refunds — ground's own defer is the single refund for a
// grounding. The min-interval lastCall stamp is never rewound.
func (t *screenshotTool) executeCapture(ctx context.Context, args json.RawMessage, charge bool) (out captureOutcome, err error) {
	var refund func()
	captureAttempted := false
	defer func() {
		if refund == nil || captureAttempted {
			return
		}
		var te *ToolError
		if errors.As(err, &te) && te.Kind == "denied" {
			refund()
		}
	}()
	return t.executeCaptureInner(ctx, args, charge, &refund, &captureAttempted)
}

func (t *screenshotTool) executeCaptureInner(ctx context.Context, args json.RawMessage, charge bool, refund *func(), captureAttempted *bool) (captureOutcome, error) {
	invalid := func(format string, v ...any) (captureOutcome, error) {
		return captureOutcome{}, &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: fmt.Errorf(format, v...)}
	}
	denied := func(format string, v ...any) (captureOutcome, error) {
		return captureOutcome{}, &ToolError{Tool: t.Name(), Kind: "denied", Err: fmt.Errorf(format, v...)}
	}
	failed := func(format string, v ...any) (captureOutcome, error) {
		return captureOutcome{}, &ToolError{Tool: t.Name(), Kind: "execution", Err: fmt.Errorf(format, v...)}
	}

	// Computer-use is OFF in unattended turns, no exceptions
	// (plan §11.3) — refused before anything else happens.
	if UnattendedTurnFromContext(ctx) {
		return denied("computer-use is off in unattended (cron) turns: screenshot refused")
	}

	// No-vision pre-check placement is below, after the budget
	// charge (contract D11 order): a text-only main model routes
	// to the aux vision model after capture; denial only when no
	// vision route exists and no send_to_user purpose.

	var a screenshotArgs
	if len(args) > 0 {
		if err := json.Unmarshal(args, &a); err != nil {
			return invalid("arguments must be a JSON object: %v", err)
		}
	}
	display := a.Display
	if display == "" {
		display = "primary"
	}
	if display != "primary" {
		return invalid("display %q is not supported yet: only \"primary\" is implemented (multi-monitor mapping is still open)", display)
	}
	scale := 1.0
	if a.Scale != nil {
		scale = *a.Scale
	}
	if scale < 0.25 || scale > 1.0 {
		return invalid("scale must be between 0.25 and 1.0, got %v", scale)
	}
	format := a.Format
	if format == "" {
		format = "jpeg"
	}
	if format != "jpeg" && format != "png" {
		return invalid("format must be \"jpeg\" or \"png\", got %q", format)
	}
	maxWidth := screenshotDefaultWidth
	if a.MaxWidth != nil {
		maxWidth = *a.MaxWidth
	}
	if maxWidth < screenshotMinWidth || maxWidth > screenshotMaxWidth {
		return invalid("max_width must be between %d and %d, got %d", screenshotMinWidth, screenshotMaxWidth, maxWidth)
	}
	if a.Region != nil && !validRegion640(a.Region) {
		return invalid("region must have non-negative x/y, positive width/height, each at most %d, got %+v", maxRegionCoord640, *a.Region)
	}

	// Capability detection at Execute start, never cached (plan
	// §4.7-5, M-F6): resolve the session, then filter the chain
	// to installed backends (LookPath only — no process spawned
	// yet). The --version probes run lazily inside the capture
	// chain, after the rate, sensitive-window and lock gates
	// below, one backend at a time in try-order (M-F6 review
	// P2-1): a hanging or broken non-preferred binary is never
	// probed when the preferred backend captures, and a denied
	// call spawns nothing. Nothing installed is a clean error
	// naming the session, the desktop, what was tried and what
	// to install — never a stub capture.
	// r549: recover graphical-session vars the daemon env lacks
	// (systemd user manager) before classifying the session —
	// otherwise capture refuses before the portal backend is
	// tried (sessionenv549.go).
	ensureSessionEnv549(ctx, t.getenv)
	session := t.sessionKind()
	if session == "" {
		return failed("no graphical session available: neither DISPLAY nor WAYLAND_DISPLAY is set")
	}
	candidates, tried := t.installedBackends(session)
	if len(candidates) == 0 {
		res, nerr := t.noBackendError(session, tried)
		return captureOutcome{result: res}, nerr
	}

	// Rate limits (plan §4.1): min 1s between captures, max 15
	// per turn, max 120 per hour on the SHARED capture budget
	// (F-A23W2-14) — unless this is ground's embedded capture,
	// which already paid for the grounding (charge=false).
	receipt, err := t.checkRateLimitFor(ctx, charge)
	if err != nil {
		return denied("%v", err)
	}
	// D15: only a charge this call actually paid can refund;
	// the rate-limit denial above returns before this is set.
	*refund = receipt

	// Sensitive-window union BEFORE capturing anything (plan
	// §5.3; sensitive-capture slice 3, contract D6-D8): a
	// password manager / bank / OTP window focused or visible
	// refuses the capture outright. Fail closed (F-M2R-5): when
	// a required source cannot answer ("unavailable" — KWin
	// failure on Plasma, no xdotool list or active window on
	// X11), the capture does NOT proceed on an unverified
	// screen. The one exception is a capture ground already
	// verified on sources at least as strong (AT-SPI tree +
	// KWin list on Wayland, AT-SPI tree + this xdotool list on
	// X11): ground marks that context and owns pre+post
	// verification, so BOTH union legs — lock included — are
	// skipped here (D6); verifying twice would refuse a
	// verified capture on a pure-Wayland session where xdotool
	// sees nothing. Standalone, the union (title sources +
	// AT-SPI content walk + lock, slice 5) re-runs after
	// capture (below) and any hit or tuple downgrade discards;
	// a tree-less standalone capture is honestly "partial",
	// never "ok" (D8 matrix).
	var sensitiveCheck string
	var preUnion *sensitiveUnionResult
	preClass := screenshotSessionClass(session, sessionGetenv549(t.getenv))
	if label, verified := SensitiveVerifiedFromContext(ctx); verified {
		// Ground's own label, carried on the mark — never a
		// hardcoded "ok" (M-J1 fix round 2, P2-3).
		sensitiveCheck = label
	} else {
		// No-vision pre-check (D11, standalone only): blind main
		// model + no aux route + not send_to_user means nobody
		// can receive the capture, so deny before lock/walk/
		// capture instead of taking and deleting it. Precedence
		// over the lock check is intentional — it reveals only
		// model/aux config, not lock state. send_to_user
		// proceeds (a staged copy is deliverable; its staging-
		// failure leg is the D9 post-write deletion defence).
		// The embedded raw-capture path never takes this check.
		// This pre-capture denial refunds its slot (D15).
		if !rawCaptureFromContext(ctx) && mainModelBlind(ctx) &&
			!t.aux.available() && !a.SendToUser {
			return denied("%v", noVisionRouteError(ctx, "screenshot"))
		}
		// Lock check before the union (D11, matching ground): a
		// locked screen pays no AT-SPI walk. Its known/checked
		// flag is retained into the pre union's lock leg
		// (shotlock850): discarding it lost the first probe's
		// state, so known-unlocked -> unknown -> unknown
		// compared equal post-capture and a screen that locked
		// meanwhile could leak. Post leg stays unwrapped.
		locked, lockChecked := t.screenLocked(ctx)
		if locked {
			return failed("the screen is locked (or the display is off): unlock it and ask again — I will not retry on my own")
		}
		preSrc := t.unionSources(session, a.Region)
		preSrc.screenLocked = withPriorLockEvidence(t.screenLocked, locked, lockChecked)
		pre := runSensitiveUnion(ctx, preSrc)
		preUnion = &pre
		if pre.cancelled {
			return captureOutcome{}, &ToolError{Tool: t.Name(), Kind: "timeout",
				Err: fmt.Errorf("screenshot interrupted during the sensitive-window check: %w", ctx.Err())}
		}
		if pre.unavailable != "" {
			return denied("cannot determine the visible windows (%s): I will not capture blind", pre.unavailable)
		}
		if pre.category != "" {
			// The refusal names the category only — never the window
			// title, which could itself carry sensitive text.
			return denied("this screen shows a %s: I will not capture or describe it", pre.category)
		}
		// Screen locked / display off: error, no retry (plan §4.1).
		if pre.locked {
			return failed("the screen is locked (or the display is off): unlock it and ask again — I will not retry on my own")
		}
		sensitiveCheck = pre.label()
	}

	// Capture through the chain, in order, probing lazily and
	// falling through on probe, capture or decode failure
	// (M-F6): a backend that probes fine can still be unable to
	// capture on this compositor (grim needs wlr-screencopy;
	// spectacle is KDE's tool). One budget charge (above) covers
	// the whole chain — fall-through is one capture, not
	// several. Every attempt writes the same raw path, removed
	// on return and swept by pruneOld after a kill.
	dir, err := t.screenshotDir()
	if err != nil {
		return failed("cannot resolve the screenshot directory: %v", err)
	}
	if err := ensureScreenshotDir(dir); err != nil {
		return failed("cannot create the screenshot directory: %v", err)
	}
	t.pruneOld(dir)
	stamp := t.now().UTC().Format("20060102-150405")
	rawPath := filepath.Join(dir, fmt.Sprintf("capture-%s-%d.png", stamp, rand.Intn(100000)))
	defer os.Remove(rawPath)
	// D15: from here pixels may exist — no denial refunds.
	*captureAttempted = true
	backend, img, captureErr := t.captureWithChain(ctx, candidates, tried, rawPath)
	if captureErr != nil {
		// Every installed backend failed its probe: that is the
		// no-usable-backend capability error, not an execution
		// failure — same honest invalid_args as nothing installed.
		// Unlike nothing-installed (which errors before the
		// budget gate), this path has already been charged at
		// checkRateLimit and is not refunded — disclosed in
		// docs/screenshot-wayland.md (M-F6 re-review P3).
		var noUsable *noUsableBackendError
		if errors.As(captureErr, &noUsable) {
			res, nerr := t.noBackendError(session, noUsable.tried)
			return captureOutcome{result: res}, nerr
		}
		return failed("%v", captureErr)
	}

	// Post-capture union (slice 3, D7/D8): standalone captures
	// re-verify immediately after the capture returns, before
	// crop/encode/write/stage/aux and before the summary title
	// fetch. A sensitive hit, a required source failing, any
	// tuple downgrade vs pre, a mid-capture lock, or a parent
	// cancel discards the capture: the raw file is deleted
	// explicitly (not only by the deferred remove) and the
	// in-memory image is dropped unencoded. A remove failure
	// never rescues the capture — the refusal stands and the
	// error carries a cleanup note naming our own path.
	if preUnion != nil {
		post := runSensitiveUnion(ctx, t.unionSources(session, a.Region))
		discard := func(kind, format string, v ...any) (captureOutcome, error) {
			msg := fmt.Sprintf(format, v...)
			if rerr := t.removeFile(rawPath); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
				msg += fmt.Sprintf(" (cleanup failed: could not delete the raw capture %s: %v)", rawPath, rerr)
			}
			return captureOutcome{}, &ToolError{Tool: t.Name(), Kind: kind, Err: errors.New(msg)}
		}
		switch {
		case post.cancelled:
			return discard("timeout", "screenshot interrupted during the post-capture sensitive re-check: %v", ctx.Err())
		case post.category != "":
			return discard("denied", "this screen shows a %s: I will not capture or describe it", post.category)
		case post.unavailable != "":
			return discard("denied", "cannot determine the visible windows (%s) after capture: I will not keep this capture", post.unavailable)
		case post.locked:
			return discard("execution", "the screen is locked (or the display is off): unlock it and ask again — I will not retry on my own")
		case preUnion.tuple.downgradedBy(post.tuple):
			return discard("denied", "the visible windows could no longer be verified after capture: I will not keep this capture")
		}
	}

	// Session change mid-capture (shotlock850): the pre/post
	// unions verified the session resolved at Execute start; if
	// the graphical session (kind or desktop class) changed
	// during capture, those verdicts no longer describe the
	// pixels — discard before crop/encode/write/stage/aux.
	if preUnion != nil {
		nowSession := t.sessionKind()
		if nowSession != session ||
			screenshotSessionClass(nowSession, sessionGetenv549(t.getenv)) != preClass {
			msg := "the graphical session changed during capture: I will not keep this capture"
			if rerr := t.removeFile(rawPath); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
				msg += fmt.Sprintf(" (cleanup failed: could not delete the raw capture %s: %v)", rawPath, rerr)
			}
			return captureOutcome{}, &ToolError{Tool: t.Name(), Kind: "denied", Err: errors.New(msg)}
		}
	}

	// Crop, scale, encode to the requested format, shrinking
	// until the image fits the per-image cap. (Decode already
	// happened in the chain, under the raw-size and pixel caps,
	// so a garbage capture could fall through to the next
	// backend instead of dying here.)
	bounds := img.Bounds()
	if a.Region != nil {
		r := a.Region
		crop := image.Rect(r.X, r.Y, r.X+r.Width, r.Y+r.Height)
		if !crop.In(image.Rect(bounds.Min.X, bounds.Min.Y, bounds.Max.X, bounds.Max.Y)) {
			// The raw file is a full-screen capture even for a
			// region (D7 raw rule): delete it explicitly on
			// this return path too, not only via the defer.
			_ = t.removeFile(rawPath)
			return invalid("region %+v lies outside the %dx%d capture", *r, bounds.Dx(), bounds.Dy())
		}
		img = cropImage(img, crop)
		bounds = img.Bounds()
	}
	// Raw full-screen rule (D7): the raw file holds everything
	// outside a requested region, including a proven-excluded
	// form, so it is deleted explicitly once the crop (if any)
	// succeeded — before encode/write/stage/aux. The deferred
	// remove and the 1 h sweep remain kill backstops. A delete
	// failure fails the capture rather than leaving a
	// full-screen copy behind silently.
	if rerr := t.removeFile(rawPath); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
		return failed("cannot delete the raw capture %s: %v", rawPath, rerr)
	}

	// Summary title gate (D10 screenshot leg): standalone, the
	// focused title is fetched after the post union and before
	// write/stage; a sensitive title discards the capture
	// (a focused window is never proven excluded) naming the
	// category only. Under ground's verified mark the fetch
	// stays at summary build below — ground's own title gate
	// is slice 4.
	var focusedWindow string
	if preUnion != nil {
		if w, err := t.activeWindow(ctx); err == nil && w != "" {
			if TitleLooksSensitive(w) {
				return denied("this screen shows a %s: I will not capture or describe it", SensitiveTitleCategory(w))
			}
			focusedWindow = w
		}
	}
	// Effective scale: the requested scale, then capped to max_width.
	scaleW := float64(bounds.Dx()) * scale
	if scaleW > float64(maxWidth) {
		scale = scale * float64(maxWidth) / scaleW
	}
	if scale < 1.0 {
		img = scaleImage(img, scale)
		bounds = img.Bounds()
	}
	encoded, mediaType, err := encodeImage(img, format)
	if err != nil {
		return failed("cannot encode the captured image: %v", err)
	}
	// Shrink loop: lower JPEG quality, then halve the dimensions,
	// until the image fits MaxImageBytes.
	for attempt := 0; len(encoded) > MaxImageBytes && attempt < screenshotMaxScaleTries; attempt++ {
		if format == "jpeg" && attempt < 2 {
			encoded, err = encodeJPEG(img, 70-15*attempt)
			if err != nil {
				return failed("cannot encode the captured image: %v", err)
			}
			continue
		}
		img = scaleImage(img, 0.5)
		encoded, mediaType, err = encodeImage(img, format)
		if err != nil {
			return failed("cannot encode the captured image: %v", err)
		}
	}
	if len(encoded) > MaxImageBytes {
		return failed("captured image is %d bytes even after shrinking, over the %d-byte cap", len(encoded), MaxImageBytes)
	}

	// Store the final file 0600; the raw backend PNG is removed
	// by the deferred cleanup above on a clean return, and by the
	// prune sweep (1 h raw retention) on the next capture if this
	// process is killed first (F-M2R-33).
	ext := ".jpg"
	if format == "png" {
		ext = ".png"
	}
	finalPath, err := writeScreenshotFile(dir, stamp, ext, encoded)
	if err != nil {
		return failed("cannot write the screenshot file: %v", err)
	}
	// Typed outcome (D9): from here on every return carries the
	// written paths, and every post-write ERROR return deletes
	// final+staged first (summary-marshal failures, the residual
	// no-vision denial) — a capture nobody receives must not
	// linger on disk. Kept on success, aux-description failure
	// and staging failure (existing semantics).
	outcome := captureOutcome{file: finalPath}
	postWriteFailed := func(format string, v ...any) (captureOutcome, error) {
		note := deleteCaptureFiles(t.homeDir, t.removeFile, outcome.file, outcome.mediaFile)
		return outcome, &ToolError{Tool: t.Name(), Kind: "execution",
			Err: fmt.Errorf(format+note, v...)}
	}

	// Focused window + numeric cursor position (best effort: the
	// capture stands even when xdotool cannot answer).
	summary := screenshotSummary{
		Backend:              backend,
		Session:              session,
		File:                 finalPath,
		Width:                img.Bounds().Dx(),
		Height:               img.Bounds().Dy(),
		Format:               format,
		SizeBytes:            len(encoded),
		Display:              display,
		CursorVisibleInImage: false,
		SensitiveCheck:       sensitiveCheck,
	}
	if a.SendToUser {
		// A staging/sendability failure never discards a good
		// capture (M-J1 fix round 1): the summary returns with
		// media_error noted and no media_tag promised.
		mediaPath, err := t.stageForUser(encoded, ext, stamp)
		if err != nil {
			summary.MediaError = err.Error()
		} else {
			summary.MediaFile = mediaPath
			summary.MediaTag = "MEDIA:" + mediaPath
			outcome.mediaFile = mediaPath
		}
	}
	if preUnion != nil {
		// Standalone: the D10-gated title fetched above.
		summary.FocusedWindow = focusedWindow
	} else if w, err := t.activeWindow(ctx); err == nil && w != "" {
		summary.FocusedWindow = w
	}
	if cur, ok := t.cursor(ctx); ok {
		summary.Cursor = &cur
	}
	if rawCaptureFromContext(ctx) || !mainModelBlind(ctx) {
		summary.VisionRoute = "main"
		text, err := json.Marshal(summary)
		if err != nil {
			return postWriteFailed("cannot encode the screenshot summary: %v", err)
		}
		outcome.result = ToolResult{
			Text:   string(text),
			Images: []ToolImage{{Data: encoded, MIMEType: mediaType}},
		}
		return outcome, nil
	}
	// Text-only main model: describe via aux, return text only —
	// image bytes never reach the main model or history.
	if !t.aux.available() {
		if summary.MediaTag == "" {
			note := deleteCaptureFiles(t.homeDir, t.removeFile, outcome.file, outcome.mediaFile)
			return outcome, &ToolError{Tool: t.Name(), Kind: "denied",
				Err: fmt.Errorf("%v"+note, noVisionRouteError(ctx, "screenshot"))}
		}
		summary.VisionRoute = "none"
		text, err := json.Marshal(summary)
		if err != nil {
			return postWriteFailed("cannot encode the screenshot summary: %v", err)
		}
		// Failed: the user got the image but the model never saw
		// the screen — the turn must not record outcome=ok for a
		// capture the model cannot use (outcome-honesty slice 2).
		outcome.result = ToolResult{Text: string(text), Failed: true}
		return outcome, nil
	}
	summary.VisionRoute = "aux"
	desc, usage, served, derr := describeWithAux(ctx, t.aux, encoded, mediaType, screenshotDescribePrompt)
	summary.AuxProvider = served.Provider
	summary.AuxModel = served.Model
	if derr != nil {
		summary.DescriptionError = derr.Error()
		text, err := json.Marshal(summary)
		if err != nil {
			return postWriteFailed("cannot encode the screenshot summary: %v", err)
		}
		// Failed on both variants: the model never saw the screen,
		// so the turn counts a tool error. A staged media_tag (the
		// user got a copy) must not make the same aux failure count
		// differently than without send_to_user. A media_error
		// alone is not Failed when the model saw the image or its
		// description — staging is the partial leg there.
		if summary.MediaTag != "" {
			outcome.result = ToolResult{Text: string(text), Usage: usage, Failed: true}
			return outcome, nil
		}
		outcome.result = ToolResult{Text: fmt.Sprintf("Error: screenshot captured but aux vision failed to describe it: %v\n%s", derr, text), Usage: usage, Failed: true}
		return outcome, nil
	}
	summary.Description = desc
	text, err := json.Marshal(summary)
	if err != nil {
		return postWriteFailed("cannot encode the screenshot summary: %v", err)
	}
	outcome.result = ToolResult{Text: string(text), Usage: usage}
	return outcome, nil
}

// --- capture backend chain (M-F6) ---

// captureBackend is one desktop capture route. sessions lists the
// session kinds it can capture ("wayland", "x11"); binary is the
// PATH name probed/invoked (default: name — the portal backend's
// binary is gdbus); probeArgs is a harmless smoke call proving
// the binary runs (nil = LookPath only, for tools with no
// reliable --version) and probeCheck, when set, must also accept
// the probe output (the portal probe requires the Screenshot
// interface to be offered); captureArgs builds the
// non-interactive capture command writing a PNG to path, or
// customCapture runs a multi-step capture instead (the portal
// call+Response exchange); captureTimeout overrides the tool's
// per-capture bound (the portal consent dialog waits for a
// human); install is the package name in the no-backend guidance.
type captureBackend struct {
	name           string
	binary         string
	sessions       []string
	probeArgs      []string
	probeCheck     func(out string) bool
	captureArgs    func(path string) []string
	customCapture  func(t *screenshotTool, ctx context.Context, path string) error
	captureTimeout time.Duration
	install        string
}

// binaryName is the PATH binary for this backend.
func (b captureBackend) binaryName() string {
	if b.binary != "" {
		return b.binary
	}
	return b.name
}

// captureBackends is the full chain in default order. The desktop
// hint (XDG_CURRENT_DESKTOP) promotes its own routes to the front
// in orderedBackends; the rest keep this order as fall-through.
var captureBackends = []captureBackend{
	{
		name: "spectacle", sessions: []string{"wayland", "x11"},
		probeArgs:   []string{"--version"},
		captureArgs: func(p string) []string { return []string{"-b", "-n", "-o", p} },
		install:     "spectacle (KDE)",
	},
	{
		name: "grim", sessions: []string{"wayland"},
		// No probeArgs: grim has no --version; LookPath plus
		// capture fall-through is the honest check.
		captureArgs: func(p string) []string { return []string{"-t", "png", p} },
		install:     "grim (wlroots: sway/Hyprland)",
	},
	{
		name: "portal", binary: "gdbus", sessions: []string{"wayland", "x11"},
		probeArgs:  portalProbeArgs,
		probeCheck: portalProbeCheck,
		customCapture: func(t *screenshotTool, ctx context.Context, p string) error {
			return t.portalCapture(ctx, p)
		},
		captureTimeout: portalCaptureTimeout,
		install:        "xdg-desktop-portal + gdbus (portal Screenshot)",
	},
	{
		name: "gnome-screenshot", sessions: []string{"wayland", "x11"},
		probeArgs:   []string{"--version"},
		captureArgs: func(p string) []string { return []string{"-f", p} },
		install:     "gnome-screenshot (GNOME)",
	},
	{
		name: "scrot", sessions: []string{"x11"},
		probeArgs:   []string{"--version"},
		captureArgs: func(p string) []string { return []string{p} },
		install:     "scrot (X11)",
	},
}

// sessionKind resolves the graphical session from the
// environment: "wayland" when WAYLAND_DISPLAY is set (even with
// DISPLAY also set — that DISPLAY is XWayland, and X11-only tools
// must not capture its root), else "x11" when DISPLAY is set,
// else "" (no graphical session).
func (t *screenshotTool) sessionKind() string {
	// r549: discovered session vars fill unset daemon vars.
	return sessionKindFrom(sessionGetenv549(t.getenv))
}

// sessionKindFrom is sessionKind over an injected getenv, shared
// with the self_setup probe so detection mirrors the real chain.
func sessionKindFrom(getenv func(string) string) string {
	if getenv("WAYLAND_DISPLAY") != "" {
		return "wayland"
	}
	if getenv("DISPLAY") != "" {
		return "x11"
	}
	return ""
}

// orderedBackends returns the chain filtered to session, with the
// current desktop's own routes first, in preference order
// (KDE→spectacle; GNOME→portal then gnome-screenshot, because
// GNOME Shell denies the Screenshot D-Bus API gnome-screenshot
// uses and the portal is the sanctioned route; sway/Hyprland→
// grim). XDG_CURRENT_DESKTOP is a colon-separated list, matched
// case-insensitively by substring.
func (t *screenshotTool) orderedBackends(session string) []captureBackend {
	desktop := strings.ToLower(sessionGetenv549(t.getenv)("XDG_CURRENT_DESKTOP"))
	var preferred []string
	switch {
	case strings.Contains(desktop, "kde") || strings.Contains(desktop, "plasma"):
		preferred = []string{"spectacle"}
	case strings.Contains(desktop, "gnome"):
		preferred = []string{"portal", "gnome-screenshot"}
	case strings.Contains(desktop, "sway") || strings.Contains(desktop, "hyprland") || strings.Contains(desktop, "wlroots"):
		preferred = []string{"grim"}
	}
	isPreferred := func(name string) bool {
		for _, p := range preferred {
			if p == name {
				return true
			}
		}
		return false
	}
	var out []captureBackend
	for _, name := range preferred {
		for _, b := range captureBackends {
			if b.name == name && backendSupports(b, session) {
				out = append(out, b)
			}
		}
	}
	for _, b := range captureBackends {
		if !isPreferred(b.name) && backendSupports(b, session) {
			out = append(out, b)
		}
	}
	return out
}

func backendSupports(b captureBackend, session string) bool {
	for _, s := range b.sessions {
		if s == session {
			return true
		}
	}
	return false
}

// installedBackends filters the session's chain to backends
// present on PATH (LookPath only — it spawns nothing, so it is
// safe before the gates). It returns the candidates in try-order
// and a human-readable tried list of the absent ones for the
// no-backend error. Whether an installed backend actually RUNS
// is probed lazily inside captureWithChain (M-F6 review P2-1).
func (t *screenshotTool) installedBackends(session string) (candidates []captureBackend, tried []string) {
	for _, b := range t.orderedBackends(session) {
		path, err := t.lookPath(b.binaryName())
		if err != nil || path == "" {
			tried = append(tried, b.name+" (not installed)")
			continue
		}
		candidates = append(candidates, b)
	}
	return candidates, tried
}

// noUsableBackendError reports that every installed backend
// failed its lazy probe: the caller maps it to the same honest
// invalid_args no-backend error as nothing-installed, with the
// full tried list (absent + probe failures).
type noUsableBackendError struct{ tried []string }

func (e *noUsableBackendError) Error() string {
	return "no screenshot backend runs: tried " + strings.Join(e.tried, ", ")
}

// captureWithChain tries each candidate in order — probe (where
// the tool supports one), capture, bounded read, capped decode —
// until one produces a usable image. Probing is LAZY, in chain
// order (M-F6 review P2-1): a later backend is never probed when
// an earlier one captures, so a hanging/broken non-preferred
// binary cannot block a working capture, and every probe/capture
// exec runs under its own timeout with capped output. A failure
// (probe, exec, missing/empty/garbage file) falls through to the
// next backend; an oversized raw file or over-pixel-cap image is
// refused outright (not a compositor mismatch another backend
// would fix, and decoding it is the memory risk the bounds exist
// to stop). When every candidate fails at probe stage the error
// is *noUsableBackendError; otherwise the aggregated error names
// each failure with backend output truncated.
func (t *screenshotTool) captureWithChain(ctx context.Context, candidates []captureBackend, notInstalled []string, rawPath string) (backend string, img image.Image, err error) {
	var failures []string
	reachedCapture := false
	for _, b := range candidates {
		if b.probeArgs != nil {
			probeOut, probeErr := t.runBounded(ctx, t.probeTimeout, b.binaryName(), b.probeArgs...)
			if probeErr != nil {
				failures = append(failures, b.name+" (installed but does not run: "+truncateForError(probeErr.Error())+")")
				continue
			}
			if b.probeCheck != nil && !b.probeCheck(probeOut) {
				failures = append(failures, b.name+" (probe output does not offer the capture interface)")
				continue
			}
		}
		reachedCapture = true
		_ = os.Remove(rawPath) // never read a previous attempt's file
		captureTimeout := t.captureTimeout
		if b.captureTimeout > 0 {
			captureTimeout = b.captureTimeout
		}
		var out string
		var execErr error
		if b.customCapture != nil {
			cctx, cancel := context.WithTimeout(ctx, captureTimeout)
			execErr = b.customCapture(t, cctx, rawPath)
			if execErr != nil && ctx.Err() == nil && errors.Is(cctx.Err(), context.DeadlineExceeded) {
				execErr = fmt.Errorf("%s timed out after %v: %w", b.name, captureTimeout, execErr)
			}
			cancel()
		} else {
			out, execErr = t.runBounded(ctx, captureTimeout, b.binaryName(), b.captureArgs(rawPath)...)
		}
		if execErr != nil {
			if errors.Is(execErr, errScreenshotRawTooLarge) {
				return "", nil, fmt.Errorf("%s produced a raw capture too large to decode safely: %v: refusing", b.name, execErr)
			}
			failures = append(failures, fmt.Sprintf("%s failed: %s (output: %s)", b.name, truncateForError(execErr.Error()), truncateForError(out)))
			continue
		}
		data, readErr := readRawCapture(rawPath)
		if errors.Is(readErr, errScreenshotRawTooLarge) {
			return "", nil, fmt.Errorf("%s produced a raw capture too large to decode safely: %v: refusing", b.name, readErr)
		}
		if readErr != nil || len(data) == 0 {
			failures = append(failures, b.name+" produced no readable image file")
			continue
		}
		decoded, decErr := decodeCaptureImage(data)
		if errors.Is(decErr, errScreenshotDimensionsTooLarge) {
			return "", nil, fmt.Errorf("%s produced a capture too large to decode safely: %v: refusing", b.name, decErr)
		}
		if decErr != nil {
			failures = append(failures, b.name+" produced an undecodable image file: "+truncateForError(decErr.Error()))
			continue
		}
		return b.name, decoded, nil
	}
	if !reachedCapture {
		return "", nil, &noUsableBackendError{tried: append(notInstalled, failures...)}
	}
	return "", nil, fmt.Errorf("every screenshot backend failed on this %s session: %s", t.sessionKind(), strings.Join(append(notInstalled, failures...), "; "))
}

// errScreenshotRawTooLarge marks a raw capture over the
// compressed-size bound; errScreenshotDimensionsTooLarge marks
// one over the pixel cap. Both are refused outright, never
// fallen through (see captureWithChain).
var (
	errScreenshotRawTooLarge        = errors.New("raw capture over the size bound")
	errScreenshotDimensionsTooLarge = errors.New("capture dimensions over the pixel bound")
)

// readRawCapture reads the backend's raw file under the
// compressed-size bound. The Stat is a fast refusal; the read
// itself is bounded with io.LimitReader at bound+1, so a file
// that grows between Stat and read (TOCTOU) is still refused
// instead of allocated whole (M-F6 review P2-2).
func readRawCapture(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.Size() > screenshotMaxRawBytes {
		return nil, fmt.Errorf("%w: %d bytes (cap %d bytes)", errScreenshotRawTooLarge, info.Size(), screenshotMaxRawBytes)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, screenshotMaxRawBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > screenshotMaxRawBytes {
		return nil, fmt.Errorf("%w: more than %d bytes (cap %d bytes)", errScreenshotRawTooLarge, screenshotMaxRawBytes, screenshotMaxRawBytes)
	}
	return data, nil
}

// decodeCaptureImage decodes a raw capture under the pixel cap:
// DecodeConfig first, refusing dimensions whose pixel count
// would allocate unboundedly, only then image.Decode (M-F6
// review P2-2). A garbage/truncated file is a plain decode
// error, which the chain falls through on.
func decodeCaptureImage(raw []byte) (image.Image, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	if cfg.Width <= 0 || cfg.Height <= 0 {
		return nil, fmt.Errorf("invalid capture dimensions %dx%d", cfg.Width, cfg.Height)
	}
	if pixels := int64(cfg.Width) * int64(cfg.Height); pixels > screenshotMaxRawPixels {
		return nil, fmt.Errorf("%w: %dx%d is %d pixels (cap %d pixels)", errScreenshotDimensionsTooLarge, cfg.Width, cfg.Height, pixels, screenshotMaxRawPixels)
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	return img, nil
}

// noBackendError is the honest capability error when no backend
// is usable: clean invalid_args, never a faked capture. It names
// the session and desktop, what was tried, which package to
// install for this desktop, and the PipeWire/ScreenCast
// limitation (see docs/screenshot-wayland.md for the full story:
// no stock PipeWire consumer, per-session portal dialog).
func (t *screenshotTool) noBackendError(session string, tried []string) (ToolResult, error) {
	desktop := sanitiseDesktop(t.getenv("XDG_CURRENT_DESKTOP"))
	if desktop == "" {
		desktop = "unknown desktop"
	}
	var installs []string
	for _, b := range t.orderedBackends(session) {
		installs = append(installs, b.install)
	}
	return ToolResult{}, &ToolError{
		Tool: t.Name(), Kind: "invalid_args",
		Err: fmt.Errorf("no screenshot backend is available on this %s session (%s): tried %s. Install your desktop's capture tool — %s — and ask again, or call self_setup for a setup proposal to present to the owner (never ask for a sudo password). The portal ScreenCast/PipeWire streaming backend is not supported yet: the PipeWire consumer was proven by the M1 probe but is not vendored into Orion (it needs a native consumer in a zero-dependency repo), and every ScreenCast session costs a portal dialog click because grants do not persist, so routine screenshots use the desktop's own tool or the one-shot portal Screenshot interface instead (docs/screenshot-wayland.md)",
			session, desktop, strings.Join(tried, ", "), strings.Join(installs, ", ")),
	}
}

// sanitiseDesktop bounds the XDG_CURRENT_DESKTOP value echoed
// into the no-backend error: truncated, control characters
// replaced — local env, but never verbatim-unbounded into model
// context (M-F6 review P3).
func sanitiseDesktop(s string) string {
	runes := []rune(s)
	if len(runes) > 64 {
		runes = append(runes[:64], '…')
	}
	return strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return '?'
	}, string(runes))
}

// checkRateLimit enforces the min-interval (per tool instance)
// and the per-turn + per-hour limits (the SHARED capture
// budget, F-A23W2-14) and records the call. It must be called
// once per capture, after argument validation. charge=false
// skips the budget charge (ground's embedded capture — the
// grounding already paid) but still enforces the min-interval
// and records the call time.
func (t *screenshotTool) checkRateLimit(charge bool) error {
	_, err := t.checkRateLimitFor(context.Background(), charge)
	return err
}
func (t *screenshotTool) checkRateLimitFor(ctx context.Context, charge bool) (func(), error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	if !t.lastCall.IsZero() && now.Sub(t.lastCall) < screenshotMinInterval {
		return nil, fmt.Errorf("screenshot rate limit: at most one capture per second (last capture %v ago)", now.Sub(t.lastCall).Round(time.Millisecond))
	}
	var refund func()
	if charge {
		maxPerTurn, maxPerHour := captureLimits(t.mode)
		var err error
		refund, err = t.budget.ChargeFor(ctx, now, maxPerTurn, maxPerHour)
		if err != nil {
			if errors.Is(err, errCaptureBudgetTurn) {
				return nil, fmt.Errorf("screenshot rate limit: at most %d captures per turn", maxPerTurn)
			}
			return nil, fmt.Errorf("screenshot rate limit: at most %d captures per hour", maxPerHour)
		}
	}
	t.lastCall = now
	return refund, nil
}

// knownNonPlasmaDesktops are XDG_CURRENT_DESKTOP tokens for
// desktops that are definitely not KWin/Plasma: there the KWin
// helper can never answer, so Wayland captures keep the
// documented "partial" policy. Anything else — empty (stripped
// env) or unrecognised — might be Plasma and must verify via
// KWin or fail closed (M-J1 fix round 1, P2-2).
var knownNonPlasmaDesktops = []string{
	"gnome", "ubuntu", "sway", "hyprland", "wlroots", "xfce",
	"cinnamon", "mate", "lxqt", "lxde", "pantheon", "unity",
	"budgie", "cosmic", "enlightenment", "deepin", "dde", "ukui",
	"labwc", "river", "wayfire", "niri", "miracle-wm",
	"gamescope", "weston", "qtile", "dwl",
}

// desktopKind classifies XDG_CURRENT_DESKTOP (a colon-separated
// list, matched case-insensitively by substring): "plasma",
// "non-plasma" (known other desktop), or "unknown".
func desktopKind(desktop string) string {
	desktop = strings.ToLower(desktop)
	if strings.Contains(desktop, "kde") || strings.Contains(desktop, "plasma") {
		return "plasma"
	}
	for _, known := range knownNonPlasmaDesktops {
		if strings.Contains(desktop, known) {
			return "non-plasma"
		}
	}
	return "unknown"
}

// unionSources wires this tool's seams into the shared
// sensitive-capture union (sensitive_union.go, slice 3).
// Sources, unioned (M-J1 — closing the XWayland-only gap):
// xdotool titles (every window on X11, XWayland only on
// Wayland) and KWin sens flags (Plasma/unknown Wayland; the
// compositor sees native Wayland too, captions matched inside
// KWin so only the pattern leaves, F-M2R-15). Screenshot keeps
// the refusal-only xdotool hit check alongside a clean KWin
// list. The tree source (slice 5) is wired only on the
// standalone factory instance; embedded instances rank content
// absent and cap at "partial".
func (t *screenshotTool) unionSources(session string, reg *region) sensitiveUnionSources {
	src := sensitiveUnionSources{
		class:           screenshotSessionClass(session, sessionGetenv549(t.getenv)),
		kwinWindows:     t.kwinWindows,
		windowTitles:    t.windowTitles,
		activeWindow:    t.activeWindow,
		screenLocked:    t.screenLocked,
		region:          reg,
		xdotoolWhenKWin: true,
	}
	// Standalone content leg (slice 5, D11): only when the
	// factory wired the walk. A walk error or missing backend
	// is tree-absent (D8 matrix: partial, never ok); a parent
	// cancel is caught by the union's ctx check as timeout.
	// The tree is KWin-offset-corrected before the title/
	// content legs, mirroring ground, so Plasma region and
	// minimized exclusion proofs read screen-true boxes.
	if t.atspiTree != nil {
		src.tree = func(ctx context.Context) *atspiOutput {
			tree, _, _ := t.atspiTree(ctx)
			return tree
		}
		src.correctTree = func(tree *atspiOutput, kwin []kwinWindow) {
			applyWindowOffsets(tree, matchKWinWindows(tree, kwin))
		}
	}
	return src
}

// defaultKWinWindows runs ground's embedded KWin helper once
// (same installer, same argv sensitive patterns, same timeout)
// and returns the parsed window list. Any failure — including
// malformed output with no kwin_windows array — is an error;
// the caller fails closed. A partial or faked list is never
// returned.
func (t *screenshotTool) defaultKWinWindows(ctx context.Context) ([]kwinWindow, error) {
	helperPath, err := installEmbeddedHelper(t.homeDir, groundKWinHelperFile, kwinHelperSource)
	if err != nil {
		return nil, err
	}
	raw, err := runHelperProcess(ctx, "python3", append([]string{helperPath}, sensitiveWindowTitles...), groundKWinTimeout())
	if err != nil {
		return nil, fmt.Errorf("KWin helper failed: %v", err)
	}
	return parseKWinWindows(raw)
}

// screenshotDir is ~/.orion/screenshots.
func (t *screenshotTool) screenshotDir() (string, error) {
	home, err := t.homeDir()
	if err != nil || home == "" {
		return "", fmt.Errorf("cannot determine the home directory: %v", err)
	}
	return filepath.Join(home, ".orion", "screenshots"), nil
}

// ensureScreenshotDir creates the screenshots dir (0700) when
// missing and refuses a symlinked or non-directory final
// component (shotdir1335): MkdirAll alone no-ops on a planted
// ~/.orion/screenshots symlink, after which the capture backend
// writes the raw PNG — and writeScreenshotFile the finished
// screenshot — through the link outside the intended dir while
// the reported path still reads ~/.orion/screenshots/... .
// shotprune1331 guarded only the prune sweep; stageForUser
// already refuses a symlinked staging dir. Only the final
// component is Lstat'ed (Clean first, so a trailing-slash/dot
// spelling cannot make Lstat follow the link), so a symlinked
// ~/.orion ancestor (relocated data dir) stays allowed; an
// absent dir is created, checked pre+post MkdirAll like the
// saver pattern. Behaviour change: a legitimately symlinked
// screenshots dir is refused for capture too — point ~/.orion
// at the real dir instead. Residual: a dir swapped for a
// symlink after the check still redirects the backend's
// path-based write (external capture binaries take a path, so
// no fd anchoring is possible in this slice).
func ensureScreenshotDir(dir string) error {
	dir = filepath.Clean(dir)
	check := func() error {
		info, err := os.Lstat(dir)
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return fmt.Errorf("screenshot directory %q is a symlink or not a directory; refusing to capture through it", dir)
		}
		return nil
	}
	if err := check(); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	return check()
}

// writeFileExclusive writes data to a NEW file at path
// (O_CREATE|O_EXCL, perm): a pre-planted symlink or file at
// that name is refused, never followed or truncated (M-J1 fix
// round 1, P3 — os.WriteFile follows symlinks).
func writeFileExclusive(path string, data []byte, perm os.FileMode) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		_ = os.Remove(path)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return err
	}
	return nil
}

// writeScreenshotFile writes encoded under dir with a fresh
// screenshot-<stamp>-<rand><ext> name, exclusively: a name
// collision (or a pre-planted symlink at that name) retries
// with a new random suffix instead of following anything.
func writeScreenshotFile(dir, stamp, ext string, encoded []byte) (string, error) {
	var lastErr error
	for attempt := 0; attempt < 10; attempt++ {
		path := filepath.Join(dir, fmt.Sprintf("screenshot-%s-%d%s", stamp, rand.Intn(100000), ext))
		err := writeFileExclusive(path, encoded, 0600)
		if err == nil {
			return path, nil
		}
		if !os.IsExist(err) {
			return "", err
		}
		lastErr = err
	}
	return "", fmt.Errorf("cannot find a free screenshot file name in %s: %v", dir, lastErr)
}

// mediaSendable validates that a staged file at dir (already
// denylist-checked) would actually be delivered by MEDIA,
// mirroring internal/messaging validateMediaPath's policy
// steps that can refuse it: delivery enabled, the explicit
// media_allow_dirs restriction, and the per-file size cap.
// Without this, media_tag promised a delivery the gateway
// would refuse (M-J1 fix round 1, P3). Unwired policy
// (Configured false) keeps the previous behaviour.
func (t *screenshotTool) mediaSendable(home, dir string, size int) error {
	if !t.media.Configured {
		return nil
	}
	if !t.media.Enabled {
		return fmt.Errorf("MEDIA delivery is disabled in config, so the screenshot cannot be sent to the user (enable media delivery to allow it)")
	}
	if t.media.MaxBytes > 0 && int64(size) > t.media.MaxBytes {
		return fmt.Errorf("staged screenshot is %d bytes, over the configured MEDIA size cap of %d bytes, so it cannot be sent to the user", size, t.media.MaxBytes)
	}
	if allowed, explicit := t.media.mediaDirAllowed(home, dir); allowed {
		return nil
	} else if explicit {
		return fmt.Errorf("staging dir %s is outside media_allow_dirs (%s), so MEDIA would refuse the screenshot: add %s to media_allow_dirs in ~/.orion/config.json to send screenshots to the user",
			dir, strings.Join(t.media.AllowDirs, ", "), dir)
	}
	return fmt.Errorf("staging dir %s is outside the allowed directories in default access mode, so MEDIA would refuse the screenshot: full access লাগবে (orion access-mode full), or add %s to media_allow_dirs in ~/.orion/config.json to send screenshots to the user",
		dir, dir)
}

// resolveMediaAllowDir resolves one configured allowlist dir
// the way messaging does: ~ expansion, absolute, symlinks
// resolved where it exists.
func resolveMediaAllowDir(home, dir string) string {
	dir = strings.TrimSpace(dir)
	if dir == "~" {
		dir = home
	} else if strings.HasPrefix(dir, "~/") {
		dir = filepath.Join(home, dir[2:])
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return filepath.Clean(dir)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return resolved
	}
	return abs
}

// stageForUser writes the encoded capture to the MEDIA-sendable
// staging dir ~/Pictures/orion-screenshots and returns its path
// (F-A24-4 design, M-J1).
//
// Why a staging copy, not a denylist exception: the MEDIA
// denylist (tier-1 entries in default mode; /etc, /proc,
// /sys, /dev in both modes) is not opened for staging:
// opening it for screenshots would open it for
// config/credentials by the same
// path logic. Instead, only a capture that already passed the
// sensitive-window check, and only when the caller explicitly
// asked (send_to_user), is copied out — the same shape
// image_generate/text_to_speech use (resolveMediaOutputDir).
// Bounds: 0700 dir, 0600 file, size already capped at
// MaxImageBytes by the encode pipeline (re-checked here),
// staged files pruned after the 24 h screenshot retention on
// every staging. A staging dir symlinked into a denylisted tree
// is refused on the symlink-resolved path, before any write;
// a staging dir that is itself a symlink anywhere is refused
// too, so the TTL prune can never delete the user's own
// screenshot-* files outside the staging dir (fix round 1).
// Sendability (MEDIA enabled / media_allow_dirs / size cap) is
// validated before anything is written, so a returned path is
// one MEDIA will actually deliver.
func (t *screenshotTool) stageForUser(encoded []byte, ext, stamp string) (string, error) {
	if len(encoded) > MaxImageBytes {
		return "", fmt.Errorf("staged image is %d bytes, over the %d-byte cap", len(encoded), MaxImageBytes)
	}
	home, err := t.homeDir()
	if err != nil || home == "" {
		return "", fmt.Errorf("cannot determine the home directory: %v", err)
	}
	dir := filepath.Join(home, "Pictures", "orion-screenshots")
	resolved, err := resolveSymlinks(dir)
	if err != nil {
		return "", err
	}
	denied := []string{
		filepath.Join(home, ".orion"),
		filepath.Join(home, ".ssh"),
		filepath.Join(home, ".gnupg"),
		"/etc", "/proc", "/sys", "/dev",
	}
	for _, d := range denied {
		if within(resolved, d) {
			return "", fmt.Errorf("staging dir %s resolves under %s, which MEDIA can never send from (that path is never sendable)", dir, d)
		}
	}
	if info, err := os.Lstat(dir); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("staging dir %s is a symlink: refusing to stage or prune through it (remove the symlink and ask again)", dir)
	}
	if err := t.mediaSendable(home, dir, len(encoded)); err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", fmt.Errorf("cannot create the staging directory: %v", err)
	}
	// MkdirAll does not chmod a pre-existing dir: tighten a
	// 0755 staging dir to 0700 before a screen copy lands.
	if err := chmodStagingDirNoFollow(dir, 0700); err != nil {
		return "", fmt.Errorf("cannot tighten the staging directory to 0700: %v", err)
	}
	// TTL prune: staged screen copies never outlive the 24 h
	// screenshot retention.
	if entries, err := os.ReadDir(dir); err == nil {
		cutoff := t.now().Add(-screenshotRetention)
		for _, e := range entries {
			if e.IsDir() || !strings.HasPrefix(e.Name(), "screenshot-") {
				continue
			}
			if info, err := e.Info(); err == nil && info.ModTime().Before(cutoff) {
				_ = os.Remove(filepath.Join(dir, e.Name()))
			}
		}
	}
	path, err := writeScreenshotFile(dir, stamp, ext, encoded)
	if err != nil {
		return "", fmt.Errorf("cannot write the staged screenshot: %v", err)
	}
	return path, nil
}

// pruneOld deletes screenshots older than the retention window.
// Best effort: a failure to list or delete never fails a capture.
// Raw spectacle captures (capture-*.png) get the short raw
// retention (F-M2R-33): a raw file older than an hour is a
// kill/crash leftover — the deferred cleanup never ran — so it is
// swept here, on the next capture, instead of lingering for the
// full 24 h. Finished screenshot-* files keep the 24 h retention.
//
// shotprune1331: a symlinked (or non-directory) screenshots dir
// itself is refused — plain os.ReadDir followed a planted
// ~/.orion/screenshots symlink and the sweep deleted old files
// outside it. Clean first so a trailing-slash/dot spelling
// cannot make Lstat follow the link; only the final component
// is checked, so a symlinked ancestor stays allowed.
// Enumeration and removal go through an os.OpenRoot anchored
// at the parent dir (the cronchats1328/reviewroots1321 shape)
// so a dir swapped for a symlink after the Lstat check cannot
// make the sweep escape either. Entry symlinks were never an
// escape (DirEntry.Info reports the link itself and Remove
// deletes the link, not its target) and keep that behaviour.
// Behaviour change: a legitimately symlinked screenshots dir
// is no longer pruned; capture itself is unaffected.
func (t *screenshotTool) pruneOld(dir string) {
	clean := filepath.Clean(dir)
	info, err := os.Lstat(clean)
	if err != nil || !info.IsDir() {
		return
	}
	parent, base := filepath.Split(clean)
	if base == "" || base == "." || base == ".." {
		return
	}
	if parent == "" {
		parent = "."
	}
	root, err := os.OpenRoot(parent)
	if err != nil {
		return
	}
	defer root.Close()
	shots, err := root.Open(base)
	if err != nil {
		return
	}
	defer shots.Close()
	entries, err := shots.ReadDir(-1)
	if err != nil {
		return
	}
	cutoff := t.now().Add(-screenshotRetention)
	rawCutoff := t.now().Add(-screenshotRawRetention)
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		if strings.HasPrefix(e.Name(), "capture-") {
			if info.ModTime().Before(rawCutoff) {
				_ = root.Remove(filepath.Join(base, e.Name()))
			}
			continue
		}
		if info.ModTime().Before(cutoff) {
			_ = root.Remove(filepath.Join(base, e.Name()))
		}
	}
}

// --- xdotool seams (XWayland only) ---

// defaultWindowTitles lists the titles of visible windows via
// xdotool. It returns an error only when xdotool cannot enumerate
// them; a successful enumeration with no titled windows returns an
// empty (non-nil) slice.
func (t *screenshotTool) defaultWindowTitles(ctx context.Context) ([]string, error) {
	out, err := t.runBounded(ctx, screenshotExecTimeout, "xdotool", "search", "--onlyvisible", "--name", ".*", "getwindowname", "%@")
	if err != nil {
		return nil, err
	}
	titles := []string{}
	for _, line := range strings.Split(out, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			titles = append(titles, line)
		}
	}
	return titles, nil
}

// defaultActiveWindow returns the focused window's title, or ""
// when there is none / xdotool cannot answer.
func (t *screenshotTool) defaultActiveWindow(ctx context.Context) (string, error) {
	out, err := t.runBounded(ctx, screenshotExecTimeout, "xdotool", "getactivewindow", "getwindowname", "%@")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// defaultCursor returns the numeric cursor position from xdotool
// getmouselocation ("x:960 y:540 screen:0 ..."). ok is false when
// xdotool is missing or its output cannot be parsed.
func (t *screenshotTool) defaultCursor(ctx context.Context) (cursorPos, bool) {
	out, err := t.runBounded(ctx, screenshotExecTimeout, "xdotool", "getmouselocation")
	if err != nil {
		return cursorPos{}, false
	}
	var cur cursorPos
	for _, field := range strings.Fields(out) {
		kv := strings.SplitN(field, ":", 2)
		if len(kv) != 2 {
			continue
		}
		switch kv[0] {
		case "x":
			cur.X, _ = strconv.Atoi(kv[1])
		case "y":
			cur.Y, _ = strconv.Atoi(kv[1])
		}
	}
	return cur, true
}

// defaultScreenLocked reports whether the screen is locked, via
// loginctl's LockedHint for the current session. checked is false
// when the session id is unknown or loginctl cannot answer — the
// capture then proceeds, and a locked screen surfaces as a
// spectacle failure instead. A locked screen is never silently
// captured as a black image and handed to the model as content.
func (t *screenshotTool) defaultScreenLocked(ctx context.Context) (bool, bool) {
	session := t.getenv("XDG_SESSION_ID")
	if session == "" {
		return false, false
	}
	out, err := t.runBounded(ctx, screenshotExecTimeout, "loginctl", "show-session", "--value", "-p", "LockedHint", session)
	if err != nil {
		return false, false
	}
	return strings.TrimSpace(out) == "yes", true
}

// --- image helpers (pure stdlib) ---

// cropImage returns the sub-image of img inside r.
func cropImage(img image.Image, r image.Rectangle) image.Image {
	dst := image.NewRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	draw.Draw(dst, dst.Bounds(), img, r.Min, draw.Src)
	return dst
}

// scaleImage scales img by factor with nearest-neighbour sampling.
// It is deliberately simple (stdlib only — no x/image dep): for
// screenshots, a fast downscale the model reads is worth more than
// a filtered one, and the factor is only ever <= 1 here.
func scaleImage(img image.Image, factor float64) image.Image {
	b := img.Bounds()
	w := int(float64(b.Dx()) * factor)
	h := int(float64(b.Dy()) * factor)
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		sy := b.Min.Y + int(float64(y)/factor)
		if sy >= b.Max.Y {
			sy = b.Max.Y - 1
		}
		for x := 0; x < w; x++ {
			sx := b.Min.X + int(float64(x)/factor)
			if sx >= b.Max.X {
				sx = b.Max.X - 1
			}
			dst.Set(x, y, img.At(sx, sy))
		}
	}
	return dst
}

// encodeImage encodes img in format ("jpeg" default quality 85, or
// "png") and returns the bytes and media type.
func encodeImage(img image.Image, format string) ([]byte, string, error) {
	if format == "png" {
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			return nil, "", err
		}
		return buf.Bytes(), "image/png", nil
	}
	data, err := encodeJPEG(img, 85)
	if err != nil {
		return nil, "", err
	}
	return data, "image/jpeg", nil
}

// encodeJPEG encodes img as JPEG at quality.
func encodeJPEG(img image.Image, quality int) ([]byte, error) {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// chmodStagingDirNoFollow chmods the screenshot staging dir via
// a NOFOLLOW non-blocking fd (statecap29 r278): the Lstat symlink
// refusal above is re-checked on the held fd, so a swap between
// Lstat/MkdirAll and chmod cannot tighten a victim dir.
func chmodStagingDirNoFollow(dir string, perm os.FileMode) error {
	d, err := filelock.OpenFile(dir, os.O_RDONLY|filelock.NoFollow|filelock.Nonblock, 0)
	if err != nil {
		return err
	}
	defer d.Close()
	if info, err := d.Stat(); err != nil {
		return err
	} else if !info.IsDir() {
		return fmt.Errorf("tools: %q is not a directory; refusing to chmod", dir)
	}
	return d.Chmod(perm)
}
