package tools

// Shared sensitive-capture union (sensitive-capture slice 3,
// Nova r195; contract D8). One union function runs the
// pre-capture and post-capture verification for both capture
// tools: title sources (KWin Sens flags on Plasma, xdotool
// titles, active-window fallback), the AT-SPI content leg when
// a tree source is supplied (ground today, standalone
// screenshot from slice 5), and the screen-lock leg. Verdicts
// come from the session x pre x post matrix, not from either
// tool's ad-hoc branches.
//
// Every run produces a verification tuple (titleSource,
// content, lock). The label "ok" is exactly the full tuple
// (every-window, complete-reconciled, known-unlocked); any
// weaker tuple that proceeded is "partial". Post-capture, any
// component ranking lower than pre is a downgrade and the
// capture is discarded; a stronger post tuple never upgrades
// the label past pre. A hit at either leg refuses/discards
// regardless of tuple, naming the category only — never a
// title, app or element name.
//
// Residual race, stated plainly (contract D7): a sensitive
// window that appears after the post-check, or appears during
// capture and vanishes before it, can still be in the sent
// pixels. Closing that needs compositor cooperation that does
// not exist here; the window is bounded to capture+recheck
// duration.

import (
	"context"
)

// sessionClass is the contract's session classification, never
// XDG_SESSION_TYPE alone: X11 (WAYLAND_DISPLAY unset, DISPLAY
// set); Plasma (Wayland, desktop Plasma or unclassifiable —
// KWin required); NonPlasma (Wayland, known other desktop).
type sessionClass int

const (
	sessionX11 sessionClass = iota
	sessionPlasma
	sessionNonPlasma
)

// screenshotSessionClass classifies a screenshot session string
// ("x11"/"wayland" from sessionKindFrom) plus the desktop hint.
func screenshotSessionClass(session string, getenv func(string) string) sessionClass {
	if session != "wayland" {
		return sessionX11
	}
	if desktopKind(getenv("XDG_CURRENT_DESKTOP")) == "non-plasma" {
		return sessionNonPlasma
	}
	return sessionPlasma
}

// Tuple component ranks (contract §3): total orders, higher is
// stronger verification.
const (
	titleNone       = 0 // no title source answered (NonPlasma silent)
	titleActiveOnly = 1 // one focused title
	titleAdvisory   = 2 // full xdotool list, XWayland-only (NonPlasma)
	titleEvery      = 3 // KWin list, or xdotool list on X11
)
const (
	contentAbsent             = 0 // no AT-SPI walk ran
	contentPresentIncomplete  = 1 // tree present, not complete-reconciled
	contentCompleteReconciled = 2
)
const (
	lockRankUnknown = 0
	lockRankKnown   = 1
)

// sensitiveTuple is one union run's verification strength.
type sensitiveTuple struct {
	title   int
	content int
	lock    int
}

// label is the D4 tuple label: "ok" only for the full tuple.
func (t sensitiveTuple) label() string {
	if t.title == titleEvery && t.content == contentCompleteReconciled &&
		t.lock == lockRankKnown {
		return "ok"
	}
	return "partial"
}

// downgradedBy reports whether post ranks lower than pre on any
// component. Equal rank is not a downgrade.
func (t sensitiveTuple) downgradedBy(post sensitiveTuple) bool {
	return post.title < t.title || post.content < t.content ||
		post.lock < t.lock
}

// sensitiveUnionResult is one union run's typed outcome: the
// tuple, a category on hit, an unavailable detail when a
// required source failed, the lock/cancel state, and the raw
// source results callers need for exclusion proofs (the KWin
// list — exclusion without it is forbidden — xdotool titles on
// X11, and the tree). Failure reasons never carry titles/names.
type sensitiveUnionResult struct {
	tuple         sensitiveTuple
	category      string // sensitive hit, category only
	unavailable   string // required source failed; caller refuses/discards
	locked        bool
	cancelled     bool // parent ctx cancelled/deadline during the run
	kwin          []kwinWindow
	xdotoolTitles []string // X11 list when it answered, else nil
	tree          *atspiOutput
}

func (r sensitiveUnionResult) label() string { return r.tuple.label() }

// sensitiveUnionSources are the union's seams. tree may be nil
// (no content leg — standalone screenshot until slice 5);
// region is the capture region for content exclusion proofs.
// xdotoolWhenKWin keeps screenshot's refusal-only xdotool hit
// check alongside a clean KWin list (D8 matrix screenshot leg).
// On X11 the xdotool leg always runs regardless of this flag:
// xdotool is the X11 title source and optional KWin there is
// supplementary only (s4 review P2). correctTree, when set,
// runs on the acquired tree with this run's KWin list before
// the title/content legs (slice 4): ground applies KWin
// geometry offsets there, so the Plasma region-exclusion proof
// reads corrected boxes exactly as the pre-union ground path
// did.
type sensitiveUnionSources struct {
	class        sessionClass
	kwinWindows  func(ctx context.Context) ([]kwinWindow, error)
	windowTitles func(ctx context.Context) ([]string, error)
	activeWindow func(ctx context.Context) (string, error)
	screenLocked func(ctx context.Context) (locked bool, checked bool)
	tree         func(ctx context.Context) *atspiOutput
	correctTree  func(tree *atspiOutput, kwin []kwinWindow)
	// kwinOptional (slice 4): ground on X11 with a KWin-capable
	// desktop (precheck true) still queries KWin for geometry
	// correction / minimized proof / Sens flags, as it did
	// pre-union; failure there costs nothing (xdotool is the
	// X11 every-window source), unlike Plasma where KWin
	// failure is unavailable. Success there is supplementary
	// only: it never supplies the X11 title rank and never
	// replaces the xdotool leg (s4 review P2). Screenshot
	// never sets it.
	kwinOptional    bool
	region          *region
	xdotoolWhenKWin bool
}

// runSensitiveUnion acquires the sources in cheap-first order
// (KWin, xdotool/active, tree, lock) and applies the D8
// pre-capture matrix. The same function re-run post-capture is
// the post matrix's input; the caller compares tuples.
//
// Matrix rows (hit on any leg => category):
//   - Plasma: KWin failure/malformed => unavailable (fail
//     closed, never a silent downgrade to XWayland-only); KWin
//     clean => every-window, plus the refusal-only xdotool hit
//     check when xdotoolWhenKWin (its failure costs nothing —
//     KWin saw every window).
//   - X11: xdotool list clean => every-window; list failure +
//     active clean => active-only; active sensitive => hit;
//     active unavailable => unavailable. The xdotool leg always
//     runs on X11; optional KWin success there is supplementary
//     (Sens refusal, correction/minimized/geometry) and neither
//     supplies title rank nor makes an xdotool failure costless,
//     so a pre-xdotool/post-KWin-only switch downgrades.
//   - NonPlasma: xdotool list clean => advisory; list failure +
//     active clean => active-only; active sensitive => hit;
//     both silent => none (the normal native-Wayland shape —
//     proceed honestly labelled, portal/GNOME policy).
//   - Content: tree titles + credential elements refuse unless
//     proven excluded (D1); completeness+reconciliation rank
//     the content component.
//   - Lock: locked is reported for the caller's failed-kind
//     refusal/discard; lock-unknown caps the tuple at partial.
//
// withPriorLockEvidence merges an earlier lock probe (the
// caller's pre-union locked check) into the pre union's lock
// leg, retaining the strongest evidence: a prior known-unlocked
// result ranks the pre tuple known even when the union's own
// probe can no longer answer, so a known->unknown transition
// across capture is a downgrade discard instead of comparing
// unknown==unknown and leaking a possibly-locked screen
// (shotlock850). A locked result from either probe wins.
// Callers apply this to the PRE union only — wrapping the post
// leg would mask exactly the downgrade it must detect.
func withPriorLockEvidence(probe func(ctx context.Context) (bool, bool), priorLocked, priorChecked bool) func(ctx context.Context) (bool, bool) {
	return func(ctx context.Context) (bool, bool) {
		locked, checked := probe(ctx)
		if locked || priorLocked {
			return true, checked || priorChecked
		}
		if checked || priorChecked {
			return false, true
		}
		return false, false
	}
}

func runSensitiveUnion(ctx context.Context, src sensitiveUnionSources) sensitiveUnionResult {
	var res sensitiveUnionResult

	if src.class == sessionPlasma || src.kwinOptional {
		wins, err := src.kwinWindows(ctx)
		if err != nil {
			if ctx.Err() != nil {
				res.cancelled = true
				return res
			}
			if src.class == sessionPlasma {
				res.unavailable = "KWin window enumeration failed on this Plasma/unclassified Wayland desktop: " + truncateForError(err.Error())
				return res
			}
			// Optional KWin (ground X11): failure costs
			// nothing; xdotool below is the title source.
		} else {
			res.kwin = wins
			if src.class == sessionPlasma {
				// KWin is the title source only on Plasma. On
				// X11 (kwinOptional) it is supplementary: the
				// xdotool leg below sets the title rank.
				res.tuple.title = titleEvery
			}
			for _, w := range wins {
				// Title-leg exclusion (contract D1): a proven
				// minimized KWin record, or one whose frame is
				// proven disjoint from the capture region, is not
				// in the pixels and does not refuse.
				if w.Sens != "" && !kwinSensExcluded(w, src.region) {
					res.category = SensitiveTitleCategory(w.Sens)
					return res
				}
			}
		}
	}

	if res.kwin == nil || src.xdotoolWhenKWin || src.class == sessionX11 {
		titles, err := src.windowTitles(ctx)
		switch {
		case err == nil:
			if hit := FindSensitiveTitle(titles); hit != "" {
				res.category = SensitiveTitleCategory(hit)
				return res
			}
			switch src.class {
			case sessionX11:
				res.tuple.title = titleEvery
				res.xdotoolTitles = titles
				if res.xdotoolTitles == nil {
					res.xdotoolTitles = []string{}
				}
			case sessionNonPlasma:
				res.tuple.title = titleAdvisory
			case sessionPlasma:
				// Refusal-only: KWin already set every-window.
			}
		case ctx.Err() != nil:
			res.cancelled = true
			return res
		case res.kwin != nil && src.class == sessionPlasma:
			// Plasma only: KWin verified every window,
			// XWayland included; xdotool adds nothing. On X11
			// an xdotool failure falls through to the active
			// fallback below (D8 X11 matrix) even when
			// optional KWin answered clean.
		default:
			active, aerr := src.activeWindow(ctx)
			switch {
			case aerr == nil && active != "":
				if TitleLooksSensitive(active) {
					res.category = SensitiveTitleCategory(active)
					return res
				}
				res.tuple.title = titleActiveOnly
			case ctx.Err() != nil:
				res.cancelled = true
				return res
			case src.class == sessionNonPlasma:
				// Advisory list silent on a known non-Plasma
				// desktop: no enumeration source exists there
				// and xdotool seeing no XWayland windows is
				// expected with native windows only.
				res.tuple.title = titleNone
			default:
				res.unavailable = "no window list available (xdotool enumeration failed: " + truncateForError(err.Error()) + ")"
				return res
			}
		}
	}

	if src.tree != nil {
		res.tree = src.tree(ctx)
		if ctx.Err() != nil {
			res.cancelled = true
			return res
		}
		if res.tree != nil {
			if src.correctTree != nil {
				src.correctTree(res.tree, res.kwin)
			}
			// Tree title leg with the D1 exclusion proof: a
			// sensitive window title refuses unless that window
			// is proven minimized or proven out-of-region.
			if cat := sensitiveTreeTitleCategory(res.tree, res.kwin,
				src.region, src.class == sessionX11,
				src.class == sessionNonPlasma); cat != "" {
				res.category = cat
				return res
			}
			if cat := groundSensitiveContentCategory(res.tree, res.kwin,
				src.region, src.class == sessionX11,
				src.class == sessionNonPlasma); cat != "" {
				res.category = cat
				return res
			}
			res.tuple.content = contentPresentIncomplete
			if treeContentComplete(res.tree) &&
				((res.kwin != nil && kwinReconciled(res.tree, res.kwin)) ||
					(res.xdotoolTitles != nil && xdotoolReconciled(res.tree, res.xdotoolTitles))) {
				res.tuple.content = contentCompleteReconciled
			}
		}
	}

	locked, checked := src.screenLocked(ctx)
	res.locked = locked
	if checked && !locked {
		res.tuple.lock = lockRankKnown
	}
	if ctx.Err() != nil {
		res.cancelled = true
	}
	return res
}
