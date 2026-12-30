// Package tools — ground (computer-use tool 2 of 5, M2).
//
// ground is the grounding tool from the M2 design
// (~/workspace/orion-verification/computer-use-m2/design/grounding-design.md,
// Irfan's idea 2026-11-15 18:18 SGT): the provider must never guess
// coordinates again. One call returns, from the same instant, (1) a
// screenshot with numbered Set-of-Mark markers and (2) the exact
// name/role/bounding-box of every interactive element on screen.
// The provider picks an element NUMBER; the future M3 mouse tool
// clicks that element's exact centre — pixel guessing is gone.
//
// Sources, in order:
//  1. AT-SPI tree via a vendored Python helper (ground_atspi.py,
//     embedded in the binary, written 0600 to ~/.orion/ at Execute
//     time, run with a timeout). Go's stdlib has no D-Bus client,
//     so this is the only path (design §9 path a). The helper
//     reads name/role/screen-extents ONLY — never text values — so
//     a password field contributes role + box and nothing else.
//  2. Vision-only fallback: when the helper is missing or fails,
//     the screenshot is still returned with an empty element list
//     and coverage "vision_only". Never faked elements.
//
// Bounds (design §2.1): the walk is depth-capped, node-capped and
// helper-timeout-bounded so a heavy app cannot hang the tool.
// Depth cap 12: the design probe walked depth <= 8 and did NOT
// reach GitHub's "Sign in" button — page content sits at depth
// 6-10, chrome at <= 4, so the button sits at depth >= 9; 12
// reaches it with headroom for one more nesting level (dialogs,
// nested frames) while the node cap (~1000) and the 5 s helper
// timeout bound the cost. The live verification must measure the
// real depth that reaches "Sign in" and adjust this cap if it is
// ever observed deeper than 12.
//
// Timing note: the tree is walked BEFORE the screenshot (the
// sensitive-window check must refuse before anything is captured),
// so the tree is NOT the same instant as the image. The old
// comment claimed "~0.4 s apart" — that was measured on a
// 140-node tree (0.38 s); on a real 942-node tree the walk alone
// takes ~5.4 s (D-Bus round-trip bound), so the markers come
// from a tree up to ~6 s old. The summary now reports the real
// numbers (tree_walk_ms, tree_age_ms) instead of the stale
// claim, and a post-capture KWin re-check refuses the grounding
// when a window moved between the walk and the capture —
// in-page movement (scrolling, typing) is still invisible to
// that check, and the reported ages are the honest bound on it.
//
// Safety (design §4.3, enforced in code):
//   - interactive roles only (default set below); degenerate
//     boxes (w<=1 || h<=1 || x<0 || y<0) excluded;
//   - password fields: role + box only, value/text never read,
//     never in results or logs (the helper cannot read values);
//   - data minimisation (F-M2R-17): element names are capped at
//     60 runes, correction entries carry the app (never a window
//     title), snapshots bind windows by app + box (never a
//     title), and the KWin helper never prints a title — the
//     output carries only what a click needs (id, role, short
//     name, box, centre) plus the focused window and the
//     correction;
//   - sensitive-window refusal BEFORE grounding, using the AT-SPI
//     window titles (which see native Wayland windows xdotool
//     cannot) plus the KWin sensitive flag (which sees the Qt
//     windows the tree cannot) on Wayland, and the xdotool
//     window titles (which see every X11 window, Qt included)
//     on X11; with no source available the grounding is
//     refused, never captured blind (F-M2R-4/5). On Wayland
//     where the desktop is Plasma or unclassifiable (stripped
//     env may be Plasma) KWin enumeration is REQUIRED and its
//     failure refuses — the same matrix screenshot enforces
//     (M-J1 fix round 2, P2-3); only a known non-Plasma desktop
//     proceeds without KWin, labelled sensitive_check
//     "partial", never "ok" — and even there (fix round 4) the
//     xdotool XWayland titles are unioned for refusal whenever
//     DISPLAY is set and KWin has not verified, because
//     screenshot refuses on them: a sensitive XWayland window
//     the tree cannot see refuses the grounding, while a clean
//     xdotool list is refusal-only and never upgrades the
//     partial label. On X11 (fix round 3) "ok" needs
//     xdotool AND the tree; an xdotool failure with a clean
//     tree proceeds partial, with no tree it refuses;
//   - empty name -> the role is the name, never a guessed name.
//   - read-only, RiskClass Network (the image leaves the machine
//     to the model provider — F-M2R-6); refused in unattended turns.
//
// Stale-refusal (§5): every grounding registers its snapshot_id +
// element list in the package-level snapshot registry
// (groundSnapshots, max 3 retained — the same last-3 retention as
// M1's screenshot history eviction, so an evicted snapshot's
// elements are no longer clickable). ValidateGroundSnapshot,
// used by the M3 mouse tool, refuses when the snapshot is
// >60 s old, superseded by a newer grounding, evicted, or the
// element id is not in that snapshot. Ground itself never clicks.
// The registry also binds each element to its window's geometry
// at ground time (F-M2R-8): CheckGroundSnapshotGeometry refuses
// the click when that window has moved or resized since.
//
// Markers: Go stdlib image/draw only — no new deps. The stdlib
// has no text rendering, so a tiny 5x7 bitmap digit font is
// embedded below and each marker is a small readable number badge
// drawn at the element's centre, clamped inside the element's box
// when the box is big enough to hold it.
//
// Rate limits: the M1 screenshot discipline (min 1 s between
// captures, max 15 per turn, max 120 per hour), enforced here on
// ground calls — but the per-turn/hour counting is SHARED with
// the screenshot and input tools through one CaptureBudget
// (F-A23W2-14 / F-M2R-16): a ground call charges the shared
// budget once, and the inner screenshot capture it takes is
// already paid for, so it does not charge again. One grounding
// is one capture, not two, and the combined worst case per turn
// is 15 computer-use calls across ground + screenshot + input
// (parent and children together), not 30 captures + 15 inputs.
// The shared budget also fixes F-M2R-1 as a side effect: the
// embedded screenshot's own counter used to never reset (its
// BeginTurn was never called — it is not a registry tool), so
// ground died permanently after 15 groundings; the shared
// budget resets with ground's BeginTurn.
package tools

import (
	"bytes"
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/irfan/orion/internal/launchargs"
	"image"
	"image/color"
	"image/draw"
	_ "image/jpeg" // registers the JPEG decoder for image.Decode below
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/irfan/orion/internal/accessmode"
	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
)

//go:embed ground_atspi.py
var atspiHelperSource string

//go:embed ground_kwin.py
var kwinHelperSource string

func init() {
	RegisterFactory("ground", func(deps ToolDeps) (Tool, error) {
		t := newGroundToolWithBudgetMode(deps.CaptureBudget, deps.CaptureBudgetOwner, deps.AccessMode)
		t.aux = deps.AuxVision
		return t, nil
	})
}

// Grounding bounds (design §2.1 — see the package comment for the
// depth-cap rationale).
//
// groundMaxNodes is the TOTAL node budget for one walk — and,
// since F-A23-W4-1 / F-M2R-12, the helper splits it into
// per-window shares (focused window double, the rest single,
// shares summing to exactly this number) instead of spending it
// in desktop order. The old global spend let plasmashell+KRunner
// (~839 nodes live) eat the whole 1,000 before a second window
// was ever walked, so that window's content was structurally
// invisible; the split guarantees every window is visited, and
// any window cut short by its share is disclosed (truncated).
const (
	groundMaxDepth = 12
	groundMaxNodes = 1000
	// Helper timeout: the walk is D-Bus round-trip bound (~5 ms per
	// node), and the SHOWING query (one extra call per boxed node,
	// for the hidden-popup filter) pushed the measured walk on a
	// 942-node tree from 4.83 s to 5.44 s — past the old 5 s bound,
	// which silently killed the helper and degraded the tool to
	// vision_only (live 2026-11-15 20:31). 10 s keeps a bound
	// against a hung walk while leaving headroom for heavier pages.
	groundHelperTimeout = 10 * time.Second
	// groundHelperMaxOutput caps helper stdout (r321b): legit
	// output is bounded by construction (1000 nodes, names
	// capped 256 chars, titles 200 — well under 1 MiB; KWin/
	// portal JSON is a window list), so 4 MiB is generous.
	// Oversized output is refused whole, never parsed as a
	// prefix; callers degrade honestly (vision_only, or
	// KWin-unverified fail-closed where required).
	groundHelperMaxOutput = 4 << 20
	// Ground time budget: 30 s (raised from the 3 s design target
	// 2026-11-15, then from 10 s 2026-12-14). Measured floor
	// ~8.1 s: AT-SPI walk 5.44 s (D-Bus round-trip bound,
	// ~5.8 ms/node on a 942-node tree), spectacle ~1.0 s, probe
	// 0.36 s, KWin query ~0.1-0.5 s — a 10 s budget left under
	// 2 s for capture, so ground failed "time budget exceeded
	// during capture" in the owner turn even before the portal
	// backend, whose consent dialog waits for a human click on
	// top of the capture itself. Depth caps cannot help — the
	// tree is wide, not deep. The budget is ENFORCED
	// (F-M2R-10): ExecuteResult runs under one context deadline
	// for the whole grounding (probe + walk + KWin + capture),
	// so the worst case is the budget, not the sum of the
	// sequential per-step timeouts. The enforced bounds inside
	// it are groundHelperTimeout (10 s), the KWin helper
	// timeout (half the budget), the per-backend capture
	// timeouts, and the agent's 120 s step timeout. Grounding
	// is a deliberate once-per-decision action, not a hot path.
	groundDefaultMaxElements = 30
	groundMaxMaxElements     = 200
	groundSnapshotTTL        = 60 * time.Second
	// groundSnapshotTTLFull is the full-mode grounding TTL
	// (P0-8, round 216): 10 min, so a multi-step full-mode turn
	// is not forced to re-ground (burning the lifted budget)
	// between grounding and click. Snapshot clicks still
	// re-validate element identity and window geometry against
	// a fresh tree right before acting; supersession and chat
	// binding are unchanged in both modes.
	groundSnapshotTTLFull = 10 * time.Minute
	groundMaxSnapshots    = 3 // mirrors M1's last-3 image eviction
	// groundSummaryMaxBytes caps the rendered snapshot JSON
	// (token P5: snapshots are resent on every later step; a
	// 60-element default measured ~5.7 KB live, max_elements=200
	// ~28 KB at ~140 bytes/element). The 30-element default does
	// the typical cut (~4.3 KB); this byte cap is the worst-case
	// backstop for explicit max_elements and long names. The aux
	// description has its own cap (auxDescriptionMaxChars) and is
	// excluded here; 512 bytes of the budget are reserved for
	// summary fields set after the element list is built
	// (focused window, vision route).
	groundSummaryMaxBytes = 6144
	groundHelperFile      = "ground-atspi-helper.py"
	groundKWinHelperFile  = "ground-kwin-helper.py"
)

// groundTimeBudget is the enforced whole-grounding deadline
// (F-M2R-10). It is a var, not a const, so tests can shrink it to
// prove the deadline fires (see TestGroundTimeBudget).
var groundTimeBudget = 30 * time.Second

// groundKWinTimeout bounds one KWin helper run: half the ground
// time budget, so a KWin failure (no KWin, no journal, hung
// script) can never eat the whole budget — the grounding degrades
// to uncorrected instead. The query itself measured ~0.1 s
// (10/10 trials). Computed from the budget, not a const, so a
// test-shrunk budget shrinks it too.
func groundKWinTimeout() time.Duration { return groundTimeBudget / 2 }

// groundSnapshotTTLFor is the single place access mode becomes a
// grounding TTL (P0-8): full gets groundSnapshotTTLFull, every
// other mode (zero/default/bogus, fail closed) the historical
// 60 s. The registry takes the TTL as a parameter because it is
// process-wide and has no mode of its own; the input tool, which
// holds the mode, passes it through the *Mode wrappers below.
func groundSnapshotTTLFor(mode accessmode.Mode) time.Duration {
	if mode.Full() {
		return groundSnapshotTTLFull
	}
	return groundSnapshotTTL
}

// Ground rate limits (M1 screenshot discipline, plan §4.1).
// The per-turn/hour numbers alias the shared capture budget's
// default-mode numbers (F-A23W2-14; full lifts via
// captureLimits, P0-8): one limit across ground + screenshot +
// input, not one per tool. The min interval stays per tool
// instance in both modes.
const (
	groundMinInterval = time.Second
	groundMaxPerTurn  = captureMaxPerTurn
	groundMaxPerHour  = captureMaxPerHour
	// groundMaxNameRunes caps element names in the output
	// (F-M2R-17 data minimisation): the model needs a label to
	// tell elements apart, not a full document title or message
	// subject — accessible names can carry content. Names over
	// the cap are cut to 59 runes + "…". The AT-SPI helper caps
	// at 256 chars in-process (contract D5.4, so credential
	// markers past char 60 are seen); the summary cap here is
	// runes and is what leaves the process.
	groundMaxNameRunes = 60
)

// capElementName applies the summary name cap (59 runes + "…"
// over groundMaxNameRunes). Shared by the filter and input's
// role+name comparisons, which must normalise fresh raw names
// through the same cap snapshot names went through (D5.4).
func capElementName(name string) string {
	if runes := []rune(name); len(runes) > groundMaxNameRunes {
		return string(runes[:groundMaxNameRunes-1]) + "…"
	}
	return name
}

// defaultInteractiveRoles is the default `roles` filter: roles a
// user can act on. Headings, frames, panels and document text are
// not clickable, so they never appear — the provider must never be
// offered a target it cannot use.
//
// "button" is the HTML button role: Firefox reports every web
// button (Sign in, Continue with Google, ...) as "button", NOT
// "push button" — the M2 live verification found zero "push
// button" nodes in a 939-node tree, so without "button" the
// page's primary action was missing (F1). "toggle button" and
// "push button menu" are button variants found in the same tree;
// "radio button" is the check-box sibling (same selection-control
// class). "page tab", "list item", "canvas" and "menu" are NOT
// here: tabs are a separate switching affordance, and list
// items / canvases / menus are containers or non-button surfaces
// whose nodes would add noise.
//
// "text" is in the set deliberately (F-M2R-20): Firefox reports
// multi-line text inputs (<textarea>, contenteditable) with role
// "text", not "entry" — without it those inputs are
// ungroundable. The cost is real: static text runs report as
// "text" too, so on a text-heavy page the role can flood the
// max_elements cap in tree order ahead of the buttons below it.
// That flood is bounded, not prevented: the cap and tree order
// are the only mitigation, and no dense text-heavy page has been
// grounded live yet — that live check is still outstanding (needs
// the laptop). If it floods, the fix is to split the role (keep
// editable "text", drop static runs) or to rank actionable roles
// first, not to drop "text" outright: dropping it would lose
// every textarea.
var defaultInteractiveRoles = []string{
	"push button", "button", "link", "entry", "text", "password text",
	"check box", "radio button", "toggle button", "push button menu",
	"combo box", "menu item",
}

// groundArgs is the tool's JSON arguments.
type groundArgs struct {
	Region      *region  `json:"region"`       // zoom crop in screen px, optional
	MaxElements *int     `json:"max_elements"` // default 30, range 1-200
	Roles       []string `json:"roles"`        // default: interactive roles only
}

// groundSummary is the JSON text returned with the marked image.
type groundSummary struct {
	SnapshotID    string                `json:"snapshot_id"`
	TakenAt       string                `json:"taken_at"`
	Screen        groundScreen          `json:"screen"`
	Region        *region               `json:"region,omitempty"`
	FocusedWindow *groundWindowRef      `json:"focused_window,omitempty"`
	Elements      []groundElement       `json:"elements"`
	Coverage      string                `json:"coverage"` // grounded | vision_only
	WalkedNodes   int                   `json:"walked_nodes,omitempty"`
	Truncated     bool                  `json:"truncated,omitempty"`
	Windows       []groundWindowSummary `json:"windows,omitempty"`
	Correction    *groundCorrection     `json:"correction,omitempty"`
	// TreeWalkMs is how long the AT-SPI probe + walk took, and
	// TreeAgeMs how long from the end of that walk to the
	// capture (F-M2R-11): the markers are that old, never the
	// "~0.4 s" the old comment claimed. GeometryVerified is
	// true only when the post-capture KWin re-check ran and the
	// window geometries still matched — false when KWin was
	// unavailable for either check.
	TreeWalkMs       int64 `json:"tree_walk_ms,omitempty"`
	TreeAgeMs        int64 `json:"tree_age_ms,omitempty"`
	GeometryVerified bool  `json:"geometry_verified,omitempty"`
	// ShowingUnknown (F-M2R-21) counts listed elements whose
	// SHOWING state was never verified — the helper's state query
	// failed, so the hidden-element filter kept them on a missing
	// signal. Zero means every element was verified showing.
	ShowingUnknown int `json:"showing_unknown,omitempty"`
	// TotalMatched (F-M2R-25): how many elements passed every
	// filter. Without it the provider cannot tell a complete
	// list from a truncated one on a dense page; Truncated
	// above says whether the max_elements cap cut the list.
	TotalMatched int `json:"total_matched,omitempty"`
	// ScreenshotError (F-M2R-29): set on a tree-only partial
	// result, when the screenshot failed but the tree survived.
	// The summary then carries elements with no image; the error
	// text says why, so the provider never mistakes a partial
	// grounding for a complete one.
	ScreenshotError string `json:"screenshot_error,omitempty"`
	// SensitiveCheck is the honest sensitive-window label
	// (M-J1 fix rounds 2-3, P2-3): "ok" only when an
	// every-window source (KWin on Wayland, xdotool on X11)
	// AND the AT-SPI tree both verified no sensitive window;
	// "partial" when that source was skipped/failed where not
	// required (known non-Plasma, xdotool failure) or the tree
	// is missing. Where verification is required and fails the
	// grounding is refused outright, so no summary ever
	// carries "unavailable" — the refusal is the label.
	SensitiveCheck string `json:"sensitive_check"`
	// VisionRoute/Description: see screenshotSummary. "aux"
	// means the annotated image was described by the aux vision
	// model and no image is returned; "none" means text elements
	// only (no vision route); "main" means the image is returned.
	// VisionRouteDetail refines "none" without breaking parsers
	// of vision_route: "capture-failed-aux-unreached" (a route
	// exists, named in AuxProvider/AuxModel, but the capture
	// failed so no image reached it) vs "no-aux-configured".
	VisionRoute       string `json:"vision_route,omitempty"`
	VisionRouteDetail string `json:"vision_route_detail,omitempty"`
	AuxProvider       string `json:"aux_provider,omitempty"`
	AuxModel          string `json:"aux_model,omitempty"`
	Description       string `json:"description,omitempty"`
	DescriptionError  string `json:"description_error,omitempty"`
}

// groundWindowSummary is one window's share of a grounding
// (F-A23-W4-1 / F-M2R-12): how many of its nodes the walk
// reached, how many of its elements made the list, and whether
// its walk was cut short by its node budget. A window with
// Elements 0 and Truncated true is the disclosure the audit
// asked for — the provider can see the window exists but its
// content was not reached, and re-ground with a region zoom on
// it, instead of assuming the desktop has only one window.
type groundWindowSummary struct {
	Title       string `json:"title"`
	App         string `json:"app"`
	Elements    int    `json:"elements"`
	WalkedNodes int    `json:"walked_nodes"`
	Truncated   bool   `json:"truncated,omitempty"`
}

// groundCorrection records the KWin-measured per-window
// coordinate correction applied to this grounding (F2): each
// entry is a window whose AT-SPI coordinates were shifted by
// (DX, DY) to match the compositor's true geometry.
//
// Status is tri-state (F-M2R-19) so the model can tell the three
// indistinguishable-looking cases apart: "ok" means KWin ran and
// matched at least one window (Windows lists the non-zero shifts;
// an all-zero match still reports ok with an empty list — the
// coordinates were verified, not merely unshifted); "no_match"
// means KWin ran but no window matched uniquely (wrong title,
// class, size, or an ambiguous duplicate), so the elements are
// raw AT-SPI coordinates; "unavailable" means the KWin helper
// itself failed (no KWin, no journal, timeout), so no
// verification happened at all. The field is present whenever
// there is a tree; it is absent only with no tree at all
// (coverage vision_only), where no KWin attempt was made.
type groundCorrection struct {
	Source  string              `json:"source"` // always "kwin"
	Status  string              `json:"status"` // ok | no_match | unavailable
	Windows []groundWindowShift `json:"windows"`
}

type groundWindowShift struct {
	App string `json:"app"`
	DX  int    `json:"dx"`
	DY  int    `json:"dy"`
	// win is the AT-SPI window index this shift belongs to
	// (never marshaled): the D10 summary gate drops the entry
	// for a proven-excluded sensitive window by index, not by
	// app-name matching.
	win int
}

// groundScreen is the grounded view: the returned image's
// dimensions. With no region that is the full screen (the capture
// is taken at full resolution, max_width 1920, scale 1.0, so image
// pixels ARE screen pixels); with a region it is the cropped view
// and centre_norm is relative to that view. Scale is the ratio of
// returned-image pixels to view pixels — 1 unless the image had
// to be shrunk under the 2 MiB cap.
type groundScreen struct {
	Width  int     `json:"width"`
	Height int     `json:"height"`
	Scale  float64 `json:"scale"`
}

type groundWindowRef struct {
	Title string `json:"title"`
	App   string `json:"app"`
}

// groundElement is one grounded element. Box is absolute screen
// pixels (for verification); centre is absolute screen pixels;
// centre_norm is 0-1000 relative to the returned image (the
// grounded view) — the canonical coordinate the M3 mouse tool
// maps back through the snapshot. There is deliberately NO value
// field: a password field's value must never appear here.
type groundElement struct {
	ID         int         `json:"id"`
	Role       string      `json:"role"`
	Name       string      `json:"name"`
	Box        groundBox   `json:"box"`
	Centre     groundPoint `json:"centre"`
	CentreNorm groundPoint `json:"centre_norm"`
}

type groundBox struct {
	X int `json:"x"`
	Y int `json:"y"`
	W int `json:"w"`
	H int `json:"h"`
}

type groundPoint struct {
	X int `json:"x"`
	Y int `json:"y"`
}

// --- AT-SPI helper output ---

type atspiOutput struct {
	Windows       []atspiWindow   `json:"windows"`
	Elements      []atspiElement  `json:"elements"`
	FocusedWindow *atspiWindowRef `json:"focused_window"`
	WalkedNodes   int             `json:"walked_nodes"`
	// Truncated is true when any window's walk hit its
	// per-window node budget (F-A23-W4-1 / F-M2R-12): the
	// element list is partial and the summary must say so.
	Truncated bool `json:"truncated,omitempty"`
	// ShowingUnknown counts elements whose SHOWING state query
	// failed in the helper (F-M2R-21): the state filter then
	// silently disables for those elements (nil → keep), so the
	// summary must say how many elements were kept on a missing
	// signal instead of a verified one.
	ShowingUnknown int `json:"showing_unknown,omitempty"`
	// Completeness signals (sensitive-capture slice 2, contract
	// D5): presence-required pointer fields — absent means the
	// helper did not report completeness, so the content check
	// is present-incomplete and the label caps at "partial",
	// never silently complete. Production cannot skew (the
	// helper is embedded and rewritten when it differs); only
	// canned/old output can omit them.
	WalkIncomplete             *int                  `json:"walk_incomplete"`
	DepthPruned                *int                  `json:"depth_pruned"`
	NoExtents                  *int                  `json:"no_extents"`
	NoExtentsSensitive         *[]noExtentsSensitive `json:"no_extents_sensitive"`
	NoExtentsTruncatedEditable *int                  `json:"no_extents_truncated_editable"`
}

// noExtentsSensitive is one credential node the helper could
// classify (role/name/SHOWING read) but not place (no extents):
// category + window index + showing only, never a name
// (F-M2R-15). Win nil / Showing nil are the unknown signals.
type noExtentsSensitive struct {
	Category string `json:"category"`
	Win      *int   `json:"win"`
	Showing  *bool  `json:"showing,omitempty"`
}

type atspiWindow struct {
	Title   string `json:"title"`
	App     string `json:"app"`
	Role    string `json:"role"`
	Focused bool   `json:"focused"`
	X       int    `json:"x"`
	Y       int    `json:"y"`
	W       int    `json:"w"`
	H       int    `json:"h"`
	// Walked is the nodes the helper walked in this window;
	// Truncated is true when the window's own node budget ran
	// out before its subtree was fully walked.
	Walked    int  `json:"nodes,omitempty"`
	Truncated bool `json:"truncated,omitempty"`
}

type atspiWindowRef struct {
	Title string `json:"title"`
	App   string `json:"app"`
}

type atspiElement struct {
	Role string `json:"role"`
	Name string `json:"name"`
	X    int    `json:"x"`
	Y    int    `json:"y"`
	W    int    `json:"w"`
	H    int    `json:"h"`
	// Win is the index of this element's window in
	// atspiOutput.Windows (set by the helper). Nil means the
	// helper did not tag it (older output): the element is left
	// uncorrected — a missing signal never guesses a window.
	Win *int `json:"win,omitempty"`
	// Showing is the AT-SPI SHOWING state reported by the helper.
	// Nil means the helper did not report it (state query failed):
	// the element is kept — a missing signal never drops an
	// element. False means hidden: the element stays in the tree
	// (closed popups keep their nodes) but is not on screen.
	Showing *bool `json:"showing,omitempty"`
	// NameTruncated is true when the helper cut the name at its
	// 256-char cap (contract D5.4): a truncated editable name
	// with no one-time-code marker in the kept prefix is an
	// unchecked editable — content present-incomplete.
	NameTruncated bool `json:"name_truncated,omitempty"`
	// Focused is the AT-SPI FOCUSED state reported by the helper
	// (F-A23W2-9 follow-up): the element that holds keyboard
	// focus, read by the post-click element re-check. Nil means
	// the helper did not report it (state query failed): the
	// element is never treated as focused — a missing signal
	// never demotes a click. False means known-not-focused.
	// The window frame itself also reports focused when its
	// window is active; readers skip role "frame" (that flag
	// duplicates the KWin window signal).
	Focused *bool `json:"focused,omitempty"`
}

// --- KWin helper output ---

// kwinWindow is one window's true screen geometry from the KWin
// compositor (frameGeometry is the outer frame; clientGeometry
// the content area — identical for Wayland apps without
// decorations). Class is the app class (e.g. "firefox-esr").
// There is deliberately NO caption/title field (F-M2R-15): the
// helper's output passes through the systemd journal, and titles
// can carry sensitive text — so the helper never prints them.
// Sens is the sensitive pattern the KWin script itself matched
// against the window's caption ("" when none matched): the
// sensitive check runs inside KWin, where the title is visible,
// and only the matched pattern leaves it.
type kwinWindow struct {
	Class     string `json:"cls"`
	Active    bool   `json:"active"`
	Minimized bool   `json:"minimized"`
	FG        [4]int `json:"fg"` // [x, y, w, h] frame geometry
	CG        [4]int `json:"cg"` // [x, y, w, h] client geometry
	Sens      string `json:"sens,omitempty"`
}

type kwinOutput struct {
	Windows []kwinWindow `json:"kwin_windows"`
}

// parseKWinWindows parses the KWin helper's output document.
// A genuine empty desktop is {"kwin_windows":[]} — a non-nil
// empty list. Anything without that array ({}, a null value, a
// wrong key, garbage) is an ERROR, never an empty list: the
// zero-value unmarshal used to report Windows=nil, err=nil, so
// screenshot's sensitive check claimed "ok" on a screen nothing
// had verified (M-J1 fix round 1, P2-1). Shared by ground and
// screenshot so the contract cannot drift.
func parseKWinWindows(raw []byte) ([]kwinWindow, error) {
	if len(raw) == 0 {
		return nil, fmt.Errorf("KWin helper produced no output")
	}
	var out kwinOutput
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("KWin helper output does not parse: %v", err)
	}
	if out.Windows == nil {
		return nil, fmt.Errorf("KWin helper output has no kwin_windows list")
	}
	return out.Windows, nil
}

// matchKWinWindows matches KWin's true geometries to the AT-SPI
// windows and returns the per-window coordinate shift (KWin
// geometry minus AT-SPI box) for each matched window, keyed by the
// AT-SPI window index. A window matches when exactly one VISIBLE
// KWin window has a compatible app class and the same size; the
// shift is then a pure translation (the app reports window-relative
// coordinates — Firefox's window at (0,0) while KWin places it
// at (0,29)). Anything ambiguous or unmatched gets no shift: an
// uncorrected element is never worse than a wrongly-shifted one.
//
// The size match tries the frame geometry first, then the client
// geometry (F-M2R-9: CG was collected but never used). A decorated
// window's frame is bigger than the area AT-SPI reports, so the
// FG size never matches — but the client area does, and the
// offset then comes from the client origin. The offset is taken
// from whichever geometry matched.
//
// Titles are deliberately NOT used for matching (F-M2R-15): the
// KWin helper no longer reports them, so two same-app, same-size
// windows are ambiguous and stay uncorrected rather than guessed.
// A minimized duplicate never vetoes the visible window's
// correction (F-M2R-22): only visible candidates count, and two
// visible candidates are still ambiguous.
//
// Matching is deliberately tolerant where the two sides disagree
// on spelling (F-M2R-22), and strict where a wrong match would
// shift coordinates: classes compare per word ("Mozilla Firefox" vs
// "firefox").
//
// The focused/active flags are deliberately NOT used for
// matching: AT-SPI reported focused=false for the active Firefox
// window (live 2026-11-15), so they are unreliable here.
func matchKWinWindows(tree *atspiOutput, kwin []kwinWindow) map[int][2]int {
	offsets := map[int][2]int{}
	if tree == nil {
		return offsets
	}
	for i, w := range tree.Windows {
		visible := matchKWinVisible(w, kwin)
		if len(visible) != 1 {
			continue
		}
		offsets[i] = visible[0].shift
	}
	return offsets
}

// kwinCandidate is one KWin window matching an AT-SPI window on
// class and size, with the shift from whichever geometry matched
// (FG first, then CG — F-M2R-9). It carries the KWin window
// itself so callers can apply the Minimized flag.
type kwinCandidate struct {
	kw    kwinWindow
	shift [2]int
}

// matchKWinCandidates returns every KWin window matching one
// AT-SPI window on class and size — before any visibility or
// uniqueness decision. Shared by matchKWinWindows and
// kwinMinimizedWindowIndexes so the two never drift apart on
// what "matches" means. Titles are deliberately NOT used
// (F-M2R-15): the KWin helper reports none.
func matchKWinCandidates(w atspiWindow, kwin []kwinWindow) []kwinCandidate {
	var matches []kwinCandidate
	for _, i := range matchKWinCandidateIndexes(w, kwin) {
		kw := kwin[i]
		if w.W == kw.FG[2] && w.H == kw.FG[3] {
			matches = append(matches, kwinCandidate{kw, [2]int{kw.FG[0] - w.X, kw.FG[1] - w.Y}})
		} else {
			matches = append(matches, kwinCandidate{kw, [2]int{kw.CG[0] - w.X, kw.CG[1] - w.Y}})
		}
	}
	return matches
}

// matchKWinCandidateIndexes is matchKWinCandidates by KWin list
// index: reconciliation (contract D4) needs the bijection, not
// just candidate values, so two identical KWin records stay two
// distinct claims.
func matchKWinCandidateIndexes(w atspiWindow, kwin []kwinWindow) []int {
	var indexes []int
	for i, kw := range kwin {
		if !kwinClassCompatible(w.App, kw.Class) {
			continue
		}
		if (w.W == kw.FG[2] && w.H == kw.FG[3]) ||
			(w.W == kw.CG[2] && w.H == kw.CG[3]) {
			indexes = append(indexes, i)
		}
	}
	return indexes
}

// matchKWinVisible returns the VISIBLE candidates for one AT-SPI
// window: a minimized duplicate never vetoes the visible
// window's correction, and an all-minimized set yields none.
func matchKWinVisible(w atspiWindow, kwin []kwinWindow) []kwinCandidate {
	var visible []kwinCandidate
	for _, m := range matchKWinCandidates(w, kwin) {
		if !m.kw.Minimized {
			visible = append(visible, m)
		}
	}
	return visible
}

// kwinActiveWindowRef resolves the KWin active window to a
// (title, app) pair for focused_window (F-M2R-37): KWin knows
// which window is active even when AT-SPI never sets FOCUSED.
// The title comes from the AT-SPI window matched to the active
// KWin window — KWin reports no titles (F-M2R-15) — and the app
// is the KWin resource class. The match is the same class+size
// rule as the geometry correction; an ambiguous or missing
// match yields nothing and the caller falls back to the
// screenshot tool's xdotool value.
func kwinActiveWindowRef(tree *atspiOutput, kwin []kwinWindow) (string, string, bool) {
	active := kwinActiveWindow(kwin)
	if tree == nil || active == nil {
		return "", "", false
	}
	var found *atspiWindow
	for i := range tree.Windows {
		for _, m := range matchKWinCandidates(tree.Windows[i], kwin) {
			if m.kw == *active {
				if found != nil {
					return "", "", false // ambiguous
				}
				found = &tree.Windows[i]
			}
		}
	}
	if found == nil {
		return "", "", false
	}
	return found.Title, active.Class, true
}

// kwinMinimizedWindowIndexes returns the AT-SPI window indexes
// whose KWin counterpart is minimized (F-M2R-21): elements in a
// minimized window report SHOWING=true but are not clickable, so
// the filter drops them. A window counts only when exactly one
// KWin window matches it and that one is minimized — an
// ambiguous match filters nothing (fail safe, keep the element).
func kwinMinimizedWindowIndexes(tree *atspiOutput, kwin []kwinWindow) map[int]bool {
	minimized := map[int]bool{}
	if tree == nil {
		return minimized
	}
	for i, w := range tree.Windows {
		matches := matchKWinCandidates(w, kwin)
		if len(matches) == 1 && matches[0].kw.Minimized {
			minimized[i] = true
		}
	}
	return minimized
}

// groundSensitiveContentCategory is the pre-capture content
// check (sensitive-capture slice 1, contract D1=B/D3): it
// returns the refusal category when a credential element is not
// proven excluded from the captured pixels, "" when every such
// element is proven excluded (or none exists). Exclusion only
// on proof: (a) the element's window is proven minimized (KWin
// unique match, kwinMinimizedWindowIndexes), or (b) region
// capture only — valid Win, valid element and window boxes,
// proven screen-true geometry, box disjoint from the region.
// Screen-true: X11 always (AT-SPI coords absolute); Plasma /
// unclassifiable Wayland only for a window with exactly one
// KWin candidate (its offset was already applied by
// applyWindowOffsets, or was zero); known non-Plasma Wayland
// never (boxes may be window-relative, no correction source).
// Full-screen the view is unbounded, so an apparently
// off-screen box excludes nothing. Win nil/out-of-range,
// degenerate boxes and SHOWING-unknown all refuse — a missing
// signal never clears a credential form. Category only: no
// element name ever leaves this function (F-M2R-15).
func groundSensitiveContentCategory(tree *atspiOutput, kwin []kwinWindow, reg *region, x11Session, nonPlasma bool) string {
	if tree == nil {
		return ""
	}
	minimized := kwinMinimizedWindowIndexes(tree, kwin)
	category := ""
	for _, se := range sensitiveElements(tree.Elements) {
		el := se.el
		validWin := el.Win != nil && *el.Win >= 0 && *el.Win < len(tree.Windows)
		excluded := false
		if validWin && minimized[*el.Win] {
			excluded = true
		} else if reg != nil && validWin &&
			el.X >= 0 && el.Y >= 0 && el.W > 1 && el.H > 1 {
			win := tree.Windows[*el.Win]
			screenTrue := false
			switch {
			case x11Session:
				screenTrue = true
			case nonPlasma:
				screenTrue = false
			default:
				screenTrue = len(matchKWinCandidates(win, kwin)) == 1
			}
			disjoint := disjoint640(el.X, el.Y, el.W, el.H, reg)
			excluded = screenTrue && disjoint &&
				win.X >= 0 && win.Y >= 0 && win.W > 1 && win.H > 1
		}
		if excluded {
			continue
		}
		// Password outranks one-time-code, as in
		// FindSensitiveContent.
		if se.category == "sign-in form" {
			return se.category
		}
		category = se.category
	}
	// No-extents sensitive nodes (contract D5.3 cells): the
	// helper classified the node but could not place it, so no
	// region disjointness can ever be proven — refusal unless
	// SHOWING=false (closed popup) or the window is proven
	// minimized. An unknown category string is never echoed:
	// it refuses coarsely as a sign-in form (fail closed).
	if tree.NoExtentsSensitive != nil {
		for _, ne := range *tree.NoExtentsSensitive {
			if ne.Showing != nil && !*ne.Showing {
				continue
			}
			if ne.Win != nil && *ne.Win >= 0 && *ne.Win < len(tree.Windows) &&
				minimized[*ne.Win] {
				continue
			}
			cat := ne.Category
			if cat != "sign-in form" &&
				cat != "one-time-code / second-factor dialog" {
				cat = "sign-in form"
			}
			if cat == "sign-in form" {
				return cat
			}
			category = cat
		}
	}
	return category
}

// boxDisjointRegion reports whether a valid box is disjoint
// from the capture region (touching edges are disjoint).
func boxDisjointRegion(x, y, w, h int, reg *region) bool {
	return disjoint640(x, y, w, h, reg)
}

// kwinSensExcluded is the D1 title-leg exclusion for a KWin
// record: minimized, or region capture with a valid frame
// geometry proven disjoint from the region (KWin FG is
// screen-true by construction).
func kwinSensExcluded(w kwinWindow, reg *region) bool {
	if w.Minimized {
		return true
	}
	if reg == nil {
		return false
	}
	fg := w.FG
	return fg[0] >= 0 && fg[1] >= 0 && fg[2] > 1 && fg[3] > 1 &&
		boxDisjointRegion(fg[0], fg[1], fg[2], fg[3], reg)
}

// windowProvenExcluded is the D1 exclusion proof for one AT-SPI
// window: proven minimized (KWin unique match), or region
// capture with a valid window box, proven screen-true geometry
// (X11 always; Plasma unique KWin candidate; NonPlasma never),
// disjoint from the region. Nothing else excludes.
func windowProvenExcluded(tree *atspiOutput, idx int, kwin []kwinWindow, reg *region, x11Session, nonPlasma bool) bool {
	if tree == nil || idx < 0 || idx >= len(tree.Windows) {
		return false
	}
	if kwinMinimizedWindowIndexes(tree, kwin)[idx] {
		return true
	}
	if reg == nil {
		return false
	}
	win := tree.Windows[idx]
	if win.X < 0 || win.Y < 0 || win.W <= 1 || win.H <= 1 {
		return false
	}
	screenTrue := false
	switch {
	case x11Session:
		screenTrue = true
	case nonPlasma:
		screenTrue = false
	default:
		screenTrue = len(matchKWinCandidates(win, kwin)) == 1
	}
	return screenTrue && boxDisjointRegion(win.X, win.Y, win.W, win.H, reg)
}

// sensitiveTreeTitleCategory is the union's AT-SPI title leg
// (contract D1 title paragraph): the refusal category for the
// first sensitive window title not proven excluded, "" when
// every sensitive title is proven excluded (or none exists).
// Category only — the title never leaves this function.
func sensitiveTreeTitleCategory(tree *atspiOutput, kwin []kwinWindow, reg *region, x11Session, nonPlasma bool) string {
	if tree == nil {
		return ""
	}
	for i, w := range tree.Windows {
		if !TitleLooksSensitive(w.Title) {
			continue
		}
		if windowProvenExcluded(tree, i, kwin, reg, x11Session, nonPlasma) {
			continue
		}
		return SensitiveTitleCategory(w.Title)
	}
	return ""
}

// capAppName caps a summary app string at 60 runes with control
// characters stripped (contract D10): app names are
// desktop-controlled text leaving the process.
func capAppName(app string) string {
	clean := strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, app)
	return capElementName(clean)
}

// treeContentComplete reports whether the content check ran on
// a complete tree (contract D4/D5): present, not truncated
// (top-level or per-window), every D5 completeness signal
// present and clean, no sensitive no-extents nodes, no
// truncated editable name without a marker in the kept prefix,
// and every element validly placed. The non-sensitive
// no_extents count alone does not cap (D5.3: count only — a
// window whose own extents failed already bumped
// walk_incomplete). SHOWING-unknown elements do not cap: their
// roles/names were read and sensitive unknowns refuse above.
func treeContentComplete(tree *atspiOutput) bool {
	if tree == nil || tree.Truncated {
		return false
	}
	if tree.WalkIncomplete == nil || *tree.WalkIncomplete != 0 ||
		tree.DepthPruned == nil || *tree.DepthPruned != 0 ||
		tree.NoExtents == nil ||
		tree.NoExtentsSensitive == nil || len(*tree.NoExtentsSensitive) != 0 ||
		tree.NoExtentsTruncatedEditable == nil ||
		*tree.NoExtentsTruncatedEditable != 0 {
		return false
	}
	for _, w := range tree.Windows {
		if w.Truncated {
			return false
		}
	}
	for _, el := range tree.Elements {
		if el.Win == nil || *el.Win < 0 || *el.Win >= len(tree.Windows) {
			return false
		}
		role := strings.ToLower(strings.TrimSpace(el.Role))
		if el.NameTruncated && (role == "text" || role == "entry") &&
			!otpFieldName(el.Name) {
			return false
		}
	}
	return true
}

// kwinReconciled reports D4 window accounting on Plasma: counts
// equal and a bijection under the class+size candidate rule —
// every AT-SPI window has exactly one KWin candidate, every
// KWin window is claimed exactly once, each matched geometry
// (FG first, then CG) is valid (w>1, h>1) and the AT-SPI window
// box is valid. Accounting, not identity proof (contract
// identity residual): class+size can pair different windows.
func kwinReconciled(tree *atspiOutput, kwin []kwinWindow) bool {
	if tree == nil || len(tree.Windows) != len(kwin) {
		return false
	}
	claimed := make([]bool, len(kwin))
	for _, w := range tree.Windows {
		if w.X < 0 || w.Y < 0 || w.W <= 1 || w.H <= 1 {
			return false
		}
		indexes := matchKWinCandidateIndexes(w, kwin)
		if len(indexes) != 1 || claimed[indexes[0]] {
			return false
		}
		claimed[indexes[0]] = true
		kw := kwin[indexes[0]]
		matched := kw.CG
		if w.W == kw.FG[2] && w.H == kw.FG[3] {
			matched = kw.FG
		}
		if matched[2] <= 1 || matched[3] <= 1 {
			return false
		}
	}
	return true
}

// xdotoolReconciled reports D4 window accounting on X11: exact
// trimmed-title multiset equality between xdotool and the
// AT-SPI windows, no duplicate title on either side (duplicates
// cannot unique-match), no empty AT-SPI title (xdotool drops
// empty names, so such a window is unaccounted), and no AT-SPI
// title at the helper's 200-char cap (truncation makes equality
// unprovable). Titles are compared in-process only, never
// logged. Accounting, not identity proof (identity residual).
func xdotoolReconciled(tree *atspiOutput, titles []string) bool {
	if tree == nil || len(tree.Windows) != len(titles) {
		return false
	}
	counts := make(map[string]int, len(titles))
	for _, title := range titles {
		trimmed := strings.TrimSpace(title)
		counts[trimmed]++
		if counts[trimmed] > 1 {
			return false
		}
	}
	for _, w := range tree.Windows {
		trimmed := strings.TrimSpace(w.Title)
		if trimmed == "" || len([]rune(w.Title)) >= 200 {
			return false
		}
		if counts[trimmed] != 1 {
			return false
		}
		delete(counts, trimmed)
	}
	return len(counts) == 0
}

// kwinClassCompatible reports whether an AT-SPI app name and a
// KWin resource class name the same app. Both sides are split
// into words (on spaces and the separators classes use) and any
// word pair may match: "Mozilla Firefox" matches "firefox" and
// "firefox-esr", and "Firefox" matches "org.mozilla.firefox".
// A word pair matches when lowercased-equal, or one is a prefix
// of the other at a word boundary ("firefox" matches
// "firefox-esr" — the next char is '-'; "fire" never matches
// "firefox", and "firefox" never matches "firefoxesr").
func kwinClassCompatible(app, class string) bool {
	a := strings.ToLower(strings.TrimSpace(app))
	c := strings.ToLower(strings.TrimSpace(class))
	if a == "" || c == "" {
		return false
	}
	for _, aw := range splitClassWords(a) {
		for _, cw := range splitClassWords(c) {
			if classWordCompatible(aw, cw) {
				return true
			}
		}
	}
	return false
}

// splitClassWords splits an app name or resource class into
// words on spaces and the separators ('-', '_', '.') that
// desktop-file-style classes use.
func splitClassWords(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool {
		return r == ' ' || r == '-' || r == '_' || r == '.'
	})
}

// classWordCompatible is the single-word rule: equal, or one a
// prefix of the other at a word boundary.
func classWordCompatible(a, c string) bool {
	if a == c {
		return true
	}
	short, long := a, c
	if len(c) < len(a) {
		short, long = c, a
	}
	if !strings.HasPrefix(long, short) {
		return false
	}
	next := long[len(short)]
	return next == '-' || next == '_' || next == '.'
}

// applyWindowOffsets shifts every element (and window box) by its
// window's matched offset, in place. Elements whose window index
// is missing or unmatched are left untouched.
func applyWindowOffsets(tree *atspiOutput, offsets map[int][2]int) {
	if tree == nil || len(offsets) == 0 {
		return
	}
	for i := range tree.Windows {
		if off, ok := offsets[i]; ok {
			tree.Windows[i].X += off[0]
			tree.Windows[i].Y += off[1]
		}
	}
	for i := range tree.Elements {
		el := &tree.Elements[i]
		if el.Win == nil {
			continue
		}
		if off, ok := offsets[*el.Win]; ok {
			el.X += off[0]
			el.Y += off[1]
		}
	}
}

// --- snapshot registry (stale-refusal, design §5) ---

// WindowGeometry is one window's app + box, recorded at ground
// time so a later click can verify the window is still where the
// grounding saw it (F-M2R-8 geometry binding). No title: titles
// can carry sensitive text and are not needed to bind a window —
// app + box is the identity.
type WindowGeometry struct {
	App  string
	X, Y int
	W, H int
}

// groundSnapshot is one grounding's registered state: the element
// ids the M3 input tool may click, their centres (the click
// targets — the registry, not the model, supplies coordinates),
// the chat the grounding belongs to (F-A23W2-19: a snapshot
// registered in one chat must never be clickable from another —
// the registry is process-wide, so without the binding a
// same-second id collision could click the wrong chat's element),
// the window geometry each element was grounded in (the geometry
// binding — a click refuses when that window has moved or
// resized since the grounding), details carries the full element
// (role, name, box) alongside the centre: the input tool's
// pre-click re-check (F-A23W2-1) matches a fresh AT-SPI read
// against the grounded element's identity, not just its id,
// and the sequence number that decides supersession (only the
// newest snapshot is live).
type groundSnapshot struct {
	id             string
	chatID         int64 // 0 when the grounding ran with no chat in context (CLI, tests)
	takenAt        time.Time
	elements       map[int]bool
	centres        map[int]groundPoint
	elementWindows map[int]WindowGeometry
	details        map[int]groundElement
	seq            int64
}

// groundSnapshotRegistry keeps the last groundMaxSnapshots
// groundings. Anything older is evicted and its elements are no
// longer clickable — the registry is the enforcement point for
// the M1 last-3 eviction rule applied to grounding snapshots.
// Retention is global, not per chat: one chat's groundings can
// evict another chat's snapshot, but that only ever fails closed
// (the click is refused and the provider grounds again) — it can
// never retarget a click, because lookup also checks the chat
// binding (F-A23W2-19).
type groundSnapshotRegistry struct {
	mu        sync.Mutex
	snapshots []*groundSnapshot // oldest first
	seq       int64
}

func newGroundSnapshotRegistry() *groundSnapshotRegistry {
	return &groundSnapshotRegistry{}
}

// groundSnapshots is the process-wide registry. It is package
// level (not per-tool-instance) because the M3 mouse tool is a
// different tool instance in the same process and must validate
// against the groundings this tool registered.
var groundSnapshots = newGroundSnapshotRegistry()

// register stores a grounding and evicts the oldest snapshots
// past the retention limit. It returns the snapshot's sequence
// number. Centres are stored alongside the ids: the M3 input
// tool clicks an element's registered centre, never a coordinate
// the model typed (a model-typed coordinate is a guess; the
// registry's centre is the grounded truth). chatID binds the
// snapshot to the chat that grounded it (F-A23W2-19): a lookup
// from any other chat refuses, even on an id collision. windows binds each
// element id to the geometry of the window that held it at
// ground time (nil when the grounding recorded none — e.g. an
// untagged element — in which case that element has no geometry
// binding and only the TTL/supersession checks apply). The full element is
// stored too, with an empty name normalised to the role exactly
// as the grounding summary does, so the pre-click re-check can
// match a fresh tree read against the grounded identity.
func (r *groundSnapshotRegistry) register(id string, chatID int64, takenAt time.Time, elements []groundElement, windows map[int]WindowGeometry) int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seq++
	els := make(map[int]bool, len(elements))
	cen := make(map[int]groundPoint, len(elements))
	det := make(map[int]groundElement, len(elements))
	for _, e := range elements {
		els[e.ID] = true
		cen[e.ID] = e.Centre
		if strings.TrimSpace(e.Name) == "" {
			e.Name = e.Role
		}
		det[e.ID] = e
	}
	r.snapshots = append(r.snapshots, &groundSnapshot{id: id, chatID: chatID, takenAt: takenAt, elements: els, centres: cen, elementWindows: windows, details: det, seq: r.seq})
	for len(r.snapshots) > groundMaxSnapshots {
		r.snapshots = r.snapshots[1:]
	}
	return r.seq
}

// latest returns the newest snapshot, or nil when none exists.
func (r *groundSnapshotRegistry) latest() *groundSnapshot {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.snapshots) == 0 {
		return nil
	}
	return r.snapshots[len(r.snapshots)-1]
}

// chatIDFromContext reads the chat id the approval context
// carries (set by runAgentTurn), or 0 when the call runs with no
// chat in context (CLI runs, tests). Snapshot binding treats 0
// as its own chat: no-context callers share chat 0, exactly as
// they shared the unbound registry before — the binding only ever
// separates callers that DO carry different chat ids.
func chatIDFromContext(ctx context.Context) int64 {
	chatID, _, _ := permissions.ApprovalContextFrom(ctx)
	return chatID
}

// latestFresh reports whether the newest snapshot is still
// within its TTL. A coordinate click (F-A23W2-8) is only
// meaningful against a recent grounding: without one the model
// is clicking a remembered number from an old screen.
// latestFresh is latestFreshTTL at the default TTL.
func (r *groundSnapshotRegistry) latestFresh(now time.Time) bool {
	return r.latestFreshTTL(now, groundSnapshotTTL)
}

func (r *groundSnapshotRegistry) latestFreshTTL(now time.Time, ttl time.Duration) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.snapshots) == 0 {
		return false
	}
	return now.Sub(r.snapshots[len(r.snapshots)-1].takenAt) <= ttl
}

// ValidateGroundSnapshot is the M3 input tool's gate: it refuses a
// click when (a) the snapshot is unknown or evicted, (b) it is
// older than the grounding TTL (60 s default, 10 min full —
// P0-8), (c) a newer grounding has superseded it, (d) the element
// id is not in that snapshot, or (e) the snapshot belongs to a
// different chat (F-A23W2-19). The error always tells the
// provider to ground again — never a coordinate. The plain form
// keeps the default TTL; ValidateGroundSnapshotMode is the
// mode-aware form the input tool uses.
func ValidateGroundSnapshot(ctx context.Context, id string, elementID int) error {
	return ValidateGroundSnapshotMode(ctx, id, elementID, accessmode.Default)
}

func ValidateGroundSnapshotMode(ctx context.Context, id string, elementID int, mode accessmode.Mode) error {
	return groundSnapshots.validateTTL(id, chatIDFromContext(ctx), elementID, time.Now(), groundSnapshotTTLFor(mode))
}

// validate is validateTTL at the default TTL.
func (r *groundSnapshotRegistry) validate(id string, chatID int64, elementID int, now time.Time) error {
	return r.validateTTL(id, chatID, elementID, now, groundSnapshotTTL)
}

func (r *groundSnapshotRegistry) validateTTL(id string, chatID int64, elementID int, now time.Time, ttl time.Duration) error {
	_, err := r.lookupTTL(id, chatID, elementID, now, ttl)
	return err
}

// GroundSnapshotElementCentre is the M3 input tool's target
// resolver: it validates (snapshot, element) exactly as
// ValidateGroundSnapshot does and returns the element's centre
// in absolute screen pixels. The input tool clicks this centre
// — the registry's grounded truth — never a coordinate from the
// model. The error always tells the provider to ground again.
func GroundSnapshotElementCentre(ctx context.Context, id string, elementID int) (groundPoint, error) {
	return GroundSnapshotElementCentreMode(ctx, id, elementID, accessmode.Default)
}

// GroundSnapshotElementCentreMode is GroundSnapshotElementCentre
// under an access mode (P0-8 TTL lift in full).
func GroundSnapshotElementCentreMode(ctx context.Context, id string, elementID int, mode accessmode.Mode) (groundPoint, error) {
	snap, err := groundSnapshots.lookupTTL(id, chatIDFromContext(ctx), elementID, time.Now(), groundSnapshotTTLFor(mode))
	if err != nil {
		return groundPoint{}, err
	}
	return snap.centres[elementID], nil
}

// CheckGroundSnapshotGeometry is the M3 input tool's geometry
// binding (F-M2R-8): it validates (snapshot, element) exactly as
// ValidateGroundSnapshot does — including the chat binding
// (F-A23W2-19), read from ctx — then verifies the window that
// held the element at ground time is still at the same app + box
// in current (the caller's fresh window list, KWin-corrected).
// A window that moved or resized — or is gone — refuses the
// click: the registered centre no longer names the element.
// An element with no recorded window (untagged at ground time)
// has nothing to bind and passes this check; the TTL /
// supersession / membership validation still applies to it.
// current is the live window list; an empty list with a recorded
// binding fails closed (nothing to verify against).
func CheckGroundSnapshotGeometry(ctx context.Context, id string, elementID int, current []WindowGeometry) error {
	return CheckGroundSnapshotGeometryMode(ctx, id, elementID, current, accessmode.Default)
}

// CheckGroundSnapshotGeometryMode is CheckGroundSnapshotGeometry
// under an access mode (P0-8 TTL lift in full; the geometry
// binding itself is identical in both modes).
func CheckGroundSnapshotGeometryMode(ctx context.Context, id string, elementID int, current []WindowGeometry, mode accessmode.Mode) error {
	snap, err := groundSnapshots.lookupTTL(id, chatIDFromContext(ctx), elementID, time.Now(), groundSnapshotTTLFor(mode))
	if err != nil {
		return err
	}
	bound, ok := snap.elementWindows[elementID]
	if !ok {
		return nil
	}
	for _, w := range current {
		if w == bound {
			return nil
		}
	}
	return fmt.Errorf("the window holding element %d has moved or resized since the grounding (was %s %dx%d at %d,%d): ground again and use the new snapshot", elementID, capAppName(bound.App), bound.W, bound.H, bound.X, bound.Y)
}

// lookup is the shared validation for validate and
// GroundSnapshotElementCentre: it returns the snapshot only when
// it is known, fresh, newest, contains the element, and belongs
// to the caller's chat (F-A23W2-19). The chat-mismatch error
// never names the other chat: the id alone is enough for the
// provider to ground again in its own chat.
// lookup is lookupTTL at the default TTL.
func (r *groundSnapshotRegistry) lookup(id string, chatID int64, elementID int, now time.Time) (*groundSnapshot, error) {
	return r.lookupTTL(id, chatID, elementID, now, groundSnapshotTTL)
}

func (r *groundSnapshotRegistry) lookupTTL(id string, chatID int64, elementID int, now time.Time, ttl time.Duration) (*groundSnapshot, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var snap *groundSnapshot
	for _, s := range r.snapshots {
		if s.id == id {
			snap = s
			break
		}
	}
	if snap == nil {
		return nil, fmt.Errorf("snapshot %s is not available (unknown or evicted — only the last %d groundings are kept): ground again and use the new snapshot", id, groundMaxSnapshots)
	}
	if snap.chatID != chatID {
		return nil, fmt.Errorf("snapshot %s belongs to a different chat: ground again in this chat and use the new snapshot", id)
	}
	if now.Sub(snap.takenAt) > ttl {
		return nil, fmt.Errorf("snapshot %s is %v old (max %v): the screen has moved on — ground again and use the new snapshot", id, now.Sub(snap.takenAt).Round(time.Second), ttl)
	}
	if len(r.snapshots) > 0 && snap.seq != r.snapshots[len(r.snapshots)-1].seq {
		return nil, fmt.Errorf("snapshot %s was superseded by a newer grounding: ground again and use the new snapshot", id)
	}
	if !snap.elements[elementID] {
		return nil, fmt.Errorf("element %d is not in snapshot %s: ground again and pick an element from the new list", elementID, id)
	}
	return snap, nil
}

// groundSnapshotForTest exposes a registered snapshot's element ids
// for tests in this package.
func (r *groundSnapshotRegistry) snapshotIDs(id string) (map[int]bool, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, s := range r.snapshots {
		if s.id == id {
			return s.elements, true
		}
	}
	return nil, false
}

// --- the tool ---

type groundTool struct {
	mu       sync.Mutex
	lastCall time.Time // per-tool min-interval only; turn/hour counting is the shared budget's

	// budget is the shared computer-use budget (F-A23W2-14):
	// ground, screenshot and input charge the same per-turn and
	// per-hour counters. budgetOwner says whether this tool's
	// BeginTurn resets it (parent registry only — a child
	// registry's tools share the budget but never reset it).
	budget      *CaptureBudget
	budgetOwner bool
	// mode is the shared owner access mode (slice 213),
	// plumbed to this tool and its embedded shot. P0-8
	// (round 216): full lifts this tool's shared-budget limits
	// (captureLimits) and the grounding TTL; the
	// sensitive-window refusal stays in both modes (named
	// exception, computeruse.go).
	mode accessmode.Mode

	// shot is the M1 screenshot tool, reused whole: ground takes
	// its own screenshot so image and tree are the same instant,
	// and the capture (spectacle probe, sensitive check, scaling,
	// 0600 storage) is never duplicated here. It shares this
	// tool's budget (and never charges it — the grounding
	// already paid for the capture).
	shot *screenshotTool
	aux  AuxVisionDeps

	// shotCapture is the embedded capture seam (contract D9):
	// it returns the screenshot tool's typed outcome so every
	// post-capture denial can name and delete the inner file.
	// Tests inject malformed summaries / staged files here.
	shotCapture func(ctx context.Context, args json.RawMessage) (captureOutcome, error)
	// removeFile deletes the inner capture on discard (D9); a
	// seam so tests can inject a cleanup failure.
	removeFile func(path string) error

	// Seams, overridable in tests. Defaults run the real helpers.
	execCmd         func(ctx context.Context, name string, args ...string) (string, error)
	lookPath        func(name string) (string, error)
	homeDir         func() (string, error)
	now             func() time.Time
	runHelper       func(ctx context.Context, helperPath string) ([]byte, error)
	writeHelper     func() (string, error)
	runKWinHelper   func(ctx context.Context, helperPath string) ([]byte, error)
	writeKWinHelper func() (string, error)
}

func newGroundTool() *groundTool {
	return newGroundToolWithBudget(NewCaptureBudget(), true)
}

// newGroundToolWithBudget builds a ground tool charging budget
// (nil becomes a fresh private budget). owner says whether this
// tool's BeginTurn resets the budget — true for the parent
// registry's tool, false for a child registry's. The embedded
// screenshot tool shares the budget but never owns it: its
// BeginTurn is never called (it is not a registry tool), and
// ground's BeginTurn is the reset point for both.
func newGroundToolWithBudget(budget *CaptureBudget, owner bool) *groundTool {
	return newGroundToolWithBudgetMode(budget, owner, accessmode.Default)
}

func newGroundToolWithBudgetMode(budget *CaptureBudget, owner bool, mode accessmode.Mode) *groundTool {
	if budget == nil {
		budget = NewCaptureBudget()
	}
	t := &groundTool{
		budget:      budget,
		budgetOwner: owner,
		mode:        mode,
		shot:        newScreenshotToolWithBudgetMode(budget, false, mode),
		lookPath:    helperLookPath1234,
		homeDir:     os.UserHomeDir,
		now:         time.Now,
	}
	t.shotCapture = func(ctx context.Context, args json.RawMessage) (captureOutcome, error) {
		return t.shot.executeCapture(ctx, args, false)
	}
	t.removeFile = os.Remove
	t.execCmd = defaultExecCmd
	t.runHelper = t.defaultRunHelper
	t.writeHelper = t.defaultWriteHelper
	t.runKWinHelper = t.defaultRunKWinHelper
	t.writeKWinHelper = t.defaultWriteKWinHelper
	return t
}

func (t *groundTool) Name() string { return "ground" }

func (t *groundTool) Description() string {
	return "Ground the screen: capture a screenshot with numbered markers and return the exact name, role and bounding box of every interactive element on screen, so a click can target an element number instead of a guessed coordinate. Read-only on the desktop: it takes no input from the screen and changes nothing. DISCLOSURE: the captured image is sent to the model provider (data leaves this machine) — this call is gated and needs approval. Returns a snapshot_id plus the element list; a later click must quote that snapshot_id and an element id from it (stale snapshots are refused). When no accessibility tree is available the screenshot is still returned with an empty element list and coverage \"vision_only\" — never faked elements — on a text-only main model the annotated image is described by the configured aux vision model and returned as text (elements always return as text). The walk visits every window (focused window first, each with its own node budget), the element list is shared fairly across windows, and when the walk or the list is truncated the summary says so (truncated plus per-window counts) — a window with 0 listed elements was not reached, so re-ground with a region zoom on it. Refuses on sensitive windows (password manager / bank / payment / one-time-code) and in unattended (cron) turns."
}

func (t *groundTool) Definition() model.ToolDefinition {
	return model.ToolDefinition{
		Name:        t.Name(),
		Description: t.Description(),
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"region": map[string]any{
					"type":        "object",
					"description": "Crop rectangle in screen pixels (zoomed grounding of a small target). Only elements whose centre lies inside the region are listed; centre_norm is relative to the cropped view.",
					"properties": map[string]any{
						"x":      map[string]any{"type": "integer"},
						"y":      map[string]any{"type": "integer"},
						"width":  map[string]any{"type": "integer"},
						"height": map[string]any{"type": "integer"},
					},
					"required": []string{"x", "y", "width", "height"},
				},
				"max_elements": map[string]any{"type": "integer", "minimum": 1, "maximum": 200, "description": "Most elements to list (default 30; the rendered snapshot is also byte-capped, truncated disclosed — use region to zoom dense screens)."},
				"roles": map[string]any{
					"type":        "array",
					"description": "Only list elements with these AT-SPI roles. Default: interactive roles only (push button, button, link, entry, text, password text, check box, radio button, toggle button, push button menu, combo box, menu item).",
					"items":       map[string]any{"type": "string"},
				},
			},
		},
	}
}

// RiskClass declares the tool Network (F-M2R-6): it changes nothing
// on the desktop, but the marked image it returns is sent to the
// model provider — data leaves the machine — so a grounding is a
// gated, disclosed action, never silently auto-approved.
func (t *groundTool) RiskClass() permissions.Class { return permissions.ClassNetwork }

// BeginTurn resets the per-turn capture counter (see
// TurnResetter) — but only when this tool owns the shared
// budget (F-A23W2-14): a child registry's tools share the
// budget and must never reset it mid-parent-turn. Resetting is
// idempotent, so the parent registry's ground, screenshot and
// input tools may all call it.
func (t *groundTool) BeginTurn() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.budgetOwner {
		t.budget.BeginTurn()
	}
}

// Execute is the text-only Tool interface method: the same
// grounding, returning only the JSON summary text.
func (t *groundTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	res, err := t.ExecuteResult(ctx, args)
	if err != nil {
		return "", err
	}
	return res.Text, nil
}

// groundSessionClassNow classifies the current graphical
// session from the process env (shotlock850: re-checked after
// capture so a mid-grounding session change discards).
func groundSessionClassNow() sessionClass {
	switch {
	case os.Getenv("WAYLAND_DISPLAY") == "" && os.Getenv("DISPLAY") != "":
		return sessionX11
	case os.Getenv("WAYLAND_DISPLAY") != "" &&
		desktopKind(os.Getenv("XDG_CURRENT_DESKTOP")) == "non-plasma":
		return sessionNonPlasma
	default:
		return sessionPlasma
	}
}

// ExecuteResult grounds the screen and returns the JSON summary
// plus the marker image.
func (t *groundTool) ExecuteResult(ctx context.Context, args json.RawMessage) (ToolResult, error) {
	invalid := func(format string, v ...any) (ToolResult, error) {
		return ToolResult{}, &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: fmt.Errorf(format, v...)}
	}
	denied := func(format string, v ...any) (ToolResult, error) {
		return ToolResult{}, &ToolError{Tool: t.Name(), Kind: "denied", Err: fmt.Errorf(format, v...)}
	}
	failed := func(format string, v ...any) (ToolResult, error) {
		return ToolResult{}, &ToolError{Tool: t.Name(), Kind: "execution", Err: fmt.Errorf(format, v...)}
	}

	// Time budget (F-M2R-10): the whole grounding — probe, tree
	// walk, KWin query, capture, markers — runs under one
	// deadline, so the worst case is the budget, not the ~25 s+
	// the sequential per-step timeouts allowed. Every subcall
	// below takes this ctx, so a hung helper or a slow capture
	// is cut off at the deadline instead of stacking timeouts.
	parentCtx := ctx
	ctx, cancel := context.WithTimeout(ctx, groundTimeBudget)
	defer cancel()

	// Computer-use is OFF in unattended turns, no exceptions
	// (plan §11.3) — refused before anything else happens.
	if UnattendedTurnFromContext(ctx) {
		return denied("computer-use is off in unattended (cron) turns: ground refused")
	}

	// No vision gate before capture: elements are text, and the
	// annotated image is aux-described for a text-only main
	// model after capture. Denial only for vision_only with no
	// aux route (below).

	var a groundArgs
	if len(args) > 0 {
		if err := json.Unmarshal(args, &a); err != nil {
			return invalid("arguments must be a JSON object: %v", err)
		}
	}
	maxElements := groundDefaultMaxElements
	if a.MaxElements != nil {
		maxElements = *a.MaxElements
	}
	if maxElements < 1 || maxElements > groundMaxMaxElements {
		return invalid("max_elements must be between 1 and %d, got %d", groundMaxMaxElements, maxElements)
	}
	roles := defaultInteractiveRoles
	if a.Roles != nil {
		if len(a.Roles) == 0 {
			return invalid("roles must not be empty (omit it for the interactive-role default)")
		}
		for _, r := range a.Roles {
			if strings.TrimSpace(r) == "" {
				return invalid("roles must not contain an empty role")
			}
		}
		roles = a.Roles
	}
	roleSet := make(map[string]bool, len(roles))
	for _, r := range roles {
		roleSet[r] = true
	}
	if a.Region != nil && !validRegion640(a.Region) {
		return invalid("region must have non-negative x/y, positive width/height, each at most %d, got %+v", maxRegionCoord640, *a.Region)
	}
	if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		return failed("no graphical session available: neither DISPLAY nor WAYLAND_DISPLAY is set")
	}

	// Rate limits (M1 discipline): min 1s between groundings, max
	// 15 per turn, max 120 per hour.
	if _, err := t.checkRateLimitFor(ctx); err != nil {
		return denied("%v", err)
	}

	// Screen locked (F-M2R-34): ground checks this itself, before
	// the union — the inner screenshot tool used to be the only
	// check, so a locked screen still paid for a full window
	// enumeration first. The union's own lock leg re-checks as
	// part of the tuple (pre and post).
	// shotlock850: retain this probe's known flag into the pre
	// union (below), same leak shape as screenshot.
	locked, lockChecked := t.shot.screenLocked(ctx)
	if locked {
		return failed("the screen is locked (or the display is off): unlock it and ask again — I will not retry on my own")
	}

	// Shared sensitive union, pre-capture (sensitive-capture
	// slice 4, contract D8): ground adopts the union with its
	// post leg — one function, session x pre x post matrix, for
	// both capture tools. Source order inside the union keeps
	// ground's cheap-first shape (KWin, xdotool/active, AT-SPI
	// walk, lock); the tree is KWin-offset-corrected before the
	// title/content legs so the Plasma region-exclusion proof
	// reads corrected boxes. Session class by displays present,
	// never XDG_SESSION_TYPE alone.
	x11Session := os.Getenv("WAYLAND_DISPLAY") == "" && os.Getenv("DISPLAY") != ""
	nonPlasma := os.Getenv("WAYLAND_DISPLAY") != "" &&
		desktopKind(os.Getenv("XDG_CURRENT_DESKTOP")) == "non-plasma"
	class := groundSessionClassNow()
	var walkTime time.Duration
	walkEnd := time.Now()
	walkRecorded := false
	var correction *groundCorrection
	preWalkDone := false
	src := sensitiveUnionSources{
		class: class,
		kwinWindows: func(ctx context.Context) ([]kwinWindow, error) {
			// F-M2R-26 pre-check: never spawn the helper where
			// KWin cannot answer; on Plasma that skip is a
			// verification failure (unavailable), never a pass.
			if !kwinPrecheck() {
				return nil, errors.New("KWin query skipped on this session")
			}
			return t.kwinWindows(ctx)
		},
		windowTitles: func(ctx context.Context) ([]string, error) {
			if os.Getenv("DISPLAY") == "" {
				return nil, errors.New("no DISPLAY for xdotool enumeration")
			}
			return t.shot.windowTitles(ctx)
		},
		activeWindow: func(ctx context.Context) (string, error) {
			if os.Getenv("DISPLAY") == "" {
				return "", errors.New("no DISPLAY for xdotool active window")
			}
			return t.shot.activeWindow(ctx)
		},
		screenLocked: t.shot.screenLocked,
		tree: func(ctx context.Context) *atspiOutput {
			tree, wt, _ := t.atspiTree(ctx)
			if !walkRecorded {
				walkTime, walkEnd, walkRecorded = wt, time.Now(), true
			}
			return tree
		},
		correctTree: func(tree *atspiOutput, kwin []kwinWindow) {
			offsets := matchKWinWindows(tree, kwin)
			if !preWalkDone && correction == nil {
				// Tri-state correction status (F-M2R-19) from
				// the pre-capture tree only; the post tree is
				// corrected for its exclusion proofs but never
				// rewrites the summary's correction record.
				status := "unavailable"
				if kwin != nil {
					status = "no_match"
					if len(offsets) > 0 {
						status = "ok"
					}
				}
				correction = &groundCorrection{Source: "kwin", Status: status, Windows: []groundWindowShift{}}
				for i := range tree.Windows {
					if off, ok := offsets[i]; ok && (off[0] != 0 || off[1] != 0) {
						correction.Windows = append(correction.Windows, groundWindowShift{
							App: tree.Windows[i].App, DX: off[0], DY: off[1], win: i,
						})
					}
				}
			}
			applyWindowOffsets(tree, offsets)
		},
		region: a.Region,
		// On X11 the xdotool leg always runs: xdotool is the
		// title source and optional KWin is supplementary
		// (correction/minimized/geometry/Sens), never a
		// replacement (s4 review P2). On Plasma KWin saw every
		// window, XWayland included, so ground skips the
		// refusal-only xdotool check there (D8).
		xdotoolWhenKWin: class == sessionX11,
		// X11 + KWin-capable desktop: optional KWin leg for
		// correction/minimized/geometry (pre-union behaviour).
		kwinOptional: class == sessionX11 && kwinPrecheck(),
	}
	rawLockProbe := src.screenLocked
	src.screenLocked = withPriorLockEvidence(rawLockProbe, locked, lockChecked)
	pre := runSensitiveUnion(ctx, src)
	src.screenLocked = rawLockProbe // post leg unwrapped (shotlock850)
	preWalkDone = true
	switch {
	case pre.cancelled:
		if perr := parentCtx.Err(); perr != nil {
			return ToolResult{}, &ToolError{Tool: t.Name(), Kind: "timeout", Err: fmt.Errorf("ground interrupted during the sensitive-window check: %w", perr)}
		}
		return failed("ground time budget of %v exceeded during the sensitive-window check", groundTimeBudget)
	case pre.category != "":
		return denied("this screen shows a %s: I will not capture, ground or describe it", pre.category)
	case pre.unavailable != "":
		return denied("cannot verify no sensitive window is visible (%s): I will not capture blind", pre.unavailable)
	case pre.locked:
		return failed("the screen is locked (or the display is off): unlock it and ask again — I will not retry on my own")
	}
	tree := pre.tree
	kwin := pre.kwin

	// vision_only is a coverage mode only for a model that can
	// see: on a non-vision model the returned image is unusable,
	// so a tree-less grounding is an error, not a result
	// (F-M2R-32). The model is known only when the caller marked
	// the context (WithVisionSupport); unknown keeps the old
	// vision_only behaviour — tools must not guess the model.
	if tree == nil && !t.aux.available() {
		if supported, known := VisionSupportedFromContext(ctx); known && !supported {
			return failed("no accessibility tree is available, this model cannot see images, and no aux vision route is configured: grounding is unavailable without a tree — set \"aux_vision\" in config.json or switch to a vision-capable model")
		}
		if mainModelBlind(ctx) {
			return denied("%v", noVisionRouteError(ctx, "ground"))
		}
	}
	// Fail closed (F-M2R-5): with no AT-SPI tree, no KWin list
	// and no X11 xdotool list, no source can say whether a
	// sensitive window is visible. The capture does NOT proceed
	// on an unverified screen. (X11 active-only and NonPlasma
	// advisory both land here tree-less, per the D8 matrix.)
	if tree == nil && kwin == nil && pre.xdotoolTitles == nil {
		if x11Session {
			return denied("cannot verify no sensitive window is visible (no accessibility tree, no KWin window list and no xdotool window list): I will not capture blind")
		}
		return denied("cannot verify no sensitive window is visible (no accessibility tree and no KWin window list): I will not capture blind")
	}

	// The honest sensitive_check label is the pre tuple's label
	// (D4/D8): "ok" only for (every-window, complete-reconciled,
	// known-unlocked); a stronger post tuple never upgrades it.
	sensitiveCheck := pre.label()

	// Capture with the M1 screenshot tool at full resolution
	// (max_width 1920, scale 1.0): image pixels must BE screen
	// pixels, or the markers would not land on the boxes. The
	// capture is NOT charged to the shared budget again (one
	// grounding is one capture, F-A23W2-14), and the verified
	// mark skips the inner union's both legs (D6) — ground owns
	// pre+post verification. The typed outcome names the inner
	// file(s) on every path (D9).
	shotArgs, _ := json.Marshal(map[string]any{
		"format":    "jpeg",
		"scale":     1.0,
		"max_width": 1920,
		"region":    a.Region,
	})
	outcome, err := t.shotCapture(withRawCapture(WithSensitiveVerified(ctx, sensitiveCheck)), shotArgs)
	shotRes := outcome.result
	// discardOutcome deletes the inner final (+staged) under the
	// per-kind allowlists; the returned note is "" on clean
	// deletion. The refusal/failure stands either way (D9).
	discardOutcome := func() string {
		return deleteCaptureFiles(t.homeDir, t.removeFile, outcome.file, outcome.mediaFile)
	}
	var shotErr error
	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return failed("ground time budget of %v exceeded during capture%s", groundTimeBudget, discardOutcome())
		}
		// A denied screenshot (sensitive refusal, rate limit)
		// propagates: a refusal must never become a partial
		// result. An execution failure with a good tree degrades
		// to a tree-only partial result below (F-M2R-29) — after
		// the post union and inner-file deletion (D9).
		var terr *ToolError
		if errors.As(err, &terr) && terr.Kind == "denied" {
			if note := discardOutcome(); note != "" {
				return ToolResult{}, &ToolError{Tool: t.Name(), Kind: "denied", Err: fmt.Errorf("%v%s", err, note)}
			}
			return ToolResult{}, err
		}
		if tree == nil {
			if note := discardOutcome(); note != "" {
				return ToolResult{}, fmt.Errorf("%w%s", err, note)
			}
			return ToolResult{}, err
		}
		shotErr = err
	}
	// Tree age (F-M2R-11): from the end of the walk to the end
	// of the capture — the bound on how stale the markers are.
	treeAge := time.Since(walkEnd)

	// Parse the inner summary FIRST, then image-count (D9): a
	// malformed summary must not strand the inner file — the
	// typed outcome names it either way, and both failures
	// delete it.
	var shotSummary screenshotSummary
	if shotErr == nil {
		if err := json.Unmarshal([]byte(shotRes.Text), &shotSummary); err != nil {
			return failed("cannot parse the screenshot summary: %v%s", err, discardOutcome())
		}
		if len(shotRes.Images) != 1 {
			return failed("screenshot returned %d images, want 1%s", len(shotRes.Images), discardOutcome())
		}
	}

	// Post-capture union (D8 ground legs): the same union
	// re-runs after capture — title sources, AT-SPI re-walk,
	// lock — inside the same 30 s ground budget (no fresh
	// budget; expiry is a timeout discard, never a partial
	// proceed and never rescued by geometry_verified=false).
	// A hit, a required source failing, any tuple downgrade vs
	// pre, a mid-capture lock, or a cancel discards the capture
	// and deletes the inner file before any summary, snapshot,
	// stage or aux call. Tree-only salvage (shotErr) is gated
	// by the same post union: a form that appeared during the
	// failed capture must not be named by the salvaged list.
	post := runSensitiveUnion(ctx, src)
	postDiscard := func(kind, format string, v ...any) (ToolResult, error) {
		return ToolResult{}, &ToolError{Tool: t.Name(), Kind: kind,
			Err: fmt.Errorf(format+discardOutcome(), v...)}
	}
	switch {
	case post.cancelled:
		if perr := parentCtx.Err(); perr != nil {
			return postDiscard("timeout", "ground interrupted during the post-capture sensitive re-check: %v", perr)
		}
		return postDiscard("timeout", "ground time budget of %v exceeded during the post-capture sensitive re-check", groundTimeBudget)
	case post.category != "":
		return postDiscard("denied", "this screen shows a %s: I will not capture, ground or describe it", post.category)
	case post.unavailable != "":
		return postDiscard("denied", "cannot verify no sensitive window is visible (%s) after capture: I will not keep this capture", post.unavailable)
	case post.locked:
		return postDiscard("execution", "the screen is locked (or the display is off): unlock it and ask again — I will not retry on my own")
	case pre.tuple.downgradedBy(post.tuple):
		return postDiscard("denied", "the visible windows could no longer be verified after capture: I will not keep this capture")
	case groundSessionClassNow() != class:
		// shotlock850: session changed mid-grounding; pre/post
		// verdicts no longer describe the pixels.
		return postDiscard("denied", "the graphical session changed during capture: I will not keep this capture")
	}
	// Geometry re-check (F-M2R-11) on the post union's KWin
	// list: a window that moved between walk and capture
	// misaligns every marker — failed re-ground, inner file
	// deleted. Where KWin answered neither leg (X11/NonPlasma)
	// geometry is unverified and the tree age is the honest
	// bound; on Plasma a KWin post failure already discarded
	// above as a title-source downgrade, so it can never hide
	// behind geometry wording.
	geometryVerified := false
	if kwin != nil && post.kwin != nil {
		if sameKWinGeometry(kwin, post.kwin) {
			geometryVerified = true
		} else {
			return postDiscard("execution", "the screen moved during grounding (a window changed geometry between the tree walk and the capture): ground again for fresh markers")
		}
	}
	if shotErr != nil {
		// Tree-only salvage (D9): any inner file the failed
		// capture wrote is deleted before the elements are
		// salvaged; a cleanup failure fails the grounding
		// rather than leaving a screen copy behind silently.
		if note := discardOutcome(); note != "" {
			return failed("screenshot failed and its capture file could not be cleaned up%s", note)
		}
	}

	var img image.Image
	var imgW, imgH int
	if shotErr == nil {
		var err error
		img, _, err = image.Decode(bytes.NewReader(shotRes.Images[0].Data))
		if err != nil {
			return failed("cannot decode the captured image: %v%s", err, discardOutcome())
		}
		imgW, imgH = img.Bounds().Dx(), img.Bounds().Dy()
	} else {
		// Tree-only partial result (F-M2R-29): no image, so the
		// view bounds come from the tree's own windows.
		imgW, imgH = treeScreenBounds(tree)
	}

	// The grounded view's origin and size in screen pixels: the
	// region when given, else the whole capture. The screenshot
	// tool may have shrunk the image under the 2 MiB cap, so the
	// image-to-view scale is derived from the actual image
	// dimensions, never assumed to be 1.
	originX, originY := 0, 0
	viewW, viewH := imgW, imgH
	if a.Region != nil {
		originX, originY = a.Region.X, a.Region.Y
		viewW, viewH = a.Region.Width, a.Region.Height
	}
	scaleX := float64(imgW) / float64(viewW)
	scaleY := float64(imgH) / float64(viewH)
	scale := math.Min(scaleX, scaleY)

	// Filter the tree into the element list (design §4.3).
	// listTruncated is true when eligible elements were dropped
	// by the max_elements cap — disclosed in the summary
	// alongside the helper's own walk truncation, so a partial
	// list is never silent. Minimized windows (KWin) are dropped
	// with the hidden elements (F-M2R-21); the grounded view
	// bounds the off-screen-centre check. totalMatched counts
	// every element that passed all filters, past the cap
	// (F-M2R-25), so the provider knows how many were cut.
	elements, walked, totalMatched, listTruncated := filterGroundElements(tree, roleSet, a.Region, maxElements, originX, originY, viewW, viewH, kwinMinimizedWindowIndexes(tree, kwin))

	now := t.now()
	summary := buildGroundSummary(tree, elements, walked, totalMatched, listTruncated, correction, a.Region, originX, originY, viewW, viewH, imgW, imgH, scale, now, walkTime, treeAge, geometryVerified)
	summary.SensitiveCheck = sensitiveCheck
	// Focused window: the AT-SPI tree's focused window first
	// (it sees native Wayland windows); then the KWin active
	// window (F-M2R-37 — AT-SPI never sets FOCUSED live, so every
	// summary showed focused_window null even with Firefox
	// active); fall back to the screenshot tool's xdotool value.
	// The KWin leg's title comes from the AT-SPI window matched
	// to the active KWin window (F-M2R-15: KWin reports no
	// titles); the app is the KWin resource class.
	if tree != nil && tree.FocusedWindow != nil && tree.FocusedWindow.Title != "" {
		summary.FocusedWindow = &groundWindowRef{Title: tree.FocusedWindow.Title, App: tree.FocusedWindow.App}
	} else if title, app, ok := kwinActiveWindowRef(tree, kwin); ok {
		summary.FocusedWindow = &groundWindowRef{Title: title, App: app}
	} else if shotSummary.FocusedWindow != "" {
		summary.FocusedWindow = &groundWindowRef{Title: shotSummary.FocusedWindow}
	}
	// Summary title/app gate (contract D10 ground leg): a
	// focused sensitive title discards + deletes (never
	// omit-and-send — the title bar is in the pixels); a
	// windows-list sensitive title is omitted with its app only
	// when proven minimized/out-of-region, else discard; app
	// strings capped. Defence in depth behind the union, same
	// verdict, never a weaker one.
	if cat := gateGroundSummary(&summary, tree, kwin, a.Region, x11Session, nonPlasma); cat != "" {
		return postDiscard("denied", "this screen shows a %s: I will not capture, ground or describe it", cat)
	}

	// The registered elements carry their window's geometry
	// (F-M2R-8): the input tool refuses the click when that
	// window has moved or resized since the grounding. The
	// tree's windows are KWin-corrected by now, so the binding
	// is on compositor truth, not window-relative coordinates.
	// Computed here so the tree-only partial path above
	// registers the same binding.
	elemWindows := map[int]WindowGeometry{}
	if tree != nil {
		for i, el := range elements {
			if el.Win == nil {
				continue
			}
			wi := *el.Win
			if wi < 0 || wi >= len(tree.Windows) {
				continue
			}
			w := tree.Windows[wi]
			// Binding app stays raw (s4 review P3): input's
			// current list carries the raw app and equality is
			// whole-struct, so a capped binding false-refuses
			// long/control-char apps. Cap only where echoed
			// (geometry error, summary gate).
			elemWindows[i+1] = WindowGeometry{App: w.App, X: w.X, Y: w.Y, W: w.W, H: w.H}
		}
	}

	if shotErr != nil {
		// Tree-only partial result (F-M2R-29): the elements
		// survived even though the screenshot failed. The
		// snapshot is registered like a full grounding — the
		// input tool clicks registered centres, which need no
		// image — and the summary names the failure so the
		// provider never mistakes the partial result for a
		// complete grounding. The registration carries the same
		// chat binding and window geometries (F-A23W2-19 /
		// F-M2R-8) as the full path, so a click from the partial
		// grounding is validated the same way.
		summary.ScreenshotError = shotErr.Error()
		if mainModelBlind(ctx) {
			summary.VisionRoute = "none"
			if t.aux.available() {
				// The route exists; the capture failure is
				// the blocker, not missing aux config.
				summary.VisionRouteDetail = "capture-failed-aux-unreached"
				summary.AuxProvider = t.aux.Provider
				summary.AuxModel = t.aux.Model
			} else {
				summary.VisionRouteDetail = "no-aux-configured"
			}
		} else {
			summary.VisionRoute = "main"
		}
		// Snapshot registration AFTER summary marshal succeeds
		// (D9): a marshal failure must not leave a clickable
		// snapshot for a result never returned.
		text, err := json.Marshal(summary)
		if err != nil {
			return failed("cannot encode the grounding summary: %v", err)
		}
		groundSnapshots.register(summary.SnapshotID, chatIDFromContext(ctx), now, summary.Elements, elemWindows)
		return ToolResult{Text: string(text)}, nil
	}

	// Draw the numbered markers on the captured image.
	annotated := drawMarkers(img, summary.Elements, originX, originY, scaleX, scaleY)
	encoded, err := encodeJPEG(annotated, 85)
	if err != nil {
		return failed("cannot encode the marked image: %v%s", err, discardOutcome())
	}
	// Shrink loop (same shape as the screenshot tool's): markers
	// scale with the image, so relative alignment survives.
	for attempt := 0; len(encoded) > MaxImageBytes && attempt < screenshotMaxScaleTries; attempt++ {
		if attempt < 2 {
			encoded, err = encodeJPEG(annotated, 70-15*attempt)
			if err != nil {
				return failed("cannot encode the marked image: %v%s", err, discardOutcome())
			}
			continue
		}
		annotated = scaleImage(annotated, 0.5)
		encoded, err = encodeJPEG(annotated, 85)
		if err != nil {
			return failed("cannot encode the marked image: %v%s", err, discardOutcome())
		}
	}
	if len(encoded) > MaxImageBytes {
		return failed("marked image is %d bytes even after shrinking, over the %d-byte cap%s", len(encoded), MaxImageBytes, discardOutcome())
	}

	// The provider may click an element from this grounding
	// immediately, and the registry is what makes that click
	// valid. Registration is what the last-3 eviction applies
	// to — a 4th grounding evicts the oldest snapshot. The
	// registered elements carry their centres, so the input
	// tool clicks the registry's centre, never a model-typed
	// coordinate. The snapshot is bound to this turn's chat
	// (F-A23W2-19): a click from any other chat refuses, even
	// on an id collision.
	// Snapshot registration after summary marshal (D9), before
	// return: a marshal failure deletes the inner file and
	// leaves no clickable snapshot for a result never returned.
	register := func() {
		groundSnapshots.register(summary.SnapshotID, chatIDFromContext(ctx), now, summary.Elements, elemWindows)
	}
	if !mainModelBlind(ctx) {
		summary.VisionRoute = "main"
		text, err := json.Marshal(summary)
		if err != nil {
			return failed("cannot encode the grounding summary: %v%s", err, discardOutcome())
		}
		register()
		return ToolResult{
			Text:   string(text),
			Images: []ToolImage{{Data: encoded, MIMEType: "image/jpeg"}},
		}, nil
	}
	if !t.aux.available() {
		// Text elements only: coordinates stay usable, no image
		// bytes reach the text-only model or history.
		summary.VisionRoute = "none"
		summary.VisionRouteDetail = "no-aux-configured"
		text, err := json.Marshal(summary)
		if err != nil {
			return failed("cannot encode the grounding summary: %v%s", err, discardOutcome())
		}
		register()
		return ToolResult{Text: string(text)}, nil
	}
	summary.VisionRoute = "aux"
	// Aux describe runs on the parent context: ground's capture
	// budget must not strangle a model call.
	desc, usage, served, derr := describeWithAux(parentCtx, t.aux, encoded, "image/jpeg", groundDescribePrompt)
	summary.AuxProvider = served.Provider
	summary.AuxModel = served.Model
	if derr != nil {
		// Not typed Failed (unlike screenshot): the element tree
		// and snapshot — ground's primary payload — still reach
		// the model and stay clickable; only the supplementary
		// description is missing.
		summary.DescriptionError = derr.Error()
	} else {
		summary.Description = desc
	}
	text, err := json.Marshal(summary)
	if err != nil {
		return failed("cannot encode the grounding summary: %v%s", err, discardOutcome())
	}
	register()
	return ToolResult{Text: string(text), Usage: usage}, nil
}

// probeHelper reports whether the AT-SPI backend is present: a
// python3 binary plus an importable gi.Atspi. It runs at every
// Execute start and is never cached. The import does NOT call
// Atspi.init() — that happens in the helper run itself, under the
// helper timeout — so the probe stays fast and cannot hang on a
// session without a registry.
func (t *groundTool) probeHelper(ctx context.Context) bool {
	if _, err := t.lookPath("python3"); err != nil {
		return false
	}
	pctx, cancel := context.WithTimeout(ctx, groundHelperTimeout)
	defer cancel()
	_, err := t.execCmd(pctx, "python3", "-c", "import gi; gi.require_version('Atspi', '2.0'); from gi.repository import Atspi")
	return err == nil
}

// defaultWriteHelper writes the embedded AT-SPI helper to
// ~/.orion/ground-atspi-helper.py (0600, atomic temp+rename) and
// returns its path. An identical existing file is left untouched.
func (t *groundTool) defaultWriteHelper() (string, error) {
	return installEmbeddedHelper(t.homeDir, groundHelperFile, atspiHelperSource)
}

// defaultWriteKWinHelper writes the embedded KWin helper to
// ~/.orion/ground-kwin-helper.py (0600, atomic temp+rename) and
// returns its path. Same shape as defaultWriteHelper.
func (t *groundTool) defaultWriteKWinHelper() (string, error) {
	return installEmbeddedHelper(t.homeDir, groundKWinHelperFile, kwinHelperSource)
}

// installEmbeddedHelper installs one embedded helper script under
// ~/.orion/ (0600, atomic temp+rename) and returns its path. An
// identical existing file is left untouched. It is the shared
// installer for ground's and input's helpers (input_kwin.py),
// so the install semantics cannot drift between the two tools.
func installEmbeddedHelper(homeDir func() (string, error), file, source string) (string, error) {
	home, err := homeDir()
	if err != nil || home == "" {
		return "", fmt.Errorf("cannot determine the home directory: %v", err)
	}
	dir := filepath.Join(home, ".orion")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", fmt.Errorf("cannot create %s: %v", dir, err)
	}
	path := filepath.Join(dir, file)
	// Bounded compare-read (statecap19 r267): plain os.ReadFile
	// blocked forever on a FIFO at the helper path and loaded
	// an arbitrarily large file only to compare it. An
	// identical file is exactly len(source) bytes, so that is
	// the cap; FIFO/oversize/different all take the existing
	// reinstall leg (atomic rename replaces them).
	if cur, err := readRegularFileBounded(path, int64(len(source))); err == nil && string(cur) == source {
		return path, nil
	}
	tmp, err := os.CreateTemp(dir, "ground-helper-*")
	if err != nil {
		return "", fmt.Errorf("cannot stage the helper %s: %v", file, err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.WriteString(source); err != nil {
		tmp.Close()
		return "", fmt.Errorf("cannot write the helper %s: %v", file, err)
	}
	// statecap28 r277: chmod via the held fd, never the path —
	// a symlink swapped onto tmpName after Close redirected
	// the path chmod onto its target.
	if err := tmp.Chmod(0600); err != nil {
		tmp.Close()
		return "", fmt.Errorf("cannot chmod the helper %s: %v", file, err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("cannot write the helper %s: %v", file, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return "", fmt.Errorf("cannot install the helper %s: %v", file, err)
	}
	return path, nil
}

// atspiTree probes the AT-SPI backend and runs the helper,
// returning the parsed tree and how long the probe + walk took
// (real wall clock — the tree's age is a staleness fact, never a
// fake-clock value). (nil, 0, nil) when the backend is missing —
// the caller degrades (ground: vision_only; input: xdotool
// fallback). Any helper failure (write, run, parse) is an error.
// Extracted from ExecuteResult so the input tool's
// sensitive-window check runs the same tree walk instead of a
// second, drifting copy of it.
func (t *groundTool) atspiTree(ctx context.Context) (*atspiOutput, time.Duration, error) {
	start := time.Now()
	if !t.probeHelper(ctx) {
		return nil, time.Since(start), nil
	}
	helperPath, err := t.writeHelper()
	if err != nil {
		return nil, time.Since(start), err
	}
	raw, err := t.runHelper(ctx, helperPath)
	if err != nil {
		return nil, time.Since(start), err
	}
	var out atspiOutput
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, time.Since(start), fmt.Errorf("AT-SPI helper output does not parse: %v", err)
	}
	return &out, time.Since(start), nil
}

// sameKWinGeometry reports whether two KWin window lists describe
// the same windows at the same geometries: the same multiset of
// (app class, frame geometry, client geometry, minimized). The
// active flag and the sensitive flag are excluded — either can
// change without anything moving. Used by the post-capture
// movement re-check (F-M2R-11): a window that moved, resized,
// opened, closed, minimized or restored between the walk and
// the capture makes the lists differ.
func sameKWinGeometry(a, b []kwinWindow) bool {
	if len(a) != len(b) {
		return false
	}
	key := func(w kwinWindow) string {
		return fmt.Sprintf("%s|%v|%v|%v", w.Class, w.FG, w.CG, w.Minimized)
	}
	counts := make(map[string]int, len(a))
	for _, w := range a {
		counts[key(w)]++
	}
	for _, w := range b {
		k := key(w)
		counts[k]--
		if counts[k] < 0 {
			return false
		}
	}
	return true
}

// kwinWindows runs the KWin helper once and returns the parsed
// window list. (nil, err) on any failure (write, run, parse) —
// where KWin is required (Wayland, Plasma or unknown desktop)
// the caller refuses the grounding on a nil list (P2-3); where
// it is not, the caller grounds uncorrected and partial.
func (t *groundTool) kwinWindows(ctx context.Context) ([]kwinWindow, error) {
	kwinPath, err := t.writeKWinHelper()
	if err != nil {
		return nil, err
	}
	raw, err := t.runKWinHelper(ctx, kwinPath)
	if err != nil {
		return nil, err
	}
	return parseKWinWindows(raw)
}

// kwinPrecheckCache memoises kwinPrecheckUncached per process,
// keyed on the session environment it reads (F-M2R-26): the
// session type and desktop never change under a running daemon,
// so the check is effectively computed once — but the key keeps
// tests (which change the environment per case) honest instead
// of freezing the first answer process-wide.
var (
	kwinPrecheckCacheMu sync.Mutex
	kwinPrecheckCache   = map[string]bool{}
)

// kwinPrecheck reports whether a KWin query can possibly
// succeed on this session. KWin is the KDE Plasma compositor:
// on an X11 session AT-SPI coordinates are already absolute (no
// correction exists to measure), and on a KNOWN non-Plasma
// desktop org.kde.KWin never answers — both cases used to pay
// for a helper spawn plus a D-Bus round trip on every
// grounding. The check reads only environment (no spawn, no
// D-Bus), and an unknown session or desktop attempts the query:
// a failed helper is still the fail-safe path, so the pre-check
// never blocks a session it cannot classify.
func kwinPrecheck() bool {
	key := strings.Join([]string{
		os.Getenv("XDG_SESSION_TYPE"),
		os.Getenv("XDG_CURRENT_DESKTOP"),
	}, "\x00")
	kwinPrecheckCacheMu.Lock()
	if v, ok := kwinPrecheckCache[key]; ok {
		kwinPrecheckCacheMu.Unlock()
		return v
	}
	kwinPrecheckCacheMu.Unlock()
	v := kwinPrecheckUncached()
	kwinPrecheckCacheMu.Lock()
	kwinPrecheckCache[key] = v
	kwinPrecheckCacheMu.Unlock()
	return v
}

// kwinPrecheckUncached is the uncached pre-check (see
// kwinPrecheck): false on X11 sessions and on KNOWN non-Plasma
// desktops (desktopKind — the same classification screenshot
// uses), true otherwise. An unclassifiable desktop (empty or
// unrecognised XDG_CURRENT_DESKTOP) is queried, never skipped
// (M-J1 fix round 2, P2-3): it may be Plasma with a stripped
// env, and skipping was the leak.
func kwinPrecheckUncached() bool {
	if strings.EqualFold(strings.TrimSpace(os.Getenv("XDG_SESSION_TYPE")), "x11") {
		return false
	}
	return desktopKind(os.Getenv("XDG_CURRENT_DESKTOP")) != "non-plasma"
}

// defaultRunHelper runs the helper with the depth/node caps and
// the helper timeout, and returns its stdout. Any failure (exit
// code, timeout, empty output) is an error — the caller degrades
// to vision_only.
func (t *groundTool) defaultRunHelper(ctx context.Context, helperPath string) ([]byte, error) {
	out, err := runHelperProcess(ctx, "python3", []string{helperPath,
		strconv.Itoa(groundMaxDepth), strconv.Itoa(groundMaxNodes)}, groundHelperTimeout)
	if err != nil {
		return nil, fmt.Errorf("AT-SPI helper failed: %v", err)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("AT-SPI helper produced no output")
	}
	return out, nil
}

// defaultRunKWinHelper runs the KWin helper with the KWin timeout
// and returns its stdout. Any failure (exit code, timeout, empty
// output) is an error — the caller grounds uncorrected. The
// sensitive substrings travel as argv so the helper's KWin script
// can run the sensitive check itself (F-M2R-15: titles never
// leave KWin — only the matched pattern does).
func (t *groundTool) defaultRunKWinHelper(ctx context.Context, helperPath string) ([]byte, error) {
	// The sensitive substrings travel as argv so the helper's
	// KWin script can run the sensitive check itself (F-M2R-15:
	// titles never leave KWin — only the matched pattern does).
	out, err := runHelperProcess(ctx, "python3", append([]string{helperPath}, sensitiveWindowTitles...), groundKWinTimeout())
	if err != nil {
		return nil, fmt.Errorf("KWin helper failed: %v", err)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("KWin helper produced no output")
	}
	return out, nil
}

// runHelperProcess runs name with args under timeout in its own
// process group, returning stdout. Any failure (start error,
// non-zero exit, timeout) is an error carrying the stderr text.
// On timeout the whole process GROUP is killed (F-M2R-24): the
// KWin helper spawns journalctl, and killing only the helper
// would orphan the in-flight journalctl child for up to its own
// timeout. The group kill is safe for helpers that spawn no
// children (killing an empty group is a no-op).
func runHelperProcess(ctx context.Context, name string, args []string, timeout time.Duration) ([]byte, error) {
	hctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	// groundpath1234: resolve against the helper env's PATH
	// (~/.local/bin guaranteed), not the daemon PATH — a
	// user-installed python3 was "not found" although
	// shell_exec finds the same bare name. Slash names keep
	// exec.LookPath semantics via lookPathInEnv1227.
	env := helperEnv1234()
	path, err := lookPathInEnv1227(name, env)
	if err != nil {
		return nil, fmt.Errorf("cannot start %s: %v", name, err)
	}
	cmd := exec.Command(path, args...)
	// Scrubbed env (audit P1-3/P2-5): the helper needs the
	// desktop session (DISPLAY/WAYLAND_DISPLAY/XDG_RUNTIME_DIR
	// survive scrubEnv; DBUS_SESSION_BUS_ADDRESS is kept by name,
	// r254) but never the daemon's credentials. r549:
	// discovered session vars fill what the daemon env lacked
	// (sessionenv549.go). env is that plus the groundpath1234
	// ~/.local/bin PATH guarantee above.
	cmd.Env = env
	launchargs.Group(cmd)
	// Stdout capped too (r321b): it was a bare bytes.Buffer, so
	// a spewing helper buffered unbounded in the daemon for the
	// full timeout. cappedWriter discards past the cap; the
	// exceeded flag refuses the result below.
	stdoutBuf := &bytes.Buffer{}
	stdout := &cappedWriter{buf: stdoutBuf, limit: groundHelperMaxOutput}
	// Stderr rides inside the error the model reads; cap its
	// capture (M-G2) so a spewing helper cannot buffer unbounded
	// text in memory before the registry cap ever sees it.
	stderrBuf := &bytes.Buffer{}
	stderr := &cappedWriter{buf: stderrBuf, limit: 16 * 1024}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	// r326 same class as launchRunQueryMode: an exit-first
	// pipe-holding grandchild blocked Wait on pipe EOF until
	// the full helper timeout, and a pipe-detached one was
	// orphaned when Wait returned. WaitDelay bounds the pipe
	// wait at 2s after the child exits; the group is killed
	// unconditionally before every return below (ESRCH-safe).
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("cannot start %s: %v", name, err)
	}
	killGroup := func() {
		if cmd.Process != nil {
			// Negative pid = the whole process group.
			_ = launchargs.Signal(-cmd.Process.Pid, syscall.SIGKILL)
		}
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-hctx.Done():
		killGroup()
		<-done
		killGroup()
		return nil, fmt.Errorf("timed out after %v", timeout)
	case err := <-done:
		killGroup()
		if err != nil {
			stderrText, _, _ := stderr.snapshot()
			return nil, fmt.Errorf("%v (stderr: %s)", err, strings.TrimSpace(stderrText))
		}
		if _, exceeded, total := stdout.snapshot(); exceeded {
			return nil, fmt.Errorf("helper output %d bytes exceeds %d-byte cap; refusing truncated result", total, groundHelperMaxOutput)
		}
		return stdoutBuf.Bytes(), nil
	}
}

// checkRateLimit enforces the min-interval (per tool instance)
// and the per-turn + per-hour limits (the SHARED capture budget,
// F-A23W2-14; lifted in full mode, P0-8) and records the call.
// The budget refusal is wrapped in ground's own message naming
// the actual limit for the mode ("at most 15 groundings per
// turn" default, 150 full).
func (t *groundTool) checkRateLimit() error {
	_, err := t.checkRateLimitFor(context.Background())
	return err
}
func (t *groundTool) checkRateLimitFor(ctx context.Context) (func(), error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	if !t.lastCall.IsZero() && now.Sub(t.lastCall) < groundMinInterval {
		return nil, fmt.Errorf("ground rate limit: at most one grounding per second (last grounding %v ago)", now.Sub(t.lastCall).Round(time.Millisecond))
	}
	maxPerTurn, maxPerHour := captureLimits(t.mode)
	refund, err := t.budget.ChargeFor(ctx, now, maxPerTurn, maxPerHour)
	if err != nil {
		if errors.Is(err, errCaptureBudgetTurn) {
			return nil, fmt.Errorf("ground rate limit: at most %d groundings per turn", maxPerTurn)
		}
		return nil, fmt.Errorf("ground rate limit: at most %d groundings per hour", maxPerHour)
	}
	t.lastCall = now
	return refund, nil
}

// gateGroundSummary is the D10 summary title/app gate. It
// returns a refusal category when the summary must not be sent
// (focused sensitive title — never proven excluded — or a
// windows-list sensitive title without exclusion proof); the
// caller discards + deletes. A proven-excluded sensitive
// window's title AND app are omitted and its correction entry
// dropped, so the omission cannot leak the presence it
// protects. Remaining app strings are capped (capAppName).
func gateGroundSummary(summary *groundSummary, tree *atspiOutput, kwin []kwinWindow, reg *region, x11Session, nonPlasma bool) string {
	if summary.FocusedWindow != nil {
		if TitleLooksSensitive(summary.FocusedWindow.Title) {
			return SensitiveTitleCategory(summary.FocusedWindow.Title)
		}
		summary.FocusedWindow.App = capAppName(summary.FocusedWindow.App)
	}
	omitted := map[int]bool{}
	if tree != nil {
		for i, w := range tree.Windows {
			if i >= len(summary.Windows) {
				break
			}
			if TitleLooksSensitive(w.Title) {
				if !windowProvenExcluded(tree, i, kwin, reg, x11Session, nonPlasma) {
					return SensitiveTitleCategory(w.Title)
				}
				summary.Windows[i].Title = ""
				summary.Windows[i].App = ""
				omitted[i] = true
				continue
			}
			summary.Windows[i].App = capAppName(summary.Windows[i].App)
		}
	}
	if summary.Correction != nil {
		kept := summary.Correction.Windows[:0]
		for _, shift := range summary.Correction.Windows {
			if omitted[shift.win] {
				continue
			}
			shift.App = capAppName(shift.App)
			kept = append(kept, shift)
		}
		summary.Correction.Windows = kept
	}
	return ""
}

// buildGroundSummary numbers the filtered elements (ids from 1,
// in tree order) and assembles the summary: centres, centres
// relative to the grounded view (centre_norm, 0-1000, clamped),
// coverage, and the truncation disclosure. Shared by the full
// path (with image) and the tree-only partial path (F-M2R-29) so
// the two can never drift apart on what a grounding reports.
// It also carries the F-M2R-11 staleness fields (walk/age/
// geometry-verified) and the per-window table (F-A23-W4-1 /
// F-M2R-12): truncated is the list cap alone, and the reported
// Truncated ORs it with the helper's walk truncation.
func buildGroundSummary(tree *atspiOutput, elements []atspiElement, walked, totalMatched int, truncated bool, correction *groundCorrection, region *region, originX, originY, viewW, viewH, imgW, imgH int, scale float64, now time.Time, walkTime, treeAge time.Duration, geometryVerified bool) groundSummary {
	summary := groundSummary{
		SnapshotID:       newSnapshotID(now),
		TakenAt:          now.Format(time.RFC3339),
		Screen:           groundScreen{Width: imgW, Height: imgH, Scale: scale},
		Region:           region,
		Elements:         []groundElement{},
		WalkedNodes:      walked,
		Correction:       correction,
		TotalMatched:     totalMatched,
		Truncated:        truncated,
		TreeWalkMs:       walkTime.Milliseconds(),
		TreeAgeMs:        treeAge.Milliseconds(),
		GeometryVerified: geometryVerified,
	}
	if tree != nil {
		summary.Coverage = "grounded"
		summary.ShowingUnknown = tree.ShowingUnknown
		// Walk truncation (any window's node budget ran out)
		// or list truncation (the element cap dropped eligible
		// elements): either way the provider must be told the
		// list is partial. The per-window table below names
		// which window was cut short.
		summary.Truncated = tree.Truncated || truncated
		if len(tree.Windows) > 0 {
			perWin := make([]int, len(tree.Windows))
			for _, el := range elements {
				if el.Win != nil && *el.Win >= 0 && *el.Win < len(perWin) {
					perWin[*el.Win]++
				}
			}
			for i, w := range tree.Windows {
				summary.Windows = append(summary.Windows, groundWindowSummary{
					Title: w.Title, App: w.App, Elements: perWin[i],
					WalkedNodes: w.Walked, Truncated: w.Truncated,
				})
			}
		}
	} else {
		summary.Coverage = "vision_only"
	}
	for i, el := range elements {
		id := i + 1
		cx, cy := el.X+el.W/2, el.Y+el.H/2
		summary.Elements = append(summary.Elements, groundElement{
			ID:     id,
			Role:   el.Role,
			Name:   el.Name,
			Box:    groundBox{X: el.X, Y: el.Y, W: el.W, H: el.H},
			Centre: groundPoint{X: cx, Y: cy},
			CentreNorm: groundPoint{
				X: clampNorm((cx - originX) * 1000 / viewW),
				Y: clampNorm((cy - originY) * 1000 / viewH),
			},
		})
	}
	capGroundSummaryBytes(&summary, elements)
	return summary
}

// capGroundSummaryBytes trims trailing elements until the
// marshaled summary fits groundSummaryMaxBytes (minus the
// reserve for fields set later), disclosing the cut via
// Truncated and keeping the per-window counts in agreement with
// the listed elements. Trimming here — before snapshot
// registration and marker drawing — keeps registry, markers and
// summary identical. Round-robin order means the tail cut stays
// roughly window-fair. total_matched still reports every
// eligible element.
func capGroundSummaryBytes(summary *groundSummary, elements []atspiElement) {
	for len(summary.Elements) > 0 {
		raw, err := json.Marshal(summary)
		if err != nil || len(raw) <= groundSummaryMaxBytes-512 {
			break
		}
		summary.Elements = summary.Elements[:len(summary.Elements)-1]
		summary.Truncated = true
	}
	// Recompute per-window listed counts after any trim.
	if len(summary.Windows) > 0 {
		perWin := make([]int, len(summary.Windows))
		for _, el := range elements[:len(summary.Elements)] {
			if el.Win != nil && *el.Win >= 0 && *el.Win < len(perWin) {
				perWin[*el.Win]++
			}
		}
		for i := range summary.Windows {
			summary.Windows[i].Elements = perWin[i]
		}
	}
}

// treeScreenBounds returns the union of the tree's window boxes
// (F-M2R-29): with no screenshot there is no image to measure,
// so the windows themselves bound the view centre_norm is
// relative to. Falls back to 1920x1080 when the tree has no
// usable window box.
func treeScreenBounds(tree *atspiOutput) (int, int) {
	maxX, maxY := 0, 0
	if tree != nil {
		for _, w := range tree.Windows {
			if w.W > 0 && w.H > 0 && w.X >= 0 && w.Y >= 0 {
				if w.X+w.W > maxX {
					maxX = w.X + w.W
				}
				if w.Y+w.H > maxY {
					maxY = w.Y + w.H
				}
			}
		}
	}
	if maxX <= 0 || maxY <= 0 {
		return 1920, 1080
	}
	return maxX, maxY
}

// filterGroundElements applies the design §4.3 filters to the
// tree, capped at maxElements. A nil tree yields no elements
// (vision_only). Returns the kept elements, the walked node
// count, the total number of elements that passed every filter
// (F-M2R-25 — counted past the cap, so the provider knows how
// many were cut), and whether the element list itself was
// truncated by the maxElements cap (eligible elements dropped
// — a second truncation source beside the helper's node budget,
// disclosed the same way by the caller).
//
// Selection is window-fair (F-A23-W4-1 / F-M2R-12): the old code
// took the first maxElements in tree order, so one window's
// flood starved every later window out of the list — live, the
// first Firefox window's 61 elements filled the list and the
// second window's "Sign in" never appeared. Eligible elements
// are now grouped by window and picked round-robin, starting
// with the focused window's group, so every window gets a
// share of the list. Elements with no window tag (older helper
// output) form a single group in tree order, which keeps the
// old behaviour for untagged trees.
//
// viewX/viewY/viewW/viewH are the grounded view's origin and
// dimensions in screen pixels, with the view origin at (0,0)
// for a full-screen capture or the region origin for a zoomed
// capture: an element whose CENTRE lies outside the view cannot
// be seen or clicked from it, so it is dropped (F-M2R-21 — the
// old filter only rejected x<0 || y<0, so off-screen-right
// elements passed and their centre_norm exceeded 1000). A zero
// view (0x0) disables the check. minimizedWins is the set of
// AT-SPI window indexes KWin reports as minimized: their
// elements report SHOWING=true but are not clickable, so they
// are dropped too. Occlusion by another window and other
// virtual desktops still cannot be detected from the signals
// available here (KWin reports no stacking or desktop per
// window) — that part of F-M2R-21 stays open.
func filterGroundElements(tree *atspiOutput, roleSet map[string]bool, region *region, maxElements int, viewX, viewY, viewW, viewH int, minimizedWins map[int]bool) ([]atspiElement, int, int, bool) {
	if tree == nil {
		return nil, 0, 0, false
	}
	// Filter first, preserving tree order, grouped by window.
	// Group key -1 is the untagged group (older helper output).
	groups := map[int][]atspiElement{}
	var groupOrder []int // window indices in first-appearance order
	add := func(win int, el atspiElement) {
		if _, ok := groups[win]; !ok {
			groupOrder = append(groupOrder, win)
		}
		groups[win] = append(groups[win], el)
	}
	for _, el := range tree.Elements {
		if !roleSet[el.Role] {
			continue
		}
		// Hidden elements: AT-SPI keeps closed popups' nodes in
		// the tree (calendar days, session buttons), and without
		// this filter they exhaust the max_elements cap before
		// the focused app's elements are reached (live 2026-11-15
		// 20:26: 60/60 listed were hidden plasmashell elements).
		// SHOWING separates visible from hidden cleanly (probe
		// 2026-11-15 20:27: 7/7). A missing signal (nil) is kept —
		// but counted in tree.ShowingUnknown (F-M2R-21), so the
		// summary says how many elements were kept unverified.
		if el.Showing != nil && !*el.Showing {
			continue
		}
		// Minimized window: not on screen, not clickable, even
		// though its elements report SHOWING=true (F-M2R-21).
		if el.Win != nil && minimizedWins[*el.Win] {
			continue
		}
		// Degenerate box: offscreen (-1,-1) or 1x1 placeholders
		// never reach the provider.
		if el.W <= 1 || el.H <= 1 || el.X < 0 || el.Y < 0 {
			continue
		}
		// Centre outside the grounded view: the element is
		// off-screen (right/bottom edge included — the old
		// filter only rejected negative coordinates) and its
		// centre_norm would exceed the documented 0-1000 range.
		cx, cy := el.X+el.W/2, el.Y+el.H/2
		if viewW > 0 && viewH > 0 && (cx < viewX || cx >= viewX+viewW || cy < viewY || cy >= viewY+viewH) {
			continue
		}
		// Region zoom: only elements whose centre lies inside
		// the region are listed.
		if region != nil {
			if cx < region.X || cx >= region.X+region.Width ||
				cy < region.Y || cy >= region.Y+region.Height {
				continue
			}
		}
		// Empty name -> the role is the name, never a guess.
		if strings.TrimSpace(el.Name) == "" {
			el.Name = el.Role
		}
		// Data minimisation (F-M2R-17): the model gets a label,
		// not the full accessible name — long names can carry
		// document titles or message text. Over the cap, cut to
		// 59 runes + "…" (runes, never bytes: no split UTF-8).
		el.Name = capElementName(el.Name)
		// Duplicate listing (F-M2R-36): the same control can be
		// reported twice (frame double-report — e.g. CSD buttons
		// at y≈20 and y≈29, or a launcher listed twice with the
		// same box). Same role+name with heavily overlapping
		// boxes is one element, not two: keep the larger box
		// (the visible control; the frame sliver is the smaller
		// slice). The check runs against the element's own
		// window group, before the round-robin pick, so a
		// duplicate takes neither a list slot nor a count
		// toward total_matched.
		winIdx := -1
		if el.Win != nil {
			winIdx = *el.Win
		}
		if dup := findGroundDuplicate(groups[winIdx], el); dup >= 0 {
			if el.W*el.H > groups[winIdx][dup].W*groups[winIdx][dup].H {
				groups[winIdx][dup] = el
			}
			continue
		}
		if el.Win == nil {
			add(-1, el)
			continue
		}
		add(*el.Win, el)
	}
	// Group order: the focused window's group first, then the
	// rest in first-appearance order, the untagged group last.
	// The focused flag is a best-effort hint (live it once
	// reported false for the active window), so a missing flag
	// just falls back to appearance order.
	focusedIdx := -2 // -1 is the untagged group; -2 means none
	for i, w := range tree.Windows {
		if w.Focused {
			focusedIdx = i
			break
		}
	}
	ordered := []int{}
	if _, ok := groups[focusedIdx]; ok {
		ordered = append(ordered, focusedIdx)
	}
	for _, g := range groupOrder {
		if g != focusedIdx && g != -1 {
			ordered = append(ordered, g)
		}
	}
	if _, ok := groups[-1]; ok {
		ordered = append(ordered, -1)
	}
	eligible := 0
	for _, g := range ordered {
		eligible += len(groups[g])
	}
	// Round-robin: one element per group per pass, until the
	// cap or the eligible pool runs out. totalMatched is every
	// element that passed all filters (F-M2R-25), counted past
	// the cap; the list is truncated when eligible exceeds kept.
	kept := []atspiElement{}
	pos := make(map[int]int, len(ordered))
	for len(kept) < maxElements && len(kept) < eligible {
		progressed := false
		for _, g := range ordered {
			if len(kept) >= maxElements {
				break
			}
			list := groups[g]
			if pos[g] < len(list) {
				kept = append(kept, list[pos[g]])
				pos[g]++
				progressed = true
			}
		}
		if !progressed {
			break
		}
	}
	return kept, tree.WalkedNodes, eligible, eligible > len(kept)
}

// findGroundDuplicate returns the index in kept of an element
// that is the same control as el — same role and name, with boxes
// overlapping by at least half the smaller box's area — or -1.
// Adjacent distinct controls do not overlap at all, so the
// threshold only fires on double-reports of one control.
func findGroundDuplicate(kept []atspiElement, el atspiElement) int {
	for i, k := range kept {
		if k.Role != el.Role || k.Name != el.Name {
			continue
		}
		ix0 := max(k.X, el.X)
		iy0 := max(k.Y, el.Y)
		ix1 := min(k.X+k.W, el.X+el.W)
		iy1 := min(k.Y+k.H, el.Y+el.H)
		if ix1 <= ix0 || iy1 <= iy0 {
			continue
		}
		inter := (ix1 - ix0) * (iy1 - iy0)
		smaller := min(k.W*k.H, el.W*el.H)
		if smaller > 0 && inter*2 >= smaller {
			return i
		}
	}
	return -1
}

// clampNorm clamps a centre_norm coordinate to the documented
// 0-1000 range (F-M2R-21): the filter above drops elements whose
// centre is off-screen, but the clamp is defence in depth — a
// scaled or cropped view must never emit a norm above 1000.
func clampNorm(v int) int {
	if v < 0 {
		return 0
	}
	if v > 1000 {
		return 1000
	}
	return v
}

// newSnapshotID builds a unique snapshot id like
// "g-20261115-182033-7f3a91c4d2e8b506": a timestamp plus 8 random
// bytes (64-bit entropy, F-A23W2-19 — the old 2-byte suffix gave
// only 65,536 possibilities per second, so two chats grounding
// in the same second could collide and the registry's first
// match would serve the wrong chat's snapshot). Two groundings
// in the same second still differ.
func newSnapshotID(now time.Time) string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		// Randomness failing must not fail the grounding: fall
		// back to a nanosecond suffix, still unique per call.
		return fmt.Sprintf("g-%s-%d", now.Format("20060102-150405"), now.Nanosecond())
	}
	return fmt.Sprintf("g-%s-%s", now.Format("20060102-150405"), hex.EncodeToString(b[:]))
}

// --- markers (stdlib image/draw only) ---

// digitFont is a 5x7 bitmap font for the digits 0-9. Each digit is
// 7 rows of 5 bits (most significant bit left). The stdlib has no
// text rendering, so the marker numbers are drawn from this font.
var digitFont = [10][7]uint8{
	{0x0E, 0x11, 0x13, 0x15, 0x19, 0x11, 0x0E}, // 0
	{0x04, 0x0C, 0x04, 0x04, 0x04, 0x04, 0x0E}, // 1
	{0x0E, 0x11, 0x01, 0x06, 0x08, 0x10, 0x1F}, // 2
	{0x1F, 0x02, 0x04, 0x02, 0x01, 0x11, 0x0E}, // 3
	{0x02, 0x06, 0x0A, 0x12, 0x1F, 0x02, 0x02}, // 4
	{0x1F, 0x10, 0x1E, 0x01, 0x01, 0x11, 0x0E}, // 5
	{0x06, 0x08, 0x10, 0x1E, 0x11, 0x11, 0x0E}, // 6
	{0x1F, 0x01, 0x02, 0x04, 0x08, 0x08, 0x08}, // 7
	{0x0E, 0x11, 0x11, 0x0E, 0x11, 0x11, 0x0E}, // 8
	{0x0E, 0x11, 0x11, 0x0F, 0x01, 0x02, 0x0C}, // 9
}

const (
	markerPixel = 2 // each font pixel is a 2x2 block
	markerPad   = 3 // badge padding around the digits
)

var (
	markerBadgeColor  = color.RGBA{255, 255, 255, 255} // white badge
	markerBorderColor = color.RGBA{0, 0, 0, 255}       // black border + digits
)

// markerSize returns the badge width/height for a decimal number.
func markerSize(digits int) (w, h int) {
	w = digits*5*markerPixel + (digits-1)*markerPixel + 2*markerPad
	h = 7*markerPixel + 2*markerPad
	return w, h
}

// markerRect returns where the badge for element el goes in image
// coordinates: centred on the element's centre, clamped inside
// the element's box when the badge fits in it, else clamped to
// the image bounds. The badge's CENTRE is always the element's
// centre when the box holds it, so the number a provider reads
// sits on the element it names.
func markerRect(el groundElement, originX, originY int, scaleX, scaleY float64, imgW, imgH int) image.Rectangle {
	w, h := markerSize(len(strconv.Itoa(el.ID)))
	cx := int(float64(el.Centre.X-originX) * scaleX)
	cy := int(float64(el.Centre.Y-originY) * scaleY)
	x := cx - w/2
	y := cy - h/2
	// Clamp inside the element's box (in image coordinates) when
	// the badge fits — the marker must fall inside the box.
	bx0 := int(float64(el.Box.X-originX) * scaleX)
	by0 := int(float64(el.Box.Y-originY) * scaleY)
	bx1 := int(float64(el.Box.X+el.Box.W-originX) * scaleX)
	by1 := int(float64(el.Box.Y+el.Box.H-originY) * scaleY)
	if bx1-bx0 >= w && by1-by0 >= h {
		if x < bx0 {
			x = bx0
		}
		if x+w > bx1 {
			x = bx1 - w
		}
		if y < by0 {
			y = by0
		}
		if y+h > by1 {
			y = by1 - h
		}
	}
	// Always keep the badge on the image.
	if x < 0 {
		x = 0
	}
	if y < 0 {
		y = 0
	}
	if x+w > imgW {
		x = imgW - w
	}
	if y+h > imgH {
		y = imgH - h
	}
	return image.Rect(x, y, x+w, y+h)
}

// drawMarkers draws the numbered badges for elements onto a copy
// of img and returns it. Elements are drawn in id order; later
// badges may overlap earlier ones on crowded screens, but each
// badge's centre stays on its element.
func drawMarkers(img image.Image, elements []groundElement, originX, originY int, scaleX, scaleY float64) image.Image {
	dst := image.NewRGBA(img.Bounds())
	draw.Draw(dst, dst.Bounds(), img, img.Bounds().Min, draw.Src)
	imgW, imgH := dst.Bounds().Dx(), dst.Bounds().Dy()
	for _, el := range elements {
		r := markerRect(el, originX, originY, scaleX, scaleY, imgW, imgH)
		// Badge: white fill, 1px black border.
		draw.Draw(dst, r, &image.Uniform{markerBadgeColor}, image.Point{}, draw.Src)
		for x := r.Min.X; x < r.Max.X; x++ {
			dst.Set(x, r.Min.Y, markerBorderColor)
			dst.Set(x, r.Max.Y-1, markerBorderColor)
		}
		for y := r.Min.Y; y < r.Max.Y; y++ {
			dst.Set(r.Min.X, y, markerBorderColor)
			dst.Set(r.Max.X-1, y, markerBorderColor)
		}
		// Digits, left to right, 2x2 blocks.
		num := strconv.Itoa(el.ID)
		dx := r.Min.X + markerPad
		dy := r.Min.Y + markerPad
		for i, ch := range num {
			d := digitFont[ch-'0']
			ox := dx + i*(5*markerPixel+markerPixel)
			for row := 0; row < 7; row++ {
				for col := 0; col < 5; col++ {
					if d[row]&(1<<(4-col)) != 0 {
						for py := 0; py < markerPixel; py++ {
							for px := 0; px < markerPixel; px++ {
								dst.Set(ox+col*markerPixel+px, dy+row*markerPixel+py, markerBorderColor)
							}
						}
					}
				}
			}
		}
	}
	return dst
}
