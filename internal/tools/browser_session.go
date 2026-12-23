package tools

// Browser existing-session control, smallest unfreeze round:
// DOM-first navigate / snapshot / click / type / scroll against
// the operator's logged-in Firefox, via WebDriver BiDi
// on loopback (default 9222: `firefox --remote-debugging-port
// 9222`). Deleted by construction in this round: session
// screenshot, Chromium CDP session path, engine selection and
// model tab selection (r875: unique approved-origin tab held,
// else first tab) — whole fail-open classes from
// the frozen slice are impossible, not patched. Search is done
// by navigating to a search URL; screen capture is the separate
// desktop screenshot slice, not this tool.
//
// Boundaries, enforced here rather than in prompt text:
//   - separately opt-in (browser.session.enabled): enabling the
//     one-shot headless tool never grants the logged-in session;
//   - approval-gated as the same ClassDestructive browser tool,
//     per session action (always-allow never covers it),
//     excluded from child registries and plan mode like extract;
//   - chat-bound by an owner lease (F-03): one chat holds the
//     session for 5 min idle from its last admitted action;
//     another chat is refused (kind denied, no owner identity,
//     origin, URL or countdown disclosed) instead of navigating
//     the tab mid-sequence. Bucket 0 (no approval context) binds
//     like any chat; release is idle-only, never turn-end;
//   - loopback only: the dialer refuses non-loopback endpoints,
//     and the port comes from config, never from model args;
//   - launches Firefox only in full access and only when the
//     BiDi dial is refused and no Firefox is running
//     (browser_autolaunch.go: same profile, wait port, retry
//     once); never closes or kills Firefox, never ends a BiDi
//     session it did not create, no synthetic desktop input —
//     Wayland-safe by construction;
//   - no credential exfiltration: the fixed snapshot script never
//     returns detectable field values, cookies or web storage
//     (editable values are read in-page only to redact them out of
//     returned text/labels/selectors); URL query strings are
//     stripped from everything returned; click/type on a
//     credential target, or in a form containing a
//     password/OTP/payment field the guard can see (open shadow,
//     same-origin iframe, hyphenated custom-element suspect
//     inside that form), is refused (r384 target-form scope;
//     unrelated page widgets do not refuse) — closed shadow on a
//     non-custom host is the named residual below, not provable
//     absence;
//   - type fills one editable element by snapshot selector,
//     origin-bound like click, under the same credential guard
//     (target field/form): password/OTP/payment entry stays
//     the operator's; it never submits (no Enter — click is the
//     separately approved submit path) and the result never
//     echoes the typed value. Scroll is origin-bound page or
//     element scroll; it submits nothing, so no credential guard.
//   - no arbitrary JavaScript: the only scripts are the fixed
//     snapshot/click/type/scroll functions below, with model-supplied
//     selector/text passed as JSON string literals, evaluated in
//     a BiDi sandbox realm the page cannot monkey-patch;
//   - session navigate is public https (or about:blank) only;
//     navigate/click keep the extract SSRF guard before dialling
//     AND per-request during the action (unscoped BiDi network
//     intercept, torn down after): redirects, form posts and
//     subresources to loopback/private targets are failed inside
//     the browser, not just pre-checked;
//   - every step is bounded by browserSessionTimeout; a hung
//     browser is an error, never a hung turn.
//
// Residual risk, stated plainly (also docs/configuration.md):
//   - DNS rebinding: the browser re-resolves after our check;
//     interception validates each request host, but a rebinding
//     host can still answer differently to the browser.
//   - Snapshot text is untrusted page content (a prompt-injection
//     carrier); it is external content, never instructions.
//   - Non-field page text is returned as-is: a page displaying a
//     secret in DOM text will show it in snapshot. Redaction
//     covers field values, not rendered text.
//   - Click on a public page can trigger logged-in actions on
//     that site, and delayed page JS after teardown is outside
//     interception — inherent to session control; the bound is
//     per-click approval showing selector/text AND the origin
//     being approved (expect_origin, copied from snapshot's
//     Origin line): the tool re-checks the tab is still that
//     origin immediately before clicking — Go-side before the
//     click script and in-page after scrolling, in the same JS
//     turn as the click — so approving one site/account context
//     can never click another the tab has since moved to
//     (N-01). Origin binds scheme/host/port, not the account:
//     two accounts on one origin are indistinguishable here.
//   - BiDi port 9222, while Firefox runs with it open, is
//     drivable by any local process.
//   - Poisoned teardown blanks the tab rather than releasing
//     blocked requests — visible, fail-closed, by design. A
//     first private request timed exactly in the intercept-
//     removal window may reach its target before blanking
//     aborts it; any attempt during the action or dispatch
//     after the teardown barrier triggers that blanking.
//   - Guard ambiguity fails closed only where it is detectable:
//     cross-origin iframes or hyphenated custom elements without
//     an open shadow root can make click refuse / snapshot
//     withhold on innocent pages. A closed shadow root on a
//     non-custom host (div/span attachShadow) is undetectable
//     from page script and defeats both guards: snapshot/extract
//     text may carry its editable values and click may run on a
//     page hiding a credential field there. Closing it by
//     construction means treating every element as suspect —
//     withholding every snapshot and refusing every click, i.e.
//     deleting the feature; that innocent cost is why this is a
//     documented residual, not a claimed proof.
//   - https-only binds the initial navigate target only: the
//     page may still downgrade via http/ws subresources or an
//     http link/form click to a public host (interception blocks
//     private targets, not plaintext).
//   - Direct and label-activated file-input clicks are refused,
//     but page script can still open the file picker from any
//     click handler; the agent cannot choose a file in it.
//   - The address guard allows NAT64 local-use 64:ff9b:1::/48
//     and Teredo 2001::/32 (only well-known NAT64 is refused),
//     so an embedded private IPv4 may be reached where such
//     translation exists.
//   - Teardown/flood verdicts fail fast: innocent public
//     requests arriving during teardown or past handler capacity
//     are failed, an overflowed non-blocked intercept event
//     poisons teardown and blanks the tab, and extension
//     subresources (moz-extension:) are blocked during
//     intercepted navigate/click — innocent breakage, fail-closed.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/irfan/orion/internal/accessmode"
	"github.com/irfan/orion/internal/browserargs"
)

// browserSessionTimeout bounds one whole session action.
var browserSessionTimeout = 30 * time.Second

// interceptVerdictTimeout bounds one blocked-request verdict
// (DNS + fail/continue call). Teardown quiesces for longer than
// this, so a verdict in flight always lands before interception
// is removed; the old 5s wait under a 10s verdict released
// blocked private requests unseen.
const interceptVerdictTimeout = 10 * time.Second
const interceptQuiesceTimeout = interceptVerdictTimeout + 2*time.Second

const (
	defaultBiDiPort = 9222
	// maxSnapshotElements caps the interactive-element list.
	maxSnapshotElements = 100
)

func (t *browserTool) sessionError(kind, format string, v ...any) error {
	return &ToolError{Tool: t.Name(), Kind: kind, Err: fmt.Errorf(format, v...)}
}

// browserSessionLeaseIdle is how long one chat holds the
// existing session after its last admitted action (ISO-D2,
// pinned 5 min: a navigate→snapshot→click sequence spans model
// steps and approval prompts, whose gate window runs to 90 s;
// a forgotten lease is still bounded to minutes).
const browserSessionLeaseIdle = 5 * time.Minute

// acquireSessionLease binds the session to chatID, or refuses a
// different chat while the owner's lease is live. Admission
// refreshes the idle clock here, before dialling, so a 30 s
// action cannot expire mid-action and a failed dial still counts
// as admitted. Held while idle < browserSessionLeaseIdle;
// expired at idle >= it (a backwards clock therefore fails
// closed). The refusal discloses no owner chatID, origin, URL or
// exact countdown — no probing oracle — and kind denied makes it
// terminal in the auto ladder (autoGuardRefusal), so a refused
// chat never falls through to a real browser window.
func (t *browserTool) acquireSessionLease(chatID int64) error {
	nowFn := t.now
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn()
	t.leaseMu.Lock()
	defer t.leaseMu.Unlock()
	if t.leaseHeld && t.leaseOwner != chatID &&
		now.Sub(t.leaseLast) < browserSessionLeaseIdle {
		return t.sessionError("denied",
			"browser session is in use by another chat; retry in a few minutes")
	}
	t.leaseHeld = true
	t.leaseOwner = chatID
	t.leaseLast = now
	return nil
}

// executeSession runs one validated session action. Args come
// from browserargs.Parse (shared with the gate): action
// canonical, per-action fields and caps already enforced, so
// nothing here re-decodes or re-validates differently.
func (t *browserTool) executeSession(ctx context.Context, a browserargs.Args) (ToolResult, error) {
	// r649: enter_code runs its own bounded context (owner
	// code wait exceeds the 30s session timeout) and its own
	// lease/connect/origin checks in browser_codehandoff649.go.
	if a.Action == "enter_code" {
		return t.executeEnterCode649(ctx, a)
	}
	if !t.deps.SessionEnabled {
		return ToolResult{}, t.sessionError("execution",
			"browser session control is not enabled: set \"browser\": {\"session\": {\"enabled\": true}} in ~/.orion/config.json and start Firefox with --remote-debugging-port 9222 (BiDi); the headless extract action needs only the browser section")
	}
	waitMs := a.WaitMs
	bidiPort := t.deps.BiDiPort
	if bidiPort == 0 {
		bidiPort = defaultBiDiPort
	}
	if bidiPort < 1 || bidiPort > 65535 {
		return ToolResult{}, t.sessionError("execution", "browser session port %d in config is out of range", bidiPort)
	}

	runCtx, cancel := context.WithTimeout(ctx, browserSessionTimeout)
	defer cancel()

	// Navigate guard BEFORE dialling, exactly like extract.
	if a.Action == "navigate" {
		if err := t.checkSessionNavigateURL(runCtx, strings.TrimSpace(a.URL)); err != nil {
			return ToolResult{}, t.sessionError("denied", "%v", err)
		}
	}

	// Chat-bind lease (F-03), acquisition order pinned: after
	// SessionEnabled, port validation and the navigate guard, so
	// an action refused by any of those binds nothing and blocks
	// no other chat; before dialling, under the lease mutex, so
	// two chats passing the guard concurrently cannot both reach
	// the tab. Snapshot/click have no pre-dial guard, so for them
	// this is the first check after port validation. The auto
	// ladder's session leg lands here too.
	if err := t.acquireSessionLease(chatIDFromContext(ctx)); err != nil {
		return ToolResult{}, err
	}

	// r648: accept_dialog only arms the one-shot confirm
	// accept (browser_dialogaccept648.go) — no dial, no page
	// action; the re-click consumes it. Lease first, so a
	// chat that does not hold the session cannot arm.
	if a.Action == "accept_dialog" {
		nowFn := t.now
		if nowFn == nil {
			nowFn = time.Now
		}
		t.armDialogAccept648(chatIDFromContext(ctx), a.ExpectOrigin, a.Text, nowFn())
		return ToolResult{Text: fmt.Sprintf(
			"Browser session: dialog accept armed for %s — re-run the same click within 2 minutes; only a confirm showing %q will be accepted, once, every other dialog dismisses.",
			a.ExpectOrigin, sanitizeSessionField(a.Text, 200))}, nil
	}

	// Request interception guards the actions that can cause
	// requests (navigate/click/type/scroll — r345b: scroll
	// triggers lazy-load/scroll-handler requests, see
	// browser_scrollintercept345b.go); snapshot is read-only
	// and relies on the readable-page checks below.
	// Dialog subscription is decoupled (r326b): every action
	// subscribes userPromptOpened, intercept or not.
	intercept := browserInterceptAction345b(a.Action)
	conn, fallback, err := t.connectSession(runCtx, a, bidiPort, intercept)
	if err != nil {
		return ToolResult{}, err
	}
	if fallback != "" {
		// Navigate handed to the launch chain (Firefox running
		// without the BiDi port): honest fallback text, no
		// session claim.
		return ToolResult{Text: fallback}, nil
	}
	defer conn.close()
	// Reading a loopback/private/internal page is refused (the
	// daemon's own services must stay unreadable through the
	// session). Navigate is exempt: leaving such a page for a
	// public one is always allowed, and the snapshot after it
	// re-checks where it landed. Click is exempt HERE too, by
	// design (N-01 P2): the connect-time URL may be a page the
	// tab moved to after approval, and checkReadablePage echoes
	// host+path — running it before the origin comparison would
	// leak that never-approved page in the refusal. Click
	// therefore compares origin FIRST (below) and only then
	// runs the readable check, with a generic error.
	if a.Action == "snapshot" {
		if err := t.checkReadablePage(runCtx, conn.pageURL()); err != nil {
			return ToolResult{}, t.sessionError("denied", "%v", err)
		}
	}
	// The connect-time URL can be stale (the tab moved since the
	// tree was read): click re-reads the in-page location and
	// re-checks it before acting — FIRST still the origin the
	// operator approved (N-01), THEN readable (public). Order
	// is the leak boundary: a mismatch (including a moved-to
	// private/unresolvable/internal page, whose readable-check
	// error would echo its host+path) gets only the generic
	// mismatch refusal naming the APPROVED origin, never the
	// actual one. The readable refusal after a match is generic
	// too: the approved origin is known, the page path and the
	// resolved addresses are not approved for disclosure. The
	// in-page originGuard re-checks again immediately before
	// the click itself, for the race between this probe and
	// the click script.
	if a.Action == "click" || a.Action == "type" || a.Action == "scroll" || a.Action == "verify" || a.Action == "chain" {
		loc, err := conn.currentURL(runCtx)
		if err != nil {
			return ToolResult{}, t.sessionError("execution", "read current page URL via %s failed; snapshot again", conn.engine())
		}
		origin, err := browserargs.OriginOf(loc)
		if err != nil || origin != a.ExpectOrigin {
			return ToolResult{}, t.sessionError("denied",
				"%s refused: the Firefox tab is no longer on the approved origin %s (it moved since snapshot); snapshot again and approve the new origin", a.Action, a.ExpectOrigin)
		}
		if err := t.checkReadablePage(runCtx, loc); err != nil {
			return ToolResult{}, t.sessionError("denied",
				"%s refused: the page on the approved origin %s is not a readable public page; snapshot again after navigating to a public page", a.Action, a.ExpectOrigin)
		}
		// Matching origin (or even identical DOM) is not enough
		// when the previously observed tab was closed or replaced.
		// Reject before dialog arming or mutation/verify page script.
		if t.browserSnapshotContextChanged(chatIDFromContext(ctx), a.ExpectOrigin, browserSessionContextID(conn)) {
			return ToolResult{}, t.sessionError("denied", "%s refused: stale browser tab — the approved-origin context differs from the last snapshot; snapshot the intended tab again before continuing", a.Action)
		}
	}
	// r656 Vega fix 4: a click/chain consumes a matching armed
	// dialog accept only now, after the origin+readable re-check
	// above — a timer confirm on a moved-to origin before this
	// point dismisses and cannot spend the arm. Navigate-chain
	// installs after its landed-origin check (oneturn379b).
	if a.Action == "click" || a.Action == "chain" {
		t.installDialogAccept656(conn, chatIDFromContext(ctx), a.ExpectOrigin)
	}
	// r297 snapshot-bound identity (browser_stale297.go),
	// resolved AFTER the origin/readable checks above so a
	// moved-to page still gets only the generic origin refusal
	// (leak ordering unchanged). Selector absent from the
	// latest snapshot of the approved origin refuses stale
	// before any page script runs; selector present binds the
	// action script to the snapshotted identity. No snapshot
	// for this chat/origin, and click-by-text, stay legacy.
	var boundIdentity297 *browserElementIdentity297
	if (a.Action == "click" || a.Action == "type") && a.Selector != "" {
		if identity, bound, stale := t.lookupBrowserSnapshot297(
			chatIDFromContext(ctx), a.ExpectOrigin, a.Selector); stale {
			return ToolResult{}, t.sessionError("denied",
				"%s refused: stale element — selector %s was not in the latest snapshot of %s (superseded or unseen); snapshot again",
				a.Action, sanitizeSessionField(a.Selector, 512), a.ExpectOrigin)
		} else if bound {
			boundIdentity297 = &identity
		}
	}
	settle := func() error {
		if waitMs == 0 {
			return nil
		}
		select {
		case <-time.After(time.Duration(waitMs) * time.Millisecond):
			return nil
		case <-runCtx.Done():
			return runCtx.Err()
		}
	}

	switch a.Action {
	case "navigate":
		rawURL := strings.TrimSpace(a.URL)
		if err := conn.navigate(runCtx, rawURL); err != nil {
			// r299: sent-but-unanswered navigate may have
			// landed — terminal-unknown, never plain failure.
			if browserNavigateMayHaveLanded(err) {
				return ToolResult{}, browserNavigateMayHaveLandedError(conn.engine(), rawURL, err)
			}
			return ToolResult{}, t.sessionError("execution", "navigate via %s: %v", conn.engine(), err)
		}
		if err := settle(); err != nil {
			return ToolResult{}, t.sessionError("execution", "%v", err)
		}
		// r379b: chained type/click legs in this same call
		// (browser_oneturn379b.go); plain navigate unchanged.
		if a.NavigateChain379b() {
			text, err := t.browserNavigateChain379b(runCtx, conn, a, settle)
			return ToolResult{Text: text}, err
		}
		snap, _, err := t.leanSessionSnapshot653(runCtx, conn, a)
		if err != nil {
			return ToolResult{}, err
		}
		return ToolResult{Text: fmt.Sprintf("Browser session (%s): navigated to %s%s\n%s",
			conn.engine(), stripURLSecrets(rawURL), browserDialogEvidence319(conn), snap)}, nil
	case "snapshot":
		if err := settle(); err != nil {
			return ToolResult{}, t.sessionError("execution", "%v", err)
		}
		snap, _, err := t.leanSessionSnapshot653(runCtx, conn, a)
		if err != nil {
			return ToolResult{}, err
		}
		return ToolResult{Text: fmt.Sprintf("Browser session (%s) snapshot:%s\n%s", conn.engine(), browserDialogEvidence319(conn), snap)}, nil
	case "verify":
		// r650: read-only state assertion — snapshot evidence
		// through the pure verifyState650 core; verdict line
		// first, evidence below. Origin already re-checked
		// above (generic mismatch refusal, leak order kept).
		if err := settle(); err != nil {
			return ToolResult{}, t.sessionError("execution", "%v", err)
		}
		snap, evidence, err := t.leanSessionSnapshot653(runCtx, conn, a)
		if err != nil {
			return ToolResult{}, err
		}
		// r653: verdict over the FULL page evidence; only the
		// returned snapshot below is lean-capped. r690: PASS
		// at default caps omits that snapshot entirely
		// (verifyResult690); FAIL / explicit max_chars keep it.
		verdict, pass := verifyState650(a.Text, a.ExpectOrigin, evidence)
		return ToolResult{Text: stampVerifyTask862(runCtx, verifyResult690(conn.engine(), verdict, pass,
			browserDialogEvidence319(conn), snap, a.MaxCharsExplicit)), Failed: !pass}, nil
	case "chain":
		// r652: sequential legs, origin re-checked per leg,
		// one final snapshot (browser_multileg652.go).
		text, err := t.browserChain652(runCtx, conn, a, settle)
		return ToolResult{Text: text}, err
	case "click":
		// r312: trusted BiDi pointer press when the conn supports
		// it (probe-then-act, browser_trusted312.go); legacy DOM
		// click otherwise / pre-dispatch fallback only.
		res, trusted312, err := t.browserClick312(runCtx, conn, a, boundIdentity297)
		if err != nil {
			return ToolResult{}, err
		}
		if err := settle(); err != nil {
			return ToolResult{}, t.sessionError("execution", "%v", err)
		}
		// Where did the click land? r301: one landing step
		// (browser_landing301.go) — readable landing is Origin
		// evidence for the next action's binding; unreadable or
		// non-public landing is terminal-unknown (the click did
		// land), never silent success or plain denied.
		landed, err := t.browserPostActionLanding301(runCtx, conn, "click")
		if err != nil {
			return ToolResult{}, err
		}
		label := sanitizeSessionField(res.Text, 120)
		selector := sanitizeSessionField(res.Selector, 512)
		if label == "" {
			label = selector
		}
		trustedNote312 := ""
		if trusted312 {
			trustedNote312 = " via trusted input"
		}
		return ToolResult{Text: fmt.Sprintf("Browser session (%s): clicked <%s> %s (%s)%s.%s%s Snapshot again to see the result.",
			conn.engine(), sanitizeSessionField(res.Tag, 32), label, selector, trustedNote312,
			browserClickChecked309(res.Checked), landed+browserDialogEvidence319(conn))}, nil
	case "type":
		// r432: value-without-selector resolves the default
		// search box first (exactly-one-visible, origin-bound);
		// explicit selector is byte-identical (no resolve).
		typeSelector432, err := t.resolveDefselType432(runCtx, conn, a)
		if err != nil {
			return ToolResult{}, err
		}
		// r564: paced trusted key input when eligible
		// (probe-then-act, browser_humantype564.go); legacy
		// DOM setter otherwise / pre-dispatch fallback only.
		res, trusted564, err := t.browserType564(runCtx, conn, typeSelector432, a.Value, a.ExpectOrigin, boundIdentity297)
		if err != nil {
			return ToolResult{}, err
		}
		if err := settle(); err != nil {
			return ToolResult{}, t.sessionError("execution", "%v", err)
		}
		// r301: re-read the landing (page JS may have navigated
		// on the input event) instead of asserting the stale
		// pre-action origin. Never echo the typed value back
		// (snapshot redacts field values for the same reason).
		landed, err := t.browserPostActionLanding301(runCtx, conn, "type")
		if err != nil {
			return ToolResult{}, err
		}
		trustedNote564 := ""
		if trusted564 {
			trustedNote564 = " via trusted input"
		}
		return ToolResult{Text: fmt.Sprintf("Browser session (%s): typed into <%s> %s%s.%s%s Snapshot again to see the result; click to submit.",
			conn.engine(), sanitizeSessionField(res.Tag, 32),
			sanitizeSessionField(res.Selector, 512), trustedNote564,
			browserTypeVerdict309(res.Verified, res.Held, res.Expected), landed+browserDialogEvidence319(conn))}, nil
	case "scroll":
		raw, err := conn.evaluate(runCtx, browserScrollScriptForMode(t.deps.AccessMode, a.Selector, a.Direction, a.ExpectOrigin))
		if err != nil {
			return ToolResult{}, t.sessionError("execution", "scroll via %s: %v", conn.engine(), err)
		}
		var res struct {
			OK           bool   `json:"ok"`
			Error        string `json:"error"`
			ScrollY      int    `json:"scrollY"`
			ScrollHeight int    `json:"scrollHeight"`
			Selector     string `json:"selector"`
		}
		if err := json.Unmarshal([]byte(raw), &res); err != nil {
			return ToolResult{}, t.sessionError("execution", "scroll: undecodable page reply")
		}
		if !res.OK {
			return ToolResult{}, t.sessionError("denied", "scroll refused: %s", sanitizeSessionField(res.Error, 300))
		}
		if err := settle(); err != nil {
			return ToolResult{}, t.sessionError("execution", "%v", err)
		}
		// r301: re-read the landing (scroll handlers may have
		// navigated) instead of asserting the stale pre-action
		// origin.
		landed, err := t.browserPostActionLanding301(runCtx, conn, "scroll")
		if err != nil {
			return ToolResult{}, err
		}
		target := "page " + a.Direction
		if res.Selector != "" {
			target = "element " + sanitizeSessionField(res.Selector, 512) + " into view"
		}
		return ToolResult{Text: fmt.Sprintf("Browser session (%s): scrolled %s (scrollY=%d of %d).%s Snapshot again to read.",
			conn.engine(), target, res.ScrollY, res.ScrollHeight, landed+browserDialogEvidence319(conn))}, nil
	}
	return ToolResult{}, t.sessionError("invalid_args", "unknown action %q", a.Action)
}

// checkSessionNavigateURL: default mode is public https or
// about:blank (no plaintext http into the logged-in session, no
// loopback/private — the daemon's own services stay unreachable
// through the session). Full access is the main user (slice
// 213): http/https to its own private/loopback pages (router,
// localhost) is allowed through the session guard. Scheme and
// embedded-credential refusals stay in both modes.
func (t *browserTool) checkSessionNavigateURL(ctx context.Context, raw string) error {
	if raw == "about:blank" {
		return nil
	}
	u, err := url.Parse(raw)
	scheme := ""
	if u != nil {
		scheme = strings.ToLower(u.Scheme)
	}
	if t.deps.AccessMode.Full() {
		if err != nil || (scheme != "https" && scheme != "http") {
			return fmt.Errorf("refusing navigate URL %q: only http/https (or about:blank) in the existing session", redactBrowserURL(raw))
		}
	} else if err != nil || scheme != "https" {
		return fmt.Errorf("refusing navigate URL %q: only public https (or about:blank) in the existing session", redactBrowserURL(raw))
	}
	return t.sessionGuard().checkMainURL(ctx, raw)
}

// checkReadablePage refuses snapshot/click on
// loopback, private, internal-scheme or unresolvable pages.
// Fail-closed: an empty/unknown URL is refused (the connect-time
// target list can be stale or blank), inet_aton host forms
// (0x7f000001, 127.1) are parsed as the IPs browsers see, and
// hostnames must resolve — every address — to public IPs, so an
// internal hostname (nas.lan, metadata.google.internal style
// names, a public name resolving private) is refused exactly
// like a private literal. Residual: the browser may resolve via
// DoH/hosts differently from the daemon; the in-page guard and
// request interception bound that gap.
func (t *browserTool) checkReadablePage(ctx context.Context, raw string) error {
	if raw == "about:blank" {
		return nil
	}
	if strings.TrimSpace(raw) == "" {
		return fmt.Errorf("refusing to read page with unknown URL in the existing session")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("refusing to read page with unparseable URL")
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
	default:
		return fmt.Errorf("refusing to read %s page in the existing session (internal browser pages stay private)", u.Scheme)
	}
	if u.User != nil {
		return fmt.Errorf("refusing to read page with embedded credentials in the existing session")
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if unescaped, err := url.PathUnescape(host); err == nil {
		host = strings.ToLower(strings.TrimSuffix(unescaped, "."))
	}
	if host == "" {
		return fmt.Errorf("refusing to read internal page %s in the existing session", stripURLSecrets(raw))
	}
	if !t.deps.AccessMode.Full() && (host == "localhost" || strings.HasSuffix(host, ".localhost") ||
		strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") ||
		strings.HasSuffix(host, ".home.arpa")) {
		return fmt.Errorf("refusing to read internal page %s in the existing session", stripURLSecrets(raw))
	}
	if err := t.sessionGuard().resolvePublic(ctx, host); err != nil {
		return fmt.Errorf("refusing to read non-public page %s in the existing session: %v", stripURLSecrets(raw), err)
	}
	return nil
}

// stripURLSecrets removes userinfo, query and fragment: session
// tokens and one-time links live there and must not reach the
// model. Non-http(s) URLs (data:, javascript:, file:) are never
// returned at all — their payload is the secret.
func stripURLSecrets(raw string) string {
	if raw == "about:blank" {
		return raw
	}
	u, err := url.Parse(raw)
	if err != nil || (strings.ToLower(u.Scheme) != "http" && strings.ToLower(u.Scheme) != "https") || u.Host == "" {
		return "(non-http page)"
	}
	u.User, u.RawQuery, u.ForceQuery, u.Fragment = nil, "", false, ""
	return u.String()
}

// sanitizeSessionField caps and de-controls a page-controlled
// string before it reaches the model: a hostile page must not
// inject newlines (fake result lines) or unbounded text through
// titles, labels, selectors or error strings. Unicode line /
// paragraph separators (U+2028/U+2029, render as line breaks)
// and bidi controls (U+202A-202E, U+2066-2069, U+200E/U+200F,
// U+061C; Trojan-Source visual reordering) are spaced too
// (unictrl354b). ZWJ/ZWNJ stay: Bengali/Arabic shaping needs
// them and they neither break lines nor reorder text.
func sanitizeSessionField(s string, maxRunes int) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f ||
			r == '\u2028' || r == '\u2029' ||
			(r >= '\u202a' && r <= '\u202e') ||
			(r >= '\u2066' && r <= '\u2069') ||
			r == '\u200e' || r == '\u200f' || r == '\u061c' {
			return ' '
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > maxRunes {
		s = string(r[:maxRunes]) + "…"
	}
	return s
}

// ---- session connection -------------------------------------------

type browserSessionConn interface {
	engine() string
	pageURL() string
	currentURL(ctx context.Context) (string, error)
	navigate(ctx context.Context, rawURL string) error
	evaluate(ctx context.Context, expr string) (string, error)
	close()
}

// A BiDi browsing context ID identifies the selected tab across
// reconnects. The public session interface keeps legacy experimental
// adapters usable, but missing identity cannot validate an existing
// context binding.
func browserSessionContextID(conn browserSessionConn) string {
	if c, ok := conn.(*bidiConn); ok {
		return c.contextID
	}
	return ""
}

// browserLocationScript re-reads the in-page URL (the marker lets
// tests distinguish it from snapshot/click scripts).
const browserLocationScript = `/*orion-location*/ location.href`

// ---- Firefox BiDi --------------------------------------------------

type bidiConn struct {
	client      *cdpClient
	contextID   string
	url         string
	guard       *browserGuard
	handlerCtx  context.Context
	interceptID string
	// subscribed is set BEFORE the subscribe call: if the reply
	// is lost the subscription may exist server-side, and
	// teardown must still unsubscribe (a no-op if it never did).
	// subscribedEvents records exactly what was subscribed
	// (r326b: dialog-only for snapshot/scroll, both events for
	// intercept actions) so unsubscribe can never drift.
	// interceptLeg marks that the SSRF intercept leg was
	// attempted: only then does teardown run the barrier/
	// blank/neutralise sequence — dialog-only teardown must
	// never neutralise the tab for a read-only action.
	subscribed       bool
	subscribedEvents []string
	interceptLeg     bool
	closeOnce        sync.Once
	mu               sync.Mutex
	ownSession       bool            // session.new succeeded: the session is ours to end on close
	blockedCtx       map[string]bool // contexts that sent blocked requests
	// failedCtx: contexts whose request was failed as
	// non-public (or verdict slots exhausted under flood).
	// Teardown blanks them before removing interception: a
	// page that attempted a private request during the action
	// must not have an in-flight blocked one released by
	// removal racing its fail verdict.
	failedCtx map[string]bool
	// r546: unprovenCtx546 = contexts with an unproven verdict
	// for a request NOT proven public; publicPoisons546 counts
	// poisons accounted to approved-public verdict failures.
	// Teardown blanks exactly unprovenCtx546 (browser_shot546.go).
	unprovenCtx546   map[string]bool
	publicPoisons546 int
	dialogs319       []string // r319 dialog evidence lines, drained into the action result
	// dialogAccept648 is the consumed owner-armed one-shot
	// confirm accept for this action (r648), nil = dismiss all.
	dialogAccept648 *dialogAcceptArm648
	// logEntries358 counts page-error evidence slots used
	// (r358 budget: 2 error lines + 1 capped notice).
	// Restored r360b: the loadfail promotion (1402d514)
	// whole-file-replaced this file from a pre-logentry base
	// and dropped this field, the event branch and the
	// subscribe call, leaving main compile-broken.
	logEntries358 int
	// fetchError361 marks the first-wins main-document
	// load-failure evidence slot as used (r361). Restored
	// r363b: the promptclosed promotion ef7fec80 dropped
	// this field, the event branch and the subscribe call,
	// leaving main compile-broken and the leg dead.
	fetchError361 bool
}

func (c *bidiConn) engine() string  { return "firefox" }
func (c *bidiConn) pageURL() string { return c.url }

// close tears down request interception (scoped to this action)
// and disconnects, deterministically and idempotently:
//  1. quiesce: every in-flight verdict finishes (handlers for
//     events arriving now fail their request fast);
//  2. only then removeIntercept + unsubscribe — removal
//     releases blocked requests, so it must never precede a
//     verdict. If quiesce times out, removal is SKIPPED
//     (fail-closed: disconnect only) rather than releasing
//     requests whose verdicts never landed;
//  3. disconnect. The BiDi session and the operator's
//     browser/tab are never ended/closed.
func (c *bidiConn) close() {
	c.closeOnce.Do(func() {
		intercepted := c.interceptID != "" || c.interceptLeg
		quiesced := c.client.quiesceEvents(interceptQuiesceTimeout)
		if intercepted && quiesced {
			// Barrier: the reply proves every event the browser
			// sent before it has been dispatched (reader is
			// sequential), so no blocked request is still
			// undispatched when removal releases blocked ones.
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_, err := c.client.call(ctx, "session.status", map[string]any{})
			cancel()
			quiesced = err == nil && c.client.quiesceEvents(2*time.Second)
		}
		if intercepted && quiesced {
			// Private-attempt contexts are blanked BEFORE
			// removal (see failedCtx): blanking aborts their
			// blocked/in-flight requests and stops new ones,
			// so removal cannot release a flooded private
			// request whose fail verdict is still racing it.
			c.mu.Lock()
			hostile := len(c.failedCtx) > 0
			c.mu.Unlock()
			if hostile {
				c.neutralise(c.failedCtx)
				quiesced = c.client.quiesceEvents(2 * time.Second)
			}
		}
		removalFailed546 := false
		if (intercepted || c.subscribed) && quiesced {
			events := c.subscribedEvents
			if len(events) == 0 {
				events = browserInterceptEvents319
			}
			// r337b wiring restored r340: removal verdict is
			// not discarded and unsubscribe does not share
			// removal's budget (browser_removeintercept337b.go;
			// wiring dropped by the 3fecc914 whole-file
			// promotion). A failed removal leaves the intercept
			// installed, so it feeds the fail-closed neutralise
			// leg below instead of disconnecting silently over
			// a leaked intercept.
			removed := teardownIntercept337b(
				func(callCtx context.Context, method string, params map[string]any) error {
					_, err := c.client.call(callCtx, method, params)
					return err
				}, c.interceptID, c.subscribed, events)
			// Poison can arrive DURING removal (a blocked
			// request dispatched after the barrier whose fail
			// verdict lost the race to removal): quiesceEvents
			// reports it, and the neutralise below then blanks
			// the tab instead of disconnecting silently.
			removalFailed546 = !removed
			quiesced = removed && c.client.quiesceEvents(2*time.Second)
		}
		if intercepted && !quiesced {
			// Fail-closed neutralisation: verdicts unproven
			// (timeout/poison), so removing interception or
			// disconnecting could release a blocked private
			// request. Navigating the tab to about:blank
			// aborts blocked/in-flight requests first. Page
			// state is sacrificed only in this already-failed
			// teardown; the browser/tab stay open.
			// r546: blank exactly the unproven non-public
			// contexts; approved-public verdict failure alone
			// (all poisons accounted, handlers idle, removal
			// not failed) blanks nothing — the owner's tab
			// survives (browser_shot546.go).
			c.mu.Lock()
			unproven546 := c.unprovenCtx546
			blocked851 := c.blockedCtx
			c.mu.Unlock()
			publicOnly546 := !removalFailed546 && c.client.idle546() && c.publicOnlyPoison546()
			// r851: removal failure leaks the intercept over
			// every blocked context — blank those, not the
			// chosen tab by default (browser_shot546.go).
			c.neutraliseIDs546(neutraliseTargets851(c.contextID, unproven546, blocked851, publicOnly546, removalFailed546))
		}
		// End the BiDi session we created. Firefox keeps a session
		// alive after the socket closes and then refuses every later
		// session.new with "Maximum number of active sessions" (live
		// check 2026-12-14, Firefox 8763: a second snapshot call
		// could not connect until the browser was restarted). Ending
		// our own session makes the next call work; a session that
		// was already there (session.new refused, reused via
		// getTree) is never ended — not ours.
		if c.ownSession {
			// r338b: verdict + one bounded retry — a discarded
			// refusal silently breaks the next call with
			// "Maximum number of active sessions"
			// (browser_sessionend338b.go).
			endBiDiSession338b(2*time.Second, func(ctx context.Context, method string, params map[string]any) error {
				_, err := c.client.call(ctx, method, params)
				return err
			})
		}
		c.client.close()
	})
}

// neutralise navigates every context in extra to about:blank,
// aborting blocked/in-flight requests. r387: exactly that set —
// the chosen (owner's live) context is blanked only when it is
// in extra, or extra is empty (unknown-context poison,
// fail-closed). The browser/tab stay open; page state of the
// hostile contexts is the sacrifice.
func (c *bidiConn) neutralise(extra map[string]bool) {
	c.mu.Lock()
	ids := neutraliseTargets387(c.contextID, extra)
	c.mu.Unlock()
	c.neutraliseIDs546(ids)
}

// neutraliseIDs546 blanks exactly ids (r546: possibly none).
func (c *bidiConn) neutraliseIDs546(ids []string) {
	// r336: parallel, per-target 2s bound — a wedged hostile
	// context must not starve blanking of the others.
	neutraliseTargets336(ids, 2*time.Second, func(ctx context.Context, id string) error {
		_, err := c.client.call(ctx, "browsingContext.navigate", map[string]any{
			"context": id, "url": "about:blank", "wait": "interactive",
		})
		return err
	})
}

// handleBiDiEvent answers one network.beforeRequestSent event:
// continue public requests, fail non-public ones inside the
// browser (redirects/form posts/subresources included).
func (c *bidiConn) handleBiDiEvent(method string, params json.RawMessage) {
	if method == "browsingContext.userPromptOpened" {
		// r319: dismiss JS dialogs so they cannot hang
		// evaluate to timeout without evidence; r648: the sole
		// accept path is an owner-armed one-shot confirm
		// (c.dialogAccept648, nil on almost every action).
		hctx := c.handlerCtx
		if hctx == nil {
			hctx = context.Background()
		}
		c.recordDialog319(handleUserPrompt648(
			context.WithoutCancel(hctx), c.contextID, params,
			func(ctx context.Context, m string, prm map[string]any) error {
				_, err := c.client.call(ctx, m, prm)
				return err
			}, c.dialogAccept648, time.Now()))
		return
	}
	if method == bidiAuthEvent329 {
		if !c.interceptLeg {
			// r344b: read-only action — evidence only, never
			// poison/cancel (browser_roauth344b.go).
			c.recordDialog319(handleBiDiAuthReadOnly344b(params))
			return
		}
		// r329: cancel HTTP auth challenges (never credentials)
		// with evidence, mirroring CDP authcancel327b.
		hctx := c.handlerCtx
		if hctx == nil {
			hctx = context.Background()
		}
		ev, ok := handleBiDiAuth329(hctx, params,
			func(ctx context.Context, m string, prm map[string]any) error {
				_, err := c.client.call(ctx, m, prm)
				return err
			})
		if !ok {
			c.markUnproven546("") // r546: unknown-context unproven
			c.client.poison()     // blocked request we cannot answer
			return
		}
		c.recordDialog319(ev)
		return
	}
	if method == bidiFileDialogEvent350b {
		// r350b: evidence only, never poison/setFiles — a
		// script-opened picker must not be silent success
		// (browser_filedialog350b.go).
		c.recordDialog319(handleBiDiFileDialog350b(params, c.contextID))
		return
	}
	if method == bidiCtxDestroyedEvent357b {
		// r357b: evidence only, never poison — a tab dying
		// mid-action must not be a silent generic failure
		// (browser_ctxdestroyed357b.go).
		c.recordDialog319(handleBiDiCtxDestroyed357b(params, c.contextID))
		return
	}
	if method == bidiLogEntryEvent358 {
		// r358: evidence only, never poison — a page JS error
		// mid-action must not be silent (browser_logentry358.go).
		// Non-error / other-tab entries record nothing.
		// Restored r360b (dropped by 1402d514, see field).
		if ev, ok := handleBiDiLogEntry358(params, c.contextID); ok {
			c.recordLogEntry358(ev)
		}
		return
	}
	if method == bidiPromptClosedEvent361b {
		// r361b: evidence only, never poison — a dialog
		// accepted in the browser window must not read as
		// Orion's dismissal (browser_promptclosed361b.go).
		// Dismissals/alerts/other tabs record nothing.
		if ev, ok := handleBiDiPromptClosed361b(params, c.contextID); ok {
			c.recordDialog319(ev)
		}
		return
	}
	if method == bidiFetchErrorEvent361 {
		// r361: evidence only, never poison — a main-document
		// network failure must not shape as page content
		// (browser_fetcherror361.go). Subresource / other-tab
		// failures record nothing. Restored r363b (dropped
		// by ef7fec80, see field).
		if ev, ok := handleBiDiFetchError361(params, c.contextID); ok {
			c.recordFetchError361(ev)
		}
		return
	}
	if method == bidiDownloadEvent347b {
		// r347b: snapshot-leg download evidence only (BiDi
		// cannot cancel a download); drained beside dialog
		// evidence in the action result. Restored r352: the
		// c3c044ca filedialog promotion replaced this branch
		// instead of adding beside it.
		c.recordDialog319(browserDownloadEvidence347b(params))
		return
	}
	if method != "network.beforeRequestSent" || c.guard == nil {
		return
	}
	var p struct {
		Context   string `json:"context"`
		IsBlocked bool   `json:"isBlocked"`
		Request   struct {
			Request string `json:"request"`
			URL     string `json:"url"`
		} `json:"request"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		c.markUnproven546("") // r546: unknown-context unproven
		c.client.poison()
		return
	}
	if !p.IsBlocked {
		return
	}
	if p.Request.Request == "" {
		c.markUnproven546(p.Context) // r546
		c.client.poison()            // blocked request we cannot fail by id
		return
	}
	if p.Context != "" {
		c.mu.Lock()
		if c.blockedCtx == nil {
			c.blockedCtx = map[string]bool{}
		}
		c.blockedCtx[p.Context] = true
		c.mu.Unlock()
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c.handlerCtx), interceptVerdictTimeout)
	defer cancel()
	fail := func() bool {
		if _, err := c.client.call(ctx, "network.failRequest", map[string]any{"request": p.Request.Request}); err != nil {
			c.client.poison()
			return false
		}
		return true
	}
	if c.client.isClosing() {
		if !fail() { // teardown: verdict must land before removal, no DNS
			c.markUnproven546(p.Context) // r546: not proven public
		}
		return
	}
	markFailed := func() {
		if p.Context == "" {
			return
		}
		c.mu.Lock()
		if c.failedCtx == nil {
			c.failedCtx = map[string]bool{}
		}
		c.failedCtx[p.Context] = true
		c.mu.Unlock()
	}
	if !c.guard.acquire() {
		markFailed() // flood: verdict unproven for this context
		if !fail() {
			c.markUnproven546(p.Context) // r546
		}
		return
	}
	defer c.guard.release()
	if err := c.guard.checkRequestURL(ctx, p.Request.URL); err != nil {
		// r387: only a proven non-public target marks the
		// context hostile (blanked at teardown); benign
		// refusals fail this request closed without dooming
		// the owner's live tab (browser_teardown387.go).
		if hostileRefusal387(err) {
			markFailed()
		}
		if !fail() {
			c.markUnproven546(p.Context) // r546: refused, not public
		}
		return
	}
	if _, err := c.client.call(ctx, "network.continueRequest", map[string]any{"request": p.Request.Request}); err != nil {
		// r328b: continue verdict undelivered — the approved
		// request is still blocked and intercept removal at
		// close would release it late, unobserved. Fail it
		// closed in-browser (poison via fail() if that also
		// fails, so teardown neutralises instead) and record
		// evidence. Not markFailed: a successfully failed
		// request needs no blank-before-removal.
		fallbackOK := fail()
		if !fallbackOK {
			// r546: approved-public request — account the
			// poison so teardown does not blank the tab.
			c.markPublicPoison546()
		}
		c.guard.recordContinueFailed328b(fallbackOK)
	}
}

func connectBiDi(ctx, handlerCtx context.Context, port int, guard *browserGuard, intercept bool, wantOrigin string) (browserSessionConn, error) {
	ws, err := dialCDPWebSocket(ctx, fmt.Sprintf("ws://127.0.0.1:%d/session", port))
	if err != nil {
		return nil, err
	}
	conn := &bidiConn{guard: guard, handlerCtx: handlerCtx}
	client := newCDPClient(ws, func(method string, params json.RawMessage, sessionID string) {
		conn.handleBiDiEvent(method, params)
	})
	client.onOverflow = conn.overflowVerdict326b
	conn.client = client
	fail := func(err error) (browserSessionConn, error) {
		conn.close()
		return nil, err
	}
	_, sessionErr := client.call(ctx, "session.new", map[string]any{
		"capabilities": map[string]any{},
	})
	if sessionErr == nil {
		conn.ownSession = true
	}
	raw, err := client.call(ctx, "browsingContext.getTree", map[string]any{})
	if err != nil {
		if sessionErr != nil {
			return fail(fmt.Errorf("BiDi session.new: %w", sessionErr))
		}
		return fail(fmt.Errorf("BiDi browsingContext.getTree: %w", err))
	}
	// session.new may refuse when a BiDi session already exists on
	// this browser; a working getTree proves reuse is fine.
	var tree struct {
		Contexts []tabContext875 `json:"contexts"`
	}
	if err := json.Unmarshal(raw, &tree); err != nil || len(tree.Contexts) == 0 {
		return fail(fmt.Errorf("BiDi reported no browsing contexts (no tab open?)"))
	}
	// r875 tabhold875: no model tab selection — the unique tab
	// already on this action's approved origin is held, else
	// first tab exactly as before (browser_tabhold875.go).
	chosen := chooseTab875(tree.Contexts, wantOrigin)
	conn.contextID, conn.url = chosen.Context, chosen.URL
	// Every session action subscribes the dialog event (r326b):
	// a dialog raised during any evaluate blocks page JS, and
	// dismissing it with evidence beats a 30s generic timeout.
	// Intercept actions additionally subscribe the network
	// event and add the intercept below. Subscribe failure
	// fails fast on both legs: proceeding blind re-opens the
	// hang (dialog leg) or the SSRF escape (intercept leg).
	conn.subscribed = true // before the call: see field comment
	conn.subscribedEvents = browserSubscribeEvents326b(intercept)
	conn.interceptLeg = intercept
	// No contexts scope: intercept covers every tab,
	// including one a click/window.open creates during the
	// action (a tab-scoped intercept is a new-context
	// escape). Other tabs' requests are verdicted for the
	// action's duration only.
	if _, err := client.call(ctx, "session.subscribe", map[string]any{
		"events": conn.subscribedEvents,
	}); err != nil {
		if intercept {
			return fail(fmt.Errorf("BiDi session.subscribe (SSRF interception): %w", err))
		}
		return fail(fmt.Errorf("BiDi session.subscribe (dialog handling): %w", err))
	}
	// r329 auth leg, r344b decoupled like dialog326b: every
	// session action best-effort subscribes network.authRequired
	// (browser_roauth344b.go). Intercept wire order unchanged:
	// main subscribe, auth subscribe, addIntercept below.
	subscribeBiDiAuth344b(ctx, conn,
		func(callCtx context.Context, method string, params map[string]any) error {
			_, err := client.call(callCtx, method, params)
			return err
		})
	// r350b file-picker leg, best-effort like auth: every
	// session action subscribes input.fileDialogOpened so a
	// script-opened picker is evidence, not silent success
	// (browser_filedialog350b.go). Wire order: main subscribe,
	// auth subscribe, file-picker subscribe, addIntercept.
	subscribeBiDiFileDialog350b(ctx, conn,
		func(callCtx context.Context, method string, params map[string]any) error {
			_, err := client.call(callCtx, method, params)
			return err
		})
	// r357b tab-destroyed leg, best-effort like file-picker:
	// every session action subscribes
	// browsingContext.contextDestroyed so a tab dying
	// mid-action is evidence, not a silent generic failure
	// (browser_ctxdestroyed357b.go). Wire order: main
	// subscribe, auth, file-picker, tab-destroyed, snapshot
	// download, addIntercept.
	subscribeBiDiCtxDestroyed357b(ctx, conn,
		func(callCtx context.Context, method string, params map[string]any) error {
			_, err := client.call(callCtx, method, params)
			return err
		})
	// r358 page-error leg, best-effort like tab-destroyed:
	// every session action subscribes log.entryAdded so a page
	// JS error mid-action is evidence, not a silent blank page
	// (browser_logentry358.go). Restored r360b: dropped by the
	// loadfail promotion 1402d514 (see logEntries358 field).
	// Wire order: main subscribe, auth, file-picker,
	// tab-destroyed, page-error, download, addIntercept.
	subscribeBiDiLogEntry358(ctx, conn,
		func(callCtx context.Context, method string, params map[string]any) error {
			_, err := client.call(callCtx, method, params)
			return err
		})
	// r361b dialog-accepted leg, best-effort like page-error:
	// every session action subscribes
	// browsingContext.userPromptClosed so a dialog accepted in
	// the browser window is evidence, not a false "dismissed"
	// (browser_promptclosed361b.go). Wire order: main
	// subscribe, auth, file-picker, tab-destroyed, page-error,
	// dialog-accepted, download, addIntercept.
	subscribeBiDiPromptClosed361b(ctx, conn,
		func(callCtx context.Context, method string, params map[string]any) error {
			_, err := client.call(callCtx, method, params)
			return err
		})
	// r361 load-failure leg, best-effort like tab-destroyed:
	// every session action subscribes network.fetchError so a
	// main-document network failure is evidence, not an error
	// page shaping as content (browser_fetcherror361.go).
	// Restored r363b: dropped by the promptclosed promotion
	// ef7fec80 (see fetchError361 field). Wire order: main
	// subscribe, auth, file-picker, tab-destroyed, page-error,
	// dialog-accepted, load-failure, download, addIntercept.
	subscribeBiDiFetchError361(ctx, conn,
		func(callCtx context.Context, method string, params map[string]any) error {
			_, err := client.call(callCtx, method, params)
			return err
		})
	if intercept {
		// r353b restored r358b: intercept-leg download
		// evidence (browser_bidintercept353b.go). The helper
		// and handler survived on main 3c3b53df but this
		// subscribe call was dropped by a whole-file
		// promotion (ctxdestroyed/snapsub), leaving
		// TestBrowserBidIntercept353bNavigateSubscribes red
		// on main. Mutually exclusive with the snapshot leg
		// below: exactly one download subscribe per action.
		subscribeInterceptDownload353b(ctx, conn,
			func(callCtx context.Context, method string, params map[string]any) error {
				_, err := client.call(callCtx, method, params)
				return err
			})
	}
	if !intercept {
		// r347b: snapshot download-evidence leg, best-effort
		// (browser_snapdownload347b.go). Restored r352: the
		// c3c044ca filedialog promotion replaced this leg
		// instead of adding beside it.
		subscribeSnapDownload347b(ctx, conn,
			func(callCtx context.Context, method string, params map[string]any) error {
				_, err := client.call(callCtx, method, params)
				return err
			})
	}
	if intercept {
		// Fail closed: without per-request interception a
		// navigate/click could redirect/post to loopback/private
		// targets with the operator's cookies. Scoped to this
		// tab; removed in close().
		raw, err := client.call(ctx, "network.addIntercept", map[string]any{
			"phases": bidiInterceptPhases329,
		})
		if err != nil {
			// r329 fallback: auth phase unsupported — retry
			// SSRF-only rather than regressing the whole leg.
			raw, err = client.call(ctx, "network.addIntercept", map[string]any{
				"phases": []string{"beforeRequestSent"},
			})
			if err != nil {
				return fail(fmt.Errorf("BiDi network.addIntercept (SSRF interception): %w", err))
			}
			conn.recordDialog319(" Auth: auth-challenge interception unavailable on this browser (intercept phase refused); a login wall may block the page without further evidence.")
		}
		var res struct {
			Intercept string `json:"intercept"`
		}
		if err := json.Unmarshal(raw, &res); err != nil || res.Intercept == "" {
			return fail(fmt.Errorf("BiDi network.addIntercept returned no intercept id (SSRF interception unavailable)"))
		}
		conn.interceptID = res.Intercept
	}
	return conn, nil
}

func (c *bidiConn) navigate(ctx context.Context, rawURL string) error {
	// "interactive", not "complete": a long-poll/analytics page
	// may never reach complete and would eat the whole action
	// budget after already navigating.
	_, err := c.client.call(ctx, "browsingContext.navigate", map[string]any{
		"context": c.contextID, "url": rawURL, "wait": "interactive",
	})
	if err == nil {
		c.url = rawURL
	}
	return err
}

func (c *bidiConn) currentURL(ctx context.Context) (string, error) {
	return c.evaluate(ctx, browserLocationScript)
}

func (c *bidiConn) evaluate(ctx context.Context, expr string) (string, error) {
	raw, err := c.client.call(ctx, "script.evaluate", map[string]any{
		"expression":      expr,
		"target":          map[string]any{"context": c.contextID, "sandbox": "orion"},
		"awaitPromise":    true,
		"resultOwnership": "none",
	})
	if err != nil {
		return "", err
	}
	var res struct {
		Type   string `json:"type"`
		Result struct {
			Type  string `json:"type"`
			Value string `json:"value"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text string `json:"text"`
		} `json:"exceptionDetails"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return "", fmt.Errorf("decode BiDi evaluate reply: %w", err)
	}
	if res.Type == "exception" || res.ExceptionDetails != nil {
		text := "page script exception"
		if res.ExceptionDetails != nil && res.ExceptionDetails.Text != "" {
			text = sanitizeSessionField(res.ExceptionDetails.Text, 300)
		}
		return "", fmt.Errorf("%s", text)
	}
	return res.Result.Value, nil
}

// ---- snapshot shaping ------------------------------------------------

type sessionSnapshot struct {
	Blocked  bool   `json:"blocked"`
	Title    string `json:"title"`
	URL      string `json:"url"`
	Text     string `json:"text"`
	Elements []struct {
		Tag      string `json:"tag"`
		Role     string `json:"role"`
		Type     string `json:"type"`
		Text     string `json:"text"`
		Label    string `json:"label"`
		Selector string `json:"selector"`
		Href     string `json:"href"`
	} `json:"elements"`
}

// sessionSnapshotCapped420 is the capped snapshot (r420 chain
// cost trim; r389 titleExempt is the chain-typed value exempt
// from title redaction, empty = none). The stale-297 registry
// binds only the elements actually shown. Plain navigate/
// snapshot/verify/enter_code go through leanSessionSnapshot653
// (r653); chain/multileg keep their 420 caps.
func (t *browserTool) sessionSnapshotCapped420(ctx context.Context, conn browserSessionConn, maxChars int, titleExempt string, elementCap int) (string, error) {
	formatted, _, err := t.sessionSnapshotCore653(ctx, conn, maxChars, titleExempt, elementCap)
	return formatted, err
}

// sessionSnapshotCore653 is sessionSnapshotCapped420 also
// returning the parsed snapshot (r653: verify verdict over full
// evidence while the formatted return stays lean-capped).
func (t *browserTool) sessionSnapshotCore653(ctx context.Context, conn browserSessionConn, maxChars int, titleExempt string, elementCap int) (string, sessionSnapshot, error) {
	raw, err := conn.evaluate(ctx, browserSnapshotScriptTitleExempt389(t.deps.AccessMode, titleExempt))
	if err != nil {
		return "", sessionSnapshot{}, t.sessionError("execution", "snapshot via %s: %v", conn.engine(), err)
	}
	var snap sessionSnapshot
	if err := json.Unmarshal([]byte(raw), &snap); err != nil {
		return "", sessionSnapshot{}, t.sessionError("execution", "snapshot via %s: undecodable page reply", conn.engine())
	}
	if snap.Blocked {
		return "", sessionSnapshot{}, t.sessionError("denied", "refusing to read non-public page %s in the existing session", stripURLSecrets(snap.URL))
	}
	if err := t.checkReadablePage(ctx, snap.URL); err != nil {
		return "", sessionSnapshot{}, t.sessionError("denied", "%v", err)
	}
	origin, err := browserargs.OriginOf(snap.URL)
	if err != nil {
		// No origin, no click binding: refuse rather than
		// return a snapshot whose clicks cannot be approved
		// for a named site.
		return "", sessionSnapshot{}, t.sessionError("denied", "refusing to read page with no derivable origin in the existing session")
	}
	// r287: this verified, readable selected tab URL (snapshot, or
	// navigate's landed page) is the known observed tab — record
	// it so web_fetch cannot silently re-fetch it in place of
	// reading the tab (fetchguard287.go).
	recordActiveTab287(snap.URL, "snapshot")
	// r297: bind the shown elements' identity to this chat so
	// a later click/type by selector refuses stale instead of
	// landing on a same-origin retargeted control
	// (browser_stale297.go). Supersedes any previous snapshot.
	t.registerBrowserSnapshotCapped420(chatIDFromContext(ctx), origin, browserSessionContextID(conn), snap, elementCap)
	var b strings.Builder
	fmt.Fprintf(&b, "Page: %s\n", stripURLSecrets(snap.URL))
	fmt.Fprintf(&b, "Origin: %s (pass exactly this as expect_origin when clicking/typing/scrolling below)\n", origin)
	if title := sanitizeSessionField(snap.Title, 200); title != "" {
		fmt.Fprintf(&b, "Title: %s\n", title)
	}
	text := strings.TrimSpace(snap.Text)
	if text == "" {
		b.WriteString("\n[no visible text]\n")
	} else {
		b.WriteString("\n")
		if utf8.RuneCountInString(text) > maxChars {
			runes := []rune(text)
			b.WriteString(string(runes[:maxChars]))
			fmt.Fprintf(&b, "\n[truncated: showing %d of %d chars; raise max_chars for more]\n", maxChars, len(runes))
		} else {
			b.WriteString(text)
			b.WriteString("\n")
		}
	}
	if len(snap.Elements) > 0 {
		b.WriteString("\nInteractive elements (click by selector/text, type/scroll by selector):\n")
		for i, el := range snap.Elements {
			if i >= elementCap {
				break
			}
			label := sanitizeSessionField(el.Text, 120)
			if label == "" {
				label = sanitizeSessionField(el.Label, 120)
			}
			kind := sanitizeSessionField(el.Tag, 32)
			if el.Type != "" {
				kind += "[type=" + sanitizeSessionField(el.Type, 32) + "]"
			} else if el.Role != "" {
				kind += "[role=" + sanitizeSessionField(el.Role, 32) + "]"
			}
			fmt.Fprintf(&b, "- %s %q selector=%s", kind, label, sanitizeSessionField(el.Selector, 512))
			if el.Href != "" {
				fmt.Fprintf(&b, " href=%s", sanitizeSessionField(stripURLSecrets(el.Href), 512))
			}
			b.WriteString("\n")
		}
		if elementCap < maxSnapshotElements && len(snap.Elements) > elementCap {
			fmt.Fprintf(&b, "[elements truncated: showing %d of %d; raise max_chars for the full list]\n", elementCap, len(snap.Elements))
		}
	}
	return strings.TrimRight(b.String(), "\n"), snap, nil
}

// ---- fixed in-page scripts -------------------------------------------
// The ONLY JavaScript session actions run. Model-supplied strings
// enter as JSON literals (json.Marshal), never string concatenation
// of raw input. The snapshot script never returns detectable
// field values, cookies or storage: textarea/contenteditable
// values are read in-page solely to redact them out of the
// visible text, and editable elements report label/selector
// only, never their text.

const browserPageGuardScript = `
  const allowPrivatePage = false;
  const pageGuard = () => {
    if (location.href === "about:blank") return "";
    if (location.protocol !== "http:" && location.protocol !== "https:")
      return "refusing to act on a non-http(s) page in the existing session";
    const host = location.hostname.toLowerCase().replace(/^\[|\]$/g, "").replace(/\.$/, "");
    if (!host)
      return "refusing to act on an internal page in the existing session";
    if (!allowPrivatePage && (host === "localhost" || host.endsWith(".localhost") ||
        host.endsWith(".local") || host.endsWith(".internal") || host.endsWith(".home.arpa")))
      return "refusing to act on an internal page in the existing session";
    const m = host.match(/^(\d+)\.(\d+)\.(\d+)\.(\d+)$/);
    if (m) {
      const a = +m[1], b = +m[2];
      if (a === 0 || a >= 240 ||
          (!allowPrivatePage && (a === 10 || a === 127 ||
          (a === 172 && b >= 16 && b <= 31) || (a === 192 && b === 168) ||
          (a === 169 && b === 254) || (a === 100 && b >= 64 && b <= 127) ||
          (a === 192 && b === 0) || (a === 198 && (b === 18 || b === 19)))))
        return "refusing to act on a non-public page in the existing session";
    }
    // Whole embedding prefixes refused, no embedded-IPv4 decode:
    // ::ffff:* is IPv4-mapped (::ffff:7f00:1 is 127.0.0.1) and
    // 64:ff9b:* is NAT64 — snapshot settles wait_ms with no
    // interception, so a redirect there during the wait must be
    // refused here, not read. :: is unspecified. Colon-gated so
    // innocent names like fc.example.com stay allowed. Parity
    // with the Go guard, refused in BOTH modes (r340b): fec0/10
    // site-local (fec-fef), 2002/16 6to4 and 2001::/32 Teredo
    // (both embed IPv4; Teredo canonicalises to 2001::… or
    // 2001:0:…, never bare 2001: — public 2001:4860:… stays
    // allowed), 2001:db8/32 documentation, ff00/8 multicast.
    // Restored r343: this leg was dropped by the 9921e49b
    // whole-file promotion; full access flips only
    // allowPrivatePage, never these prefixes.
    if (host.includes(":") && (host === "::" ||
        host.startsWith("::ffff:") || host.startsWith("64:ff9b:") ||
        host.startsWith("fec") || host.startsWith("fed") ||
        host.startsWith("fee") || host.startsWith("fef") ||
        host.startsWith("2002:") || host.startsWith("2001::") ||
        host.startsWith("2001:0:") || host.startsWith("2001:db8:") ||
        host.startsWith("ff") ||
        (!allowPrivatePage && (host === "::1" ||
        host.startsWith("fe8") || host.startsWith("fe9") ||
        host.startsWith("fea") || host.startsWith("feb") ||
        host.startsWith("fc") || host.startsWith("fd")))))
      return "refusing to act on a non-public page in the existing session";
    return "";
  };
  const vis = el => {
    const r = el.getBoundingClientRect();
    if (r.width <= 0 || r.height <= 0) return false;
    let n = el;
    for (let depth = 0; n && n.nodeType === 1 && depth < 32; depth++, n = n.parentElement) {
      if (n.getAttribute && (n.getAttribute("aria-hidden") === "true" || n.hasAttribute("inert"))) return false;
      const s = getComputedStyle(n);
      if (s.display === "none" || s.visibility === "hidden" || s.opacity === "0") return false;
    }
    return true;
  };
  const esc = id => (window.CSS && CSS.escape ? CSS.escape(id) : id);
  // N-01 origin binding, canonicalised exactly as
  // browserargs.OriginOf: scheme/host lowercased, trailing host
  // dot dropped, default port omitted (location.port is ""
  // then), IPv6 hostname already bracketed, about:blank exact.
  // The verdict names no actual origin (never approved for
  // disclosure); it only says the tab moved.
  const originGuard = expected => {
    const moved = "refusing to act: the tab is no longer on the approved origin (it moved since snapshot); snapshot again";
    if (expected === "about:blank")
      return location.href === "about:blank" ? "" : moved;
    if (location.protocol !== "http:" && location.protocol !== "https:")
      return moved;
    const host = String(location.hostname || "").toLowerCase().replace(/\.$/, "");
    const current = location.protocol + "//" + host +
      (location.port ? ":" + location.port : "");
    return current === expected ? "" : moved;
  };
`

// The ForMode script variants (slice 213) flip allowPrivatePage
// in full access so snapshot/click/type/scroll work on the
// main user's own
// private pages; every other leg (non-http scheme, unspecified/
// embedding prefixes, and the password-field guard in the find
// script) is identical in both modes.
func browserSnapshotScriptForMode(mode accessmode.Mode) string {
	if mode.Full() {
		return strings.Replace(browserSnapshotScript,
			"const allowPrivatePage = false;", "const allowPrivatePage = true;", 1)
	}
	return browserSnapshotScript
}

// browserSnapshotScriptTitleExempt389 binds the r389 title
// exemption into the snapshot script. Empty = ForMode exactly.
func browserSnapshotScriptTitleExempt389(mode accessmode.Mode, exempt string) string {
	script := browserSnapshotScriptForMode(mode)
	if strings.TrimSpace(exempt) == "" {
		return script
	}
	quoted, err := json.Marshal(exempt)
	if err != nil {
		return script
	}
	return strings.Replace(script, `const titleExempt389 = "";`,
		"const titleExempt389 = "+string(quoted)+";", 1)
}

const browserSnapshotScript = `(() => { const titleExempt389 = "";` + browserPageGuardScript + browserCollectSecretsScript + submitVal383Def + `
  if (pageGuard()) return JSON.stringify({blocked: true, url: String(location.href).slice(0, 4096), title: "", text: "", elements: []});
  // Redact editable values out of everything returned (shared
  // collectSecrets: shadow/iframe/short-value/designMode all
  // fail-closed withheld). Candidates are main-document only:
  // a selector into a shadow root would not resolve anyway.
  const collected = collectSecrets();
  let overflow = collected.overflow;
  const withheld = collected.withheld;
  const redact = s => overflow ? withheld : collected.redact(s);
  const redactTitle384 = collected.redactTitle384;
  const candidates = [];
  const walker = document.createTreeWalker(document.documentElement, NodeFilter.SHOW_ELEMENT);
  let visited = 0, node;
  while ((node = walker.nextNode())) {
    if (++visited > 20000) { overflow = true; break; }
    const tag = node.tagName;
    const editable = tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT" ||
      node.isContentEditable || (node.hasAttribute && node.hasAttribute("contenteditable"));
    if (candidates.length < 5000) {
      const role = node.getAttribute && node.getAttribute("role");
      if ((tag === "A" || tag === "AREA") && node.hasAttribute("href") ||
          tag === "BUTTON" || tag === "INPUT" || tag === "SELECT" || tag === "TEXTAREA" ||
          role === "button" || role === "link" || editable)
        candidates.push(node);
    } else overflow = true;
  }
  const sel = el => {
    if (el.id) return "#" + esc(el.id);
    const parts = []; let n = el;
    while (n && n.nodeType === 1 && parts.length < 6) {
      let part = n.tagName.toLowerCase();
      const parent = n.parentElement;
      if (parent) {
        let nth = 0, same = 0, scanned = 0;
        for (let i = 0; i < parent.children.length; i++) {
          if (++scanned > 5000) return ""; // selector unprovable; text targeting still works
          const c = parent.children[i];
          if (c.tagName === n.tagName) { same++; if (c === n) nth = same; }
        }
        if (same > 1) part += ":nth-of-type(" + nth + ")";
      }
      parts.unshift(part); n = parent;
      if (n && n.id) { parts.unshift("#" + esc(n.id)); break; }
    }
    return parts.join(" > ");
  };
  const label = el => {
    const aria = el.getAttribute && el.getAttribute("aria-label");
    if (aria) return redact(aria.trim()).slice(0, 120);
    const cap383 = caption383(el);
    if (cap383) return redact(cap383.trim()).slice(0, 120);
    if (el.id) { const l = document.querySelector("label[for=" + esc(el.id) + "]");
      if (l) return redact((l.innerText || "").trim()).slice(0, 120); }
    return redact(String(el.getAttribute && (el.getAttribute("placeholder") || el.getAttribute("name") || ""))).slice(0, 120);
  };
  /*snapredact381-start*/
  // Overflow withholds page text fail-closed, but must not hide
  // a provably non-sensitive search/text field: without a
  // selector the model cannot type into the search box at all
  // (Atlas c62b498d). Whitelist only — textarea, or input type
  // ""/text/search, with no sensitive hint in its identifying
  // attributes. The reveal is structural only: derived role,
  // whitelisted type, value-free selector. Label/text stay
  // withheld and the field value is never read here.
  const safeSearch381 = el => {
    const type = String(el.getAttribute && el.getAttribute("type") || "").toLowerCase();
    if (el.tagName === "INPUT") {
      if (type !== "" && type !== "text" && type !== "search") return null;
    } else if (el.tagName !== "TEXTAREA") return null;
    const hint = ["name", "id", "aria-label", "placeholder", "autocomplete"]
      .map(n => String(el.getAttribute && el.getAttribute(n) || "")).join(" ").toLowerCase();
    if (/password|passwd|passcode|passphrase|one-time|onetime|email|e-mail|card|cc-|credit|cvv|cvc|secret|token|login|username|user-name|ssn|social-security|auth-code|verification/.test(hint) ||
        /(^|[^a-z])(otp|pwd|pin)([^a-z]|$)/.test(hint)) return null;
    const own = String(el.getAttribute && el.getAttribute("role") || "").toLowerCase();
    const name = String(el.getAttribute && el.getAttribute("name") || "").toLowerCase();
    const role = (own === "searchbox" || own === "textbox") ? own
      : (type === "search" || name === "q" || name === "query" || name === "search" ||
         hint.includes("search")) ? "searchbox" : "textbox";
    return {role, type: el.tagName === "TEXTAREA" ? "" : type};
  };
  const safeSel381 = el => {
    const tag = el.tagName.toLowerCase();
    const name = String(el.getAttribute && el.getAttribute("name") || "");
    if (/^[A-Za-z_][A-Za-z0-9_-]{0,63}$/.test(name)) {
      const byName = tag + "[name=" + name + "]";
      try { if (document.querySelectorAll(byName).length === 1) return byName; } catch (e) {}
    }
    // Structural path only: tag/nth-of-type, never id segments
    // (attribute values cannot be proven secret-free here).
    const parts = []; let n = el;
    while (n && n.nodeType === 1 && parts.length < 6) {
      let part = n.tagName.toLowerCase();
      const parent = n.parentElement;
      if (parent) {
        let nth = 0, same = 0, scanned = 0;
        for (let i = 0; i < parent.children.length; i++) {
          if (++scanned > 5000) return "";
          const c = parent.children[i];
          if (c.tagName === n.tagName) { same++; if (c === n) nth = same; }
        }
        if (same > 1) part += ":nth-of-type(" + nth + ")";
      }
      parts.unshift(part); n = parent;
    }
    return parts.join(" > ");
  };
  /*snapredact381-end*/
  const text = overflow ? withheld
    : redact((document.body && (document.body.innerText || document.body.textContent)) || "");
  const elements = [];
  for (const el of candidates) {
    if (elements.length >= 100) break;
    if (!vis(el)) continue;
    const type = (el.getAttribute && el.getAttribute("type") || "").toLowerCase();
    if (type === "hidden") continue;
    const editable = el.isContentEditable || el.tagName === "INPUT" || el.tagName === "TEXTAREA" || el.tagName === "SELECT";
    const safe = overflow ? safeSearch381(el) : null;
    elements.push({
      tag: el.tagName.toLowerCase(),
      role: safe ? safe.role : redact((el.getAttribute && el.getAttribute("role")) || "").slice(0, 64),
      type: safe ? safe.type : redact(type).slice(0, 64),
      text: editable ? "" : redact((el.innerText || el.textContent || "").trim().replace(/\s+/g, " ")).slice(0, 120),
      label: label(el),
      selector: safe ? safeSel381(el).slice(0, 512) : (overflow ? "" : redact(sel(el)).slice(0, 512)),
      href: (!overflow && el.href && /^https?:/i.test(el.href)) ? redact(String(el.href)).slice(0, 2048) : ""
    });
  }
  return JSON.stringify({
    title: redactTitle384(String(document.title || "")).slice(0, 500),
    url: String(location.href).slice(0, 4096),
    text: text.slice(0, 100000),
    elements: elements
  });
})()`

// browserFindScript is the target finder for click:
// by CSS selector, or by visible text / label / placeholder
// (exact match first, then substring; ambiguity is an error).
const browserFindScript = browserPageGuardScript + submitVal383Def + `
  const norm = s => String(s || "").trim().replace(/\s+/g, " ").toLowerCase();
  const editableOf = el => el.isContentEditable || el.tagName === "INPUT" || el.tagName === "TEXTAREA" || el.tagName === "SELECT";
  // Bounded candidate walk: querySelectorAll over a hostile page
  // materialises every match; a TreeWalker with a visited cap
  // bounds both allocation and scan time, fail-closed on overflow.
  const candidates = () => {
    const out = []; let visited = 0, overflow = false;
    const walker = document.createTreeWalker(document.documentElement, NodeFilter.SHOW_ELEMENT);
    let node;
    while ((node = walker.nextNode())) {
      if (++visited > 20000) { overflow = true; break; }
      const tag = node.tagName;
      const role = node.getAttribute && node.getAttribute("role");
      if ((tag === "A" || tag === "AREA") && node.hasAttribute("href") ||
          tag === "BUTTON" || tag === "INPUT" || tag === "SELECT" || tag === "TEXTAREA" ||
          role === "button" || role === "link" || node.isContentEditable ||
          (node.hasAttribute && node.hasAttribute("contenteditable"))) {
        if (out.length < 5000) out.push(node); else overflow = true;
      }
    }
    return {nodes: out, overflow};
  };
  const find = (selector, text) => {
    const blocked = pageGuard();
    if (blocked) return {error: blocked};
    if (selector) {
      let el; try { el = document.querySelector(selector); } catch (e) { return {error: "invalid selector"}; }
      if (!el) return {error: "no element matches selector " + selector};
      if (!vis(el)) return {error: "element matching " + selector + " is not visible"};
      return {el};
    }
    const found = candidates();
    const nodes = found.nodes.filter(vis);
    const labelOf = el => (editableOf(el) ? "" : norm(el.innerText || el.textContent)) || norm((el.getAttribute && el.getAttribute("aria-label")) || caption383(el) || (el.getAttribute && (el.getAttribute("placeholder") || el.getAttribute("name"))));
    const want = norm(text);
    let hits = nodes.filter(el => labelOf(el) === want);
    if (hits.length === 0) hits = nodes.filter(el => labelOf(el).includes(want));
    if (hits.length === 0)
      return {error: found.overflow
        ? "page too large to search safely by text; use a selector from snapshot"
        : "no visible element with text " + JSON.stringify(text) + "; snapshot first"};
    if (hits.length > 1) return {error: hits.length + " visible elements match text " + JSON.stringify(text) + "; use a selector from snapshot"};
    return {el: hits[0]};
  };
  /*credscan384-start*/
  const credentialAutocomplete = el => {
    const tokens = String(el.getAttribute && el.getAttribute("autocomplete") || "").toLowerCase().split(/\s+/);
    return tokens.some(tok => ["current-password", "new-password", "one-time-code",
      "cc-number", "cc-csc", "cc-exp", "cc-exp-month", "cc-exp-year"].includes(tok));
  };
  // r384: credential presence is decided for the TARGET field
  // and its form only, not the whole page (Atlas fail2: a huge
  // DDG page refused type into a plain search box because the
  // document-wide scan overflowed). Within the target form the
  // scan stays deep (open shadow roots and same-origin iframes
  // included) and bounded by a shared visited budget: any
  // ancestor-depth limit inside the form is a nesting bypass (a
  // login widget wrapped in 7 divs). If the budget is exceeded
  // inside the form the scan cannot prove absence: fail closed
  // for the target. Unrelated widgets elsewhere on the page no
  // longer refuse a plain search box or its submit button.
  const deepHasPassword = (root, budget, depth) => {
    if (!root) return false;
    if (depth > 8) { budget.overflow = true; return false; }
    if (root.querySelector && root.querySelector('input[type="password" i]')) return true;
    const walker = document.createTreeWalker(root, NodeFilter.SHOW_ELEMENT);
    let node;
    while ((node = walker.nextNode())) {
      if (++budget.visited > 50000) { budget.overflow = true; return false; }
      if ((node.tagName === "INPUT" || node.tagName === "SELECT" || node.tagName === "TEXTAREA") &&
          (credentialAutocomplete(node) || credentialHint384(node))) return true;
      if (node.shadowRoot) {
        if (deepHasPassword(node.shadowRoot, budget, depth + 1)) return true;
      } else if (node.tagName && node.tagName.includes("-")) {
        // Hyphenated custom element with no open shadow root may
        // hide a closed-shadow credential field. A closed shadow
        // on a non-custom host is undetectable: documented
        // residual in the file header, not proven absence.
        budget.overflow = true;
      }
      if (node.tagName === "IFRAME") {
        let doc = null;
        try { doc = node.contentDocument; } catch (e) { doc = null; }
        if (!doc) budget.overflow = true; // cross-origin frame may hold a credential field
        else if (deepHasPassword(doc, budget, depth + 1)) return true;
      }
    }
    return false;
  };
  // Credential hint (r384, tightened r496): name/id/aria-label/
  // placeholder/autocomplete plus associated label text marking
  // a field as a credential field even when its type is plain
  // text (e.g. name=user_password, label "Password"). Applied
  // to the target AND to form siblings (form.elements and the
  // deep walker above; the walker only calls this after the
  // const below is initialized). Identifier attrs are tokenized
  // (snake/kebab/camel) and matched as credential token
  // sequences; phrase attrs match credential phrases only.
  // Bare token/card/secret as a topic no longer refuses
  // (card_size, secret_question, "Search token prices" pass),
  // while a field actually named token/secret still does.
  const credentialHint384 = el => {
    const attr = n => String(el.getAttribute && el.getAttribute(n) || "");
    const strong = ["password", "passwd", "pwd", "passcode",
      "passphrase", "otp", "pin", "cvv", "cvc"];
    const seqs = [["one", "time"], ["verification", "code"],
      ["auth", "code"], ["credit", "card"], ["card", "number"],
      ["card", "num"], ["card", "no"], ["secret", "key"],
      ["secret", "answer"], ["security", "answer"],
      ["client", "secret"], ["api", "secret"], ["api", "key"],
      ["private", "key"], ["access", "token"], ["auth", "token"],
      ["api", "token"], ["cc", "number"], ["cc", "csc"],
      ["cc", "exp"]];
    for (const n of ["name", "id", "autocomplete"]) {
      const toks = attr(n).replace(/([a-z0-9])([A-Z])/g, "$1 $2")
        .toLowerCase().split(/[^a-z0-9]+/).filter(Boolean);
      if (toks.some(t => strong.includes(t) ||
          /password|passwd|passcode|passphrase/.test(t))) return true;
      if (seqs.some(s => toks.some((t, i) =>
          s.every((w, k) => toks[i + k] === w)))) return true;
      if (toks.length === 1 && (toks[0] === "token" ||
          toks[0] === "secret")) return true;
    }
    const parts = [attr("aria-label"), attr("placeholder")];
    if (el.id) {
      try {
        const l = document.querySelector("label[for=" + esc(el.id) + "]");
        if (l) parts.push(l.innerText || l.textContent || "");
      } catch (e) {}
    }
    const wrap = el.closest && el.closest("label");
    if (wrap) parts.push(wrap.innerText || wrap.textContent || "");
    const phrase = parts.join(" ").toLowerCase();
    if (/password|passwd|passcode|passphrase|one[- ]time|verification code|auth code|credit card|card number|secret key|access token|\bcvv\b|\bcvc\b|\botp\b|\bpin\b/.test(phrase))
      return true;
    const words = phrase.split(/[^a-z0-9]+/).filter(Boolean);
    return words.length > 0 && words.length <= 2 &&
      words.some(w => w === "token" || w === "secret");
  };
  const passwordGuard = el => {
    const type = (el.getAttribute && el.getAttribute("type") || "").toLowerCase();
    if (type === "password" || type === "file" || credentialAutocomplete(el) ||
        credentialHint384(el))
      return "refusing to interact with a credential/file field (password/OTP/payment/file picker)";
    const form = el.form || (el.closest && el.closest("form"));
    if (!form) return "";
    // Controls associated via form= live outside the form
    // subtree; form.elements covers them.
    const els = form.elements;
    if (els) {
      if (els.length > 5000)
        return "refusing to act: target form too large to prove it contains no credential field";
      for (let i = 0; i < els.length; i++) {
        const c = els[i];
        const ct = String(c.getAttribute && c.getAttribute("type") || "").toLowerCase();
        if (ct === "password" || credentialAutocomplete(c) ||
            ((c.tagName === "INPUT" || c.tagName === "SELECT" ||
              c.tagName === "TEXTAREA") && credentialHint384(c)))
          return "refusing to act in a form containing a password/OTP/payment field (credential entry and submit are the operator's, not the agent's)";
      }
    }
    const budget = {visited: 0, overflow: false};
    if (deepHasPassword(form, budget, 0))
      return "refusing to act in a form containing a password/OTP/payment field (credential entry and submit are the operator's, not the agent's)";
    if (budget.overflow)
      return "refusing to act: target form too large to prove it contains no credential field";
    return "";
  };
  /*credscan384-end*/
  // Label activation forwarding: clicking a <label> activates
  // its labeled control, which may live in a form/target the
  // label itself does not — checks must cover the control too.
  const labeledControl = el => {
    const label = el.tagName === "LABEL" ? el : (el.closest && el.closest("label"));
    if (!label) return null;
    if (label.control) return label.control;
    const forId = label.getAttribute && label.getAttribute("for");
    return forId ? document.getElementById(forId) : null;
  };
  const describe = el => ({
    ok: true, tag: el.tagName.toLowerCase(),
    text: (editableOf(el) ? caption383(el) : (el.innerText || el.textContent || "")).trim().replace(/\s+/g, " ").slice(0, 120),
    selector: el.id ? "#" + esc(el.id) : el.tagName.toLowerCase()
  });
`

func jsLiteral(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func browserClickScript(selector, text, expectOrigin string) string {
	return browserClickScriptForMode(accessmode.Default, selector, text, expectOrigin)
}

func browserClickScriptForMode(mode accessmode.Mode, selector, text, expectOrigin string) string {
	return browserClickScriptBound297(mode, selector, text, expectOrigin, nil)
}

// browserClickScriptBound297 is the click script with the r297
// snapshot-identity leg: identity nil keeps the script
// byte-identical to the unbound form.
func browserClickScriptBound297(mode accessmode.Mode, selector, text, expectOrigin string, identity *browserElementIdentity297) string {
	return browserClickScriptBound297Mode312(mode, selector, text, expectOrigin, identity, false)
}

// browserClickScriptBound297Mode312 adds the r312 probe mode:
// probe=true replaces only the final DOM click with a coords
// return (trusted input, browser_trusted312.go); every guard
// before it is identical. probe=false is byte-identical legacy.
func browserClickScriptBound297Mode312(mode accessmode.Mode, selector, text, expectOrigin string, identity *browserElementIdentity297, probe312 bool) string {
	find := browserFindScript
	if mode.Full() {
		find = strings.Replace(find,
			"const allowPrivatePage = false;", "const allowPrivatePage = true;", 1)
	}
	return `(async () => {` + find + actionGate306Def + readback309Def + stable308Def + stale297GuardDef(identity) + `
  // Origin first, before the element search reads anything on
  // a page the operator did not approve; validate() re-checks
  // it after scrolling, immediately before the click.
  const originErr = originGuard(` + jsLiteral(expectOrigin) + `);
  if (originErr) return JSON.stringify({ok: false, error: originErr});
  const found = find306(` + jsLiteral(selector) + `, ` + jsLiteral(text) + `);
  if (found.error) return JSON.stringify({ok: false, error: found.error});
  // New-context / escape guard, whole class: effective target
  // resolves element target -> formtarget -> form target ->
  // <base target> -> _self, for anchors AND image-map areas;
  // download/ping and non-http(s) href/form actions escape the
  // intercepted tab or execute script. Label activation
  // forwarding is checked on the labeled control too.
  const baseTarget = () => {
    const b = document.querySelector("base[target]");
    return b ? b.getAttribute("target") : null;
  };
  const effTarget = attrVal => {
    let t = attrVal;
    if (t === null) t = baseTarget();
    if (t === null) return "_self";
    t = String(t).trim().toLowerCase();
    return t === "" ? "_self" : t;
  };
  const badTarget = t => !["_self", "_top", "_parent"].includes(t);
  const newTabError = "refusing click that opens a new tab or download (outside interception scope); navigate explicitly instead";
  const checkEscape = el => {
    const anchor = el.closest && el.closest("a[href],area[href]");
    if (anchor) {
      if (anchor.hasAttribute("download") || anchor.hasAttribute("ping")) return newTabError;
      const href = anchor.getAttribute("href") || "";
      if (!href.startsWith("#")) {
        let proto = "";
        try { proto = new URL(href, location.href).protocol; } catch (e) {}
        if (proto !== "http:" && proto !== "https:")
          return "refusing click on a non-http(s) link (javascript:/data:/mailto:/file: escape interception scope)";
      }
      if (badTarget(effTarget(anchor.getAttribute("target")))) return newTabError;
    }
    const form = el.form || (el.closest && el.closest("form"));
    if (el.hasAttribute && el.hasAttribute("formtarget")) {
      if (badTarget(effTarget(el.getAttribute("formtarget")))) return newTabError;
    } else if (form && badTarget(effTarget(form.getAttribute("target")))) return newTabError;
    const action = (el.getAttribute && el.getAttribute("formaction")) ||
      (form && form.getAttribute("action")) || "";
    if (action) {
      let proto = "";
      try { proto = new URL(action, location.href).protocol; } catch (e) {}
      if (proto !== "http:" && proto !== "https:")
        return "refusing submit to a non-http(s) form action (outside interception scope)";
    }
    return "";
  };
  const validate = () => {
    const originErr = originGuard(` + jsLiteral(expectOrigin) + `);
    if (originErr) return originErr;
    const guard = passwordGuard(found.el);
    if (guard) return guard;
` + stale297Check(identity) + `    if (!found.el.isConnected || !vis(found.el)) return "element is no longer visible";
    if (found.el.disabled || found.el.getAttribute("aria-disabled") === "true")
      return "element is disabled";
    const escErr = checkEscape(found.el);
    if (escErr) return escErr;
    const control = labeledControl(found.el);
    if (control && control !== found.el) {
      const cGuard = passwordGuard(control);
      if (cGuard) return cGuard;
      if (control.disabled) return "labeled control is disabled";
      const cType = (control.getAttribute && control.getAttribute("type") || "").toLowerCase();
      if (cType === "file" || cType === "password")
        return "refusing click that activates a " + cType + " control via its label";
      const cEsc = checkEscape(control);
      if (cEsc) return cEsc;
    }
    return "";
  };
  let err = validate();
  if (err) return JSON.stringify({ok: false, error: err});
  found.el.scrollIntoView({block: "center"});
  // Scroll handlers run synchronously and may mutate the DOM
  // (add a credential field, retarget the link): re-validate
  // immediately before the click, not only before scrolling.
  err = validate();
  if (err) return JSON.stringify({ok: false, error: err});
  err = gate306(found.el);
  if (err) return JSON.stringify({ok: false, error: err});
  // r308 stable leg (rebased r311 union): bounded wait for the
  // bounding box to settle (smooth-scroll/animation/layout
  // shift), then re-validate and re-gate — the wait is a
  // mutation window — before acting in this turn.
  err = await waitStable308(found.el);
  if (err) return JSON.stringify({ok: false, error: err});
  err = validate();
  if (err) return JSON.stringify({ok: false, error: err});
  err = gate306(found.el);
  if (err) return JSON.stringify({ok: false, error: err});
` + browserClickAct312(probe312) + `
})()`
}

// browserTypeScript fills one editable element by selector.
// Same guard stack as click: origin first, find, passwordGuard
// (target credential/file/autocomplete/hint + target-form
// credential presence, r384), re-validate after scrollIntoView in the same JS
// turn as the fill. Value is set through the native prototype
// setter so framework value-trackers see the change, then
// input+change fire. No Enter, no submit, no form.requestSubmit:
// submitting is click's separately approved job. The reply
// never carries the value.
func browserTypeScript(selector, value, expectOrigin string) string {
	return browserTypeScriptForMode(accessmode.Default, selector, value, expectOrigin)
}

func browserTypeScriptForMode(mode accessmode.Mode, selector, value, expectOrigin string) string {
	return browserTypeScriptBound297(mode, selector, value, expectOrigin, nil)
}

// browserTypeScriptBound297 is the type script with the r297
// snapshot-identity leg: identity nil keeps the script
// byte-identical to the unbound form.
func browserTypeScriptBound297(mode accessmode.Mode, selector, value, expectOrigin string, identity *browserElementIdentity297) string {
	return browserTypeScriptBound297Mode564(mode, selector, value, expectOrigin, identity, typeActLegacy564)
}

// browserTypeScriptBound297Mode564 adds the r564 probe and
// readback final acts (browser_humantype564.go): the guard
// stack is identical in every mode, only the final act
// differs; legacy mode is byte-identical to pre-r564.
func browserTypeScriptBound297Mode564(mode accessmode.Mode, selector, value, expectOrigin string, identity *browserElementIdentity297, act564 int) string {
	find := browserFindScript
	if mode.Full() {
		find = strings.Replace(find,
			"const allowPrivatePage = false;", "const allowPrivatePage = true;", 1)
	}
	return `(async () => {` + find + actionGate306Def + readback309Def + stable308Def + stale297GuardDef(identity) + `
  const originErr = originGuard(` + jsLiteral(expectOrigin) + `);
  if (originErr) return JSON.stringify({ok: false, error: originErr});
  const found = find306(` + jsLiteral(selector) + `, "");
  if (found.error) return JSON.stringify({ok: false, error: found.error});
  const validate = () => {
    const oErr = originGuard(` + jsLiteral(expectOrigin) + `);
    if (oErr) return oErr;
    const guard = passwordGuard(found.el);
    if (guard) return guard;
` + stale297Check(identity) + `    if (!found.el.isConnected || !vis(found.el)) return "element is no longer visible";
    if (!editableOf(found.el)) return "element is not an editable field (input/textarea/select/contenteditable); snapshot first";
    if (found.el.disabled || found.el.getAttribute("aria-disabled") === "true")
      return "element is disabled";
    if (found.el.readOnly) return "element is read-only";
    const type = (found.el.getAttribute && found.el.getAttribute("type") || "").toLowerCase();
    if (["checkbox", "radio", "button", "submit", "reset", "image", "hidden", "file", "password"].includes(type))
      return "refusing to type into a " + type + " input; click it instead";
    return "";
  };
  let err = validate();
  if (err) return JSON.stringify({ok: false, error: err});
  found.el.scrollIntoView({block: "center"});
  err = validate();
  if (err) return JSON.stringify({ok: false, error: err});
  err = gate306(found.el);
  if (err) return JSON.stringify({ok: false, error: err});
  // r308 stable leg (rebased r311 union): bounded settle wait,
  // then re-validate and re-gate (the wait is a mutation
  // window) before filling in this turn.
  err = await waitStable308(found.el);
  if (err) return JSON.stringify({ok: false, error: err});
  err = validate();
  if (err) return JSON.stringify({ok: false, error: err});
  err = gate306(found.el);
  if (err) return JSON.stringify({ok: false, error: err});
` + browserTypeAct564(act564, value) + `
})()`
}

// browserScrollScript scrolls the page one viewport up/down, or
// one element into view. Origin-bound like click/type; no
// credential guard (scroll submits nothing — click's own
// scrollIntoView already scrolls on credential pages).
func browserScrollScript(selector, direction, expectOrigin string) string {
	return browserScrollScriptForMode(accessmode.Default, selector, direction, expectOrigin)
}

func browserScrollScriptForMode(mode accessmode.Mode, selector, direction, expectOrigin string) string {
	find := browserFindScript
	if mode.Full() {
		find = strings.Replace(find,
			"const allowPrivatePage = false;", "const allowPrivatePage = true;", 1)
	}
	return `(() => {` + find + actionGate306Def + `
  const originErr = originGuard(` + jsLiteral(expectOrigin) + `);
  if (originErr) return JSON.stringify({ok: false, error: originErr});
  const blocked = pageGuard();
  if (blocked) return JSON.stringify({ok: false, error: blocked});
  const selector = ` + jsLiteral(selector) + `;
  let out = {ok: true};
  if (selector) {
    const found = find306(selector, "");
    if (found.error) return JSON.stringify({ok: false, error: found.error});
    const oErr = originGuard(` + jsLiteral(expectOrigin) + `);
    if (oErr) return JSON.stringify({ok: false, error: oErr});
    found.el.scrollIntoView({block: "center"});
    out.selector = found.el.id ? "#" + esc(found.el.id) : selector;
  } else {
    const dir = ` + jsLiteral(direction) + ` === "up" ? -1 : 1;
    window.scrollBy(0, dir * Math.max(200, Math.floor(window.innerHeight * 0.9)));
  }
  out.scrollY = Math.round(window.scrollY || 0);
  out.scrollHeight = Math.round((document.documentElement && document.documentElement.scrollHeight) || 0);
  return JSON.stringify(out);
})()`
}
