package tools

// r652 browser gap #3: multi-leg account navigation in ONE
// call (benchmark 4df03ca7). Sequential click/navigate legs on
// the one approved origin (browserargs chain action), origin
// re-checked before EVERY leg, ONE final snapshot, compact
// per-leg verdict — no snapshot dump per leg, no model step
// per leg. Click legs run the full browserClick312 guard
// stack; navigate legs the session navigate guard; the r647
// grant rides/creates as one use for the whole chain (gate),
// and an armed accept_dialog is consumed at connect like a
// click, so a confirm-gated final leg works in-chain.
//
// r682 chainverify682: a final assert_text leg asserts the end
// state in finish() over FULL snapshot evidence (verifyState650
// + fullEvidence653, same core as the standalone verify action):
// PASS returns the verdict with NO snapshot dump, FAIL keeps the
// capped snapshot for diagnosis, a stopped chain never claims
// verify. That folds the separate verify call (provider step +
// lean snapshot) into the mutating chain call.
//
// Stop semantics: origin move or in-page click refusal stops
// the chain with legs done / NOT performed stated. Snapshot
// only when the tab is still on the approved origin — a moved
// tab is never read or named (leak boundary, N-01). Execution
// errors carry the r662/r668 recovery steer (known-not-
// performed resumes remaining legs only; terminal-unknown
// legs, incl. the r673 last-leg terminal wording, must be
// snapshot-verified before any repeat).

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/irfan/orion/internal/browserargs"
)

func (t *browserTool) browserChain652(ctx context.Context, conn browserSessionConn, a browserargs.Args, settle func() error) (string, error) {
	head := fmt.Sprintf("Browser session (%s): chain on %s", conn.engine(), a.ExpectOrigin)
	var verdict strings.Builder
	done := 0
	// r682: the verify leg is performed in finish() over the
	// final snapshot evidence, so the loop never counts it done;
	// finish counts it only when the verdict actually ran.
	verifyTarget682 := ""
	if n := len(a.Steps652); n > 0 && a.Steps652[n-1].Kind == "assert_text" {
		verifyTarget682 = a.Steps652[n-1].Target
	}
	finish := func(stop string) (string, error) {
		// r662: a stopped chain carries the resume steer
		// (remaining legs only, never repeat done legs);
		// success (stop == "") stays byte-identical.
		steer := ""
		if stop != "" {
			steer = chainResumeSteer662(a.Steps652, done)
		}
		// r680: stop text embeds denied/navigate error text
		// verbatim; scrub URL secrets like chainWrap668 does.
		text := fmt.Sprintf("%s: %d/%d legs done.%s%s%s%s",
			head, done, len(a.Steps652), verdict.String(), scrubErrURLs674(stop), steer, browserDialogEvidence319(conn))
		// r682: a verify leg that never ran must say so — the
		// page text below is not a verdict.
		verifyPending682 := ""
		if verifyTarget682 != "" && stop != "" {
			verifyPending682 = " Verify leg NOT performed; do not claim success."
		}
		// Final snapshot only on the approved origin.
		loc, err := conn.currentURL(ctx)
		if err != nil {
			return text + verifyPending682 + " Final page could not be read; snapshot again.", nil
		}
		if origin, oerr := browserargs.OriginOf(loc); oerr != nil || origin != a.ExpectOrigin {
			return text + verifyPending682 + " Tab is no longer on the approved origin; snapshot and approve the new origin to continue.", nil
		}
		if err := t.checkReadablePage(ctx, loc); err != nil {
			return text + verifyPending682 + " Final page is not a readable public page; snapshot again after navigating to a public page.", nil
		}
		textChars, elementCap := chainSnapshotCaps420(a)
		snap, parsed, serr := t.sessionSnapshotCore653(ctx, conn, textChars, "", elementCap)
		if serr != nil {
			pending := verifyPending682
			if verifyTarget682 != "" && stop == "" {
				// Mutating legs landed but evidence failed:
				// verify alone remains, resume steer says how.
				pending = " Verify leg NOT performed; do not claim success." + chainResumeSteer662(a.Steps652, done)
			}
			return text + pending + fmt.Sprintf(" Snapshot failed: %s", scrubErrURLs674(serr.Error())), nil
		}
		if verifyTarget682 != "" && stop == "" {
			// r682: verdict over FULL evidence (phrase past the
			// snapshot cap still counts); PASS omits the dump,
			// FAIL keeps it for diagnosis. Leg count includes
			// the performed verify leg either way.
			v, pass := verifyState650(verifyTarget682, a.ExpectOrigin, fullEvidence653(parsed))
			text = fmt.Sprintf("%s: %d/%d legs done.%s%s %s",
				head, done+1, len(a.Steps652), verdict.String(), browserDialogEvidence319(conn), v)
			if pass {
				return stampVerifyTask862(ctx, text), nil
			}
			return stampVerifyTask862(ctx, text) + "\n" + snap, nil
		}
		return text + verifyPending682 + "\n" + snap, nil
	}

	for i, leg := range a.Steps652 {
		// Origin re-check before every leg (generic refusal,
		// approved origin only — never the moved-to page).
		loc, err := conn.currentURL(ctx)
		if err != nil {
			return "", chainFail668(t.sessionError("execution",
				"chain leg %d/%d: current page URL could not be read via %s; leg NOT performed; snapshot again", i+1, len(a.Steps652), conn.engine()), a.Steps652, done)
		}
		if origin, oerr := browserargs.OriginOf(loc); oerr != nil || origin != a.ExpectOrigin {
			return finish(fmt.Sprintf(" Leg %d/%d and later NOT performed: tab moved off the approved origin %s.", i+1, len(a.Steps652), a.ExpectOrigin))
		}
		if err := t.checkReadablePage(ctx, loc); err != nil {
			return finish(fmt.Sprintf(" Leg %d/%d and later NOT performed: page on %s is not a readable public page.", i+1, len(a.Steps652), a.ExpectOrigin))
		}
		switch leg.Kind {
		case "click_text", "click_selector":
			click := browserargs.Args{Action: "click", ExpectOrigin: a.ExpectOrigin}
			if leg.Kind == "click_text" {
				click.Text = leg.Target
			} else {
				click.Selector = leg.Target
			}
			res, trusted, err := t.browserClick312(ctx, conn, click, nil)
			if err != nil {
				var te *ToolError
				if errors.As(err, &te) && te.Kind == "denied" {
					return finish(fmt.Sprintf(" Leg %d/%d click NOT performed: %v; later legs not attempted.", i+1, len(a.Steps652), te.Err))
				}
				if errors.Is(err, errBrowserClickNotDispatched680) {
					// r680: probe failed before dispatch; leg
					// provably NOT performed, resume remaining
					// (incl. this leg) without UNKNOWN branch.
					return "", chainFail668(err, a.Steps652, done)
				}
				return "", chainUnknown668(err, a.Steps652, done, i)
			}
			if err := settle(); err != nil {
				return "", chainUnknown668(t.sessionError("execution", "%v", err), a.Steps652, done, i)
			}
			stillLoading, _ := browserChainWait383b(ctx, conn, loc)
			label := sanitizeSessionField(res.Text, 80)
			if label == "" {
				label = sanitizeSessionField(res.Selector, 80)
			}
			trustedNote := ""
			if trusted {
				trustedNote = " via trusted input"
			}
			fmt.Fprintf(&verdict, " leg %d/%d clicked <%s> %s%s.", i+1, len(a.Steps652),
				sanitizeSessionField(res.Tag, 32), label, trustedNote)
			if stillLoading {
				verdict.WriteString(" (still loading)")
			}
		case "navigate_url":
			if err := t.checkSessionNavigateURL(ctx, leg.Target); err != nil {
				return finish(fmt.Sprintf(" Leg %d/%d navigate NOT performed: %v; later legs not attempted.", i+1, len(a.Steps652), err))
			}
			if err := conn.navigate(ctx, leg.Target); err != nil {
				if browserNavigateMayHaveLanded(err) {
					return "", chainUnknown668(browserNavigateMayHaveLandedError(conn.engine(), leg.Target, err), a.Steps652, done, i)
				}
				return "", chainFail668(t.sessionError("execution", "chain leg %d/%d navigate via %s: %v", i+1, len(a.Steps652), conn.engine(), err), a.Steps652, done)
			}
			if err := settle(); err != nil {
				return "", chainUnknown668(t.sessionError("execution", "%v", err), a.Steps652, done, i)
			}
			stillLoading, _ := browserChainWait383b(ctx, conn, loc)
			fmt.Fprintf(&verdict, " leg %d/%d navigated %s.", i+1, len(a.Steps652), stripURLSecrets(leg.Target))
			if stillLoading {
				verdict.WriteString(" (still loading)")
			}
		case "assert_text":
			// r682: read-only assertion; performed in finish()
			// over the final evidence (origin/readable re-checks
			// above already ran for this leg). Not counted done
			// here — finish counts it only if the verdict ran.
			continue
		}
		done++
	}
	return finish("")
}
