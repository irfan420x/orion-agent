package tools

// r662 browser gap: multileg652 leg-failure recovery steer
// (benchmark 4df03ca7). finish() stop paths stated legs done /
// NOT performed but never restated the remaining legs nor said
// do-not-repeat done legs, so a recovering model could re-issue
// the whole chain and repeat a done state-changing click
// (Cancel/confirm). Pure platform-independent core
// (Windows-ready: strings only, ports unchanged; wiring is the
// one finish() call in browser_multileg652.go). Never names a
// moved-to origin; navigate targets are secret-stripped.

import (
	"errors"
	"fmt"
	"strings"

	"github.com/irfan/orion/internal/browserargs"
)

// errBrowserClickNotDispatched680 marks a trusted-click probe
// failure (r680): the probe only scrolls and returns coords, so
// evaluate transport error / undecodable probe reply means the
// click was provably NOT performed — chain resume may re-run
// the leg directly instead of terminal-UNKNOWN verification.
// Legacy DOM and trusted-dispatch failures never carry it
// (those may have landed).
var errBrowserClickNotDispatched680 = errors.New("browser click not dispatched")

// chainResumeSteer662 returns the recovery steer for a chain
// stopped after `done` legs, or "" when every leg is done.
func chainResumeSteer662(steps []browserargs.ChainStep652, done int) string {
	if done < 0 {
		done = 0
	}
	if done >= len(steps) {
		return ""
	}
	var b strings.Builder
	if done == 0 {
		// r668: "leg(s) 1-0" was a nonsense range.
		b.WriteString(" Recovery: No leg is done yet. Fix the stop cause first (snapshot; if the tab moved, approve the new origin), then resume with ONLY the remaining leg(s):")
	} else {
		fmt.Fprintf(&b, " Recovery: do NOT repeat leg(s) 1-%d already done (a repeated click can re-trigger a state change). Fix the stop cause first (snapshot; if the tab moved, approve the new origin), then resume with ONLY the remaining leg(s):", done)
	}
	b.WriteString(chainLegList668(steps, done))
	if len(steps)-done == 1 && steps[done].Kind == "assert_text" {
		// r682: the remaining leg is the read-only assertion —
		// a single verify call, never a click/navigate.
		b.WriteString(" One leg remains: run it as a single verify with that text on the approved origin; do not claim success without its VERIFY PASS.")
	} else if len(steps)-done == 1 {
		b.WriteString(" One leg remains: run it as a single click/navigate (a chain needs at least 2 legs), then verify the final state.")
	} else {
		b.WriteString(" Run them as one new chain on the approved origin, then verify the final state.")
	}
	return b.String()
}

// chainLegList668 lists legs from index `from`, secret-stripped.
func chainLegList668(steps []browserargs.ChainStep652, from int) string {
	var b strings.Builder
	for i := from; i < len(steps); i++ {
		leg := steps[i]
		target := sanitizeSessionField(leg.Target, 128)
		if leg.Kind == "navigate_url" {
			target = sanitizeSessionField(stripURLSecrets(leg.Target), 256)
		}
		fmt.Fprintf(&b, " leg %d/%d %s %q;", i+1, len(steps),
			sanitizeSessionField(leg.Kind, 32), target)
	}
	return b.String()
}

// scrubErrURLs674 strips secrets from http(s) URLs embedded
// in free error text (r674, Vega chain668 residual 4):
// engine navigate/click/settle errors embed the full URL,
// and in an email-code login that URL carries the one-time
// code in query/fragment/userinfo. Pure strings core
// (Windows-ready). Text with no secret-bearing URL is
// returned byte-identical.
func scrubErrURLs674(s string) string {
	var b strings.Builder
	for {
		// r675: scheme search is case-insensitive; engine
		// errors may embed HTTPS://host/cb?code=... verbatim.
		i := indexFold675(s, "http://")
		if j := indexFold675(s, "https://"); j >= 0 && (i < 0 || j < i) {
			i = j
		}
		if i < 0 {
			b.WriteString(s)
			return b.String()
		}
		b.WriteString(s[:i])
		rest := s[i:]
		end := strings.IndexFunc(rest, func(r rune) bool {
			return r == ' ' || r == '\t' || r == '\n' || r == '\r' ||
				r == '"' || r == '\'' || r == '<' || r == '>' || r == '`'
		})
		if end < 0 {
			end = len(rest)
		}
		token := rest[:end]
		// Trailing sentence punctuation is not part of the URL.
		trimmed := strings.TrimRight(token, ".,;:!?)]}")
		b.WriteString(stripURLSecrets(trimmed))
		b.WriteString(token[len(trimmed):])
		s = rest[end:]
	}
}

// indexFold675 is strings.Index with ASCII case folding on
// the needle (pure, Windows-ready).
func indexFold675(s, needle string) int {
	for i := 0; i+len(needle) <= len(s); i++ {
		if strings.EqualFold(s[i:i+len(needle)], needle) {
			return i
		}
	}
	return -1
}

// chainWrap668 appends steer to err, preserving ToolError
// kind/tool and the errors.Is chain (sentinels stay terminal).
func chainWrap668(err error, steer string) error {
	if err == nil || steer == "" {
		return err
	}
	var te *ToolError
	if errors.As(err, &te) {
		if te.Err == nil {
			// r674 residual 2: was %!w(<nil>).
			return &ToolError{Tool: te.Tool, Kind: te.Kind,
				Err: fmt.Errorf("chain stopped.%s", steer)}
		}
		if scrubbed := scrubErrURLs674(te.Err.Error()); scrubbed != te.Err.Error() {
			// Rebuild from scrubbed text: wrapping the raw
			// error would re-embed the secret. Keep the
			// classification sentinels (r680).
			return &ToolError{Tool: te.Tool, Kind: te.Kind,
				Err: chainSentinels680(err, scrubbed, steer)}
		}
		return &ToolError{Tool: te.Tool, Kind: te.Kind,
			Err: fmt.Errorf("%w.%s", te.Err, steer)}
	}
	if scrubbed := scrubErrURLs674(err.Error()); scrubbed != err.Error() {
		return chainSentinels680(err, scrubbed, steer)
	}
	return fmt.Errorf("%w.%s", err, steer)
}

// chainSentinels680 rebuilds scrubbed error text + steer,
// preserving classification sentinels through the rebuild.
func chainSentinels680(err error, scrubbed, steer string) error {
	inner := fmt.Errorf("%s.%s", scrubbed, steer)
	for _, sentinel := range []error{
		errBrowserNavigateMayHaveLanded,
		errBrowserClickNotDispatched680,
	} {
		if errors.Is(err, sentinel) {
			inner = fmt.Errorf("%w (%w)", inner, sentinel)
		}
	}
	return inner
}

// chainFail668 wraps a known-not-performed leg failure with the
// resume inventory (r668: execution-error returns bypassed the
// r662 finish()-only steer, inviting whole-chain repeats).
func chainFail668(err error, steps []browserargs.ChainStep652, done int) error {
	return chainWrap668(err, chainResumeSteer662(steps, done))
}

// chainUnknown668 wraps a terminal-unknown leg failure: leg i
// may have landed, so neither it nor done legs may be repeated
// before snapshot verification decides the resume point.
func chainUnknown668(err error, steps []browserargs.ChainStep652, done, i int) error {
	if i < 0 || i >= len(steps) {
		return chainFail668(err, steps, done)
	}
	var b strings.Builder
	fmt.Fprintf(&b, " Recovery: leg %d/%d outcome UNKNOWN (it may have landed); snapshot and verify the page state first. do NOT repeat", i+1, len(steps))
	if done > 0 {
		fmt.Fprintf(&b, " leg(s) 1-%d already done nor", done)
	}
	if i == len(steps)-1 {
		// r673: last leg — "resume after it" + listing it as
		// remaining invited repeating the final state-changing
		// leg (benchmark cancel/verify). Terminal wording:
		// landed means complete, verify only; not landed
		// means that one leg alone, never a new chain.
		fmt.Fprintf(&b, " leg %d/%d until verified. It is the last leg (%s): if it landed, the chain is complete and nothing remains — do NOT run another chain or click, only verify the final state. If it did not land, run ONLY that leg as a single click/navigate (a chain needs at least 2 legs), then verify the final state.",
			i+1, len(steps),
			strings.TrimSuffix(strings.TrimSpace(chainLegList668(steps, i)), ";"))
		return chainWrap668(err, b.String())
	}
	fmt.Fprintf(&b, " leg %d/%d until verified. If it did not land, resume from leg %d/%d; if it landed, resume after it. Remaining leg(s):%s",
		i+1, len(steps), i+1, len(steps), chainLegList668(steps, i))
	return chainWrap668(err, b.String())
}
