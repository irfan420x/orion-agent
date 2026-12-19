package tools

// r379 lane B: navigate+type+click in ONE browser call (Atlas
// d1fb99ee click+type FAIL: 68,019 tokens, nothing done — the
// action layer forced navigate→snapshot→type→click as separate
// model steps, each re-burning the prompt floor, and
// expect_origin forced the snapshot step even for a known site).
//
// Composite fields on the existing navigate action chain the
// existing legs on the same connection: navigate (already
// request-intercepted for the whole connection) → type script
// (origin+credential guards, readback verdict) → click312
// (trusted/legacy, full guard stack) → landing301 → snapshot.
// Approval binds to the navigate URL itself: the card shows url
// + selector + exact value + click target, and the landed tab
// origin must still equal the approved URL origin before any
// type/click runs — a cross-origin redirect performs neither
// leg. No new action name, so session/intercept/approval/budget
// classification is unchanged; plain navigate is byte-identical.
//
// Partial failure returns a compact verdict stating what did and
// did NOT happen plus the snapshot, so the model can act on
// evidence in its next step instead of blind-retrying a bare
// error. Click-ok with unreadable landing keeps landing301
// terminal-unknown (the effect did land).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/irfan/orion/internal/browserargs"
)

// browserNavigateChain379b runs the chained type/click legs
// after navigate+settle in executeSession and returns the full
// result text (verdict + final snapshot).
func (t *browserTool) browserNavigateChain379b(ctx context.Context, conn browserSessionConn, a browserargs.Args, settle func() error) (string, error) {
	origin, err := browserargs.OriginOf(strings.TrimSpace(a.URL))
	if err != nil {
		return "", t.sessionError("denied", "navigate chain refused: no origin derivable from the approved url")
	}
	head := fmt.Sprintf("Browser session (%s): navigated to %s%s",
		conn.engine(), stripURLSecrets(strings.TrimSpace(a.URL)), browserDialogEvidence319(conn))
	// r510 (Vega union390 residual 2): the title exemption is
	// for the value Orion itself typed, so it binds only after
	// the type leg actually succeeded — failure-path snapshots
	// (cross-origin landing, unreadable page, selector/type
	// refusal) must not exempt a value that was never typed.
	typed510 := false
	withSnapshot := func(verdict string) (string, error) {
		// r389: exempt the chain-typed value from title
		// redaction only (Atlas title FAIL: own query redacted).
		titleExempt := ""
		if typed510 {
			titleExempt = a.Value
		}
		textChars, elementCap := chainSnapshotCaps420(a)
		snap, serr := t.sessionSnapshotCapped420(ctx, conn, textChars, titleExempt, elementCap)
		if serr != nil {
			return head + verdict + fmt.Sprintf(" Snapshot failed: %v", serr), nil
		}
		return head + verdict + "\n" + snap, nil
	}

	// Origin re-check on the landed page BEFORE any leg reads or
	// acts: approval named this site, a redirect elsewhere
	// performs neither leg (same leak boundary as click N-01 —
	// the verdict names only the approved origin; the snapshot
	// below is the ordinary navigate disclosure).
	loc, err := conn.currentURL(ctx)
	if err != nil {
		return "", t.sessionError("execution",
			"navigate landed but the current page URL could not be read via %s; type/click NOT performed; snapshot again", conn.engine())
	}
	if landed, oerr := browserargs.OriginOf(loc); oerr != nil || landed != origin {
		return withSnapshot(fmt.Sprintf(
			"; type/click NOT performed: the page landed on a different origin than the approved %s (redirect); snapshot below shows where it landed — approve that origin explicitly to act there.", origin))
	}
	if err := t.checkReadablePage(ctx, loc); err != nil {
		return withSnapshot(fmt.Sprintf(
			"; type/click NOT performed: the landed page on %s is not a readable public page.", origin))
	}

	// r656 Vega fix 4: install a matching armed dialog accept
	// only after the landed-origin+readable checks above and
	// only when a click leg will run; dialogs during navigate
	// load dismissed with the arm unspent.
	if _, _, hasClick := a.ChainClick379b(); hasClick {
		if origin648 := dialogAcceptOrigin648(a); origin648 != "" {
			t.installDialogAccept656(conn, chatIDFromContext(ctx), origin648)
		}
	}

	// r583 mediachain583: deterministic media leg — extract first
	// video href, navigate watch, verify title, compact verdict,
	// no snapshot/click (browser_mediachain583.go).
	if a.MediaChain583() {
		return t.browserMediaChain583(ctx, conn, a, settle, head)
	}

	verdict := ""
	if a.ChainType379b() {
		typeSelector := a.Selector
		if a.DefaultSelector406 {
			// r406: resolve the default search box first
			// (exactly one visible textarea[name=q], else
			// input[name=q]); refusal is the honest partial
			// verdict below, click not attempted.
			raw, err := conn.evaluate(ctx, browserDefsel406ResolveScriptForMode(t.deps.AccessMode, origin))
			if err != nil {
				return "", t.sessionError("execution",
					"navigate landed on %s; default selector resolve via %s: %v; type/click not attempted; snapshot before retrying", origin, conn.engine(), err)
			}
			var res struct {
				OK       bool   `json:"ok"`
				Error    string `json:"error"`
				Selector string `json:"selector"`
			}
			if err := json.Unmarshal([]byte(raw), &res); err != nil {
				return "", t.sessionError("execution",
					"navigate landed on %s; default selector resolve: undecodable page reply; type/click not attempted; snapshot before retrying", origin)
			}
			if !res.OK {
				return withSnapshot(fmt.Sprintf(
					"; type NOT performed: %s; click not attempted.", sanitizeSessionField(res.Error, 300)))
			}
			if res.Selector != browserDefsel406Candidates[0] && res.Selector != browserDefsel406Candidates[1] {
				return "", t.sessionError("execution",
					"navigate landed on %s; default selector resolve returned an unexpected selector; type/click not attempted; snapshot before retrying", origin)
			}
			typeSelector = res.Selector
		}
		// r564: paced trusted key input when eligible
		// (browser_humantype564.go), legacy DOM otherwise.
		// Denied (in-page refusal, nothing typed) keeps the
		// partial verdict; execution/terminal-unknown returns
		// raw like the chain click leg.
		res, trusted564, err := t.browserType564(ctx, conn, typeSelector, a.Value, origin, nil)
		if err != nil {
			var te *ToolError
			if errors.As(err, &te) && te.Kind == "denied" {
				return withSnapshot(fmt.Sprintf(
					"; type NOT performed: %v; click not attempted.", te.Err))
			}
			return "", err
		}
		typed510 = true
		trustedNote564 := ""
		if trusted564 {
			trustedNote564 = " via trusted input"
		}
		verdict += fmt.Sprintf("; typed into <%s> %s%s.%s",
			sanitizeSessionField(res.Tag, 32), sanitizeSessionField(res.Selector, 512),
			trustedNote564,
			browserTypeVerdict309(res.Verified, res.Held, res.Expected))
		if a.DefaultSelector406 {
			verdict += fmt.Sprintf(" (default selector %s)", typeSelector)
		}
		if err := settle(); err != nil {
			return "", t.sessionError("execution", "%v", err)
		}
	}

	if sel, text, ok := a.ChainClick379b(); ok {
		// r383b: pre-click URL for the post-click load wait;
		// best effort — a failed read skips the wait and the
		// click guards below decide as before.
		preClickURL, _ := conn.currentURL(ctx)
		res, trusted, err := t.browserClick312(ctx, conn,
			browserargs.Args{Action: "click", Selector: sel, Text: text, ExpectOrigin: origin}, nil)
		if err != nil {
			var te *ToolError
			if errors.As(err, &te) && te.Kind == "denied" {
				// In-page refusal: nothing was clicked.
				return withSnapshot(verdict + fmt.Sprintf("; click NOT performed: %v", te.Err))
			}
			return "", err
		}
		if err := settle(); err != nil {
			return "", t.sessionError("execution", "%v", err)
		}
		stillLoading, urlUnchanged390 := browserChainWait383b(ctx, conn, preClickURL)
		landed, err := t.browserPostActionLanding301(ctx, conn, "click")
		if err != nil {
			return "", err
		}
		label := sanitizeSessionField(res.Text, 120)
		selector := sanitizeSessionField(res.Selector, 512)
		if label == "" {
			label = selector
		}
		trustedNote := ""
		if trusted {
			trustedNote = " via trusted input"
		}
		verdict += fmt.Sprintf("; clicked <%s> %s (%s)%s.%s%s",
			sanitizeSessionField(res.Tag, 32), label, selector, trustedNote,
			browserClickChecked309(res.Checked), landed+browserDialogEvidence319(conn))
		if stillLoading {
			verdict += " Page still loading when snapshot taken — snapshot again for final content."
		}
		if urlUnchanged390 {
			verdict += " URL unchanged post-click; snapshot again if a new page was expected."
		}
		return withSnapshot(verdict)
	}

	// Type-only chain: landing evidence like standalone type.
	landed, err := t.browserPostActionLanding301(ctx, conn, "type")
	if err != nil {
		return "", err
	}
	return withSnapshot(verdict + landed + browserDialogEvidence319(conn))
}

// r383 lane B: post-click load wait for the chain click leg.
// settle() is only the model wait_ms (default 500ms) and no
// readyState wait existed anywhere, so the chain snapshot raced
// a submit navigation: destroyed-context evaluate (terminal-
// unknown / snapshot-failed) or old-page/partial results, either
// forcing another model step and breaking the one-call promise.
// Bounded condition wait instead: phase 1 for a URL change
// (evaluate error = context destroyed mid-navigation = still
// loading), phase 2 for readyState interactive/complete. No URL
// change in phase 1 is a no-navigation click: proceed as before.
// The poll returns only {url,readyState} and the URL is never
// echoed — landing301 keeps origin-only disclosure. Returns
// true only when a navigation was seen and the load budget ran
// out still loading, so the verdict can say so honestly.
//
// r390 lane A (Atlas 1899f10b "URL not settled homepage"): an
// evaluate error alone no longer proves navigation — the next
// poll answering on the old page (URL unchanged, complete; nav
// paused/aborted by intercept) used to return "settled" and the
// snapshot silently read the homepage. Settled-navigated now
// needs a changed URL stable across 2 polls and not loading
// (an intermediate redirect URL no longer settles on sighting);
// error-then-old-URL keeps waiting to the nav deadline, then
// reports urlUnchanged so the verdict says so honestly. A
// no-navigation click settles early on a stable unchanged URL
// (6 polls, no error seen) instead of burning the full budget.
var (
	browserChainWait383bPoll       = 150 * time.Millisecond
	browserChainWait383bNavBudget  = 2500 * time.Millisecond
	browserChainWait383bLoadBudget = 5 * time.Second
)

// browserURLSettle390StablePolls is the unchanged-URL stability
// window for a no-navigation click (6 x 150ms = 900ms, after
// settle); a changed URL needs 2 stable polls.
const browserURLSettle390StablePolls = 6

const browserChainWait383bScript = `/*chainwait383b*/ JSON.stringify({u:location.href,r:document.readyState})`

// browserChainWait383b returns (stillLoading, urlUnchanged):
// stillLoading when the budget ran out mid-load or with the page
// not answering; urlUnchanged when polls answered but the URL
// never left the pre-click URL. Both false = settled (or the
// wait could not run and the snapshot surfaces the real state).
//
// r492 lane A (lean385 item 4): a same-URL reload (submit-to-
// same-URL) polls {u:<same>, r:"loading"} and never sets
// navigated, so expiry used to mislabel a loading page
// urlUnchanged and a completed reload still hinted URL-unchanged
// (wasted snapshot-again step). sawLoading/lastLoading fix both:
// expiry while loading is stillLoading; loading-then-stable-
// complete on the same URL is settled.
func browserChainWait383b(ctx context.Context, conn browserSessionConn, preClickURL string) (bool, bool) {
	if preClickURL == "" {
		return false, false
	}
	navDeadline := time.Now().Add(browserChainWait383bNavBudget)
	loadDeadline := navDeadline
	navigated, sawErr, lastErr := false, false, false
	sawLoading, lastLoading := false, false
	lastURL, stable := "", 0
	for {
		raw, err := conn.evaluate(ctx, browserChainWait383bScript)
		if err != nil {
			if ctx.Err() != nil {
				return false, false
			}
			// Destroyed context mid-navigation (or a page that
			// stopped answering): maybe navigating — bounded by
			// the load budget, but never proof by itself (r390).
			if !sawErr {
				loadDeadline = time.Now().Add(browserChainWait383bLoadBudget)
			}
			sawErr, lastErr, lastURL, stable = true, true, "", 0
		} else {
			var res struct {
				U string `json:"u"`
				R string `json:"r"`
			}
			if json.Unmarshal([]byte(raw), &res) != nil || res.U == "" {
				// r507: undecodable after loading/navigated/
				// erroring is not settled — keep still-loading
				// honesty (Vega chainwait492 residual) without
				// burning more wait. No such prior state:
				// innocent, snapshot surfaces the real state.
				return sawLoading || navigated || sawErr, false
			}
			lastErr = false
			lastLoading = res.R == "loading"
			if lastLoading {
				sawLoading = true
			}
			if res.U == lastURL {
				stable++
			} else {
				lastURL, stable = res.U, 1
			}
			if res.U != preClickURL && !navigated {
				navigated = true
				loadDeadline = time.Now().Add(browserChainWait383bLoadBudget)
			}
			if navigated && stable >= 2 && res.R != "loading" {
				return false, false
			}
			if !navigated && !sawErr && stable >= browserURLSettle390StablePolls && res.R != "loading" {
				// r492: loading seen then complete on the same
				// URL = reload finished, settled — no false
				// URL-unchanged hint.
				return false, !sawLoading
			}
		}
		deadline := navDeadline
		if navigated || lastErr {
			deadline = loadDeadline
		}
		if time.Now().After(deadline) {
			if navigated || lastErr || lastLoading {
				return true, false
			}
			return false, !sawLoading
		}
		select {
		case <-time.After(browserChainWait383bPoll):
		case <-ctx.Done():
			return false, false
		}
	}
}
