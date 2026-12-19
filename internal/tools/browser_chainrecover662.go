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
	"fmt"
	"strings"

	"github.com/irfan/orion/internal/browserargs"
)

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
	fmt.Fprintf(&b, " Recovery: do NOT repeat leg(s) 1-%d already done (a repeated click can re-trigger a state change). Fix the stop cause first (snapshot; if the tab moved, approve the new origin), then resume with ONLY the remaining leg(s):", done)
	for i := done; i < len(steps); i++ {
		leg := steps[i]
		target := sanitizeSessionField(leg.Target, 128)
		if leg.Kind == "navigate_url" {
			target = sanitizeSessionField(stripURLSecrets(leg.Target), 256)
		}
		fmt.Fprintf(&b, " leg %d/%d %s %q;", i+1, len(steps), leg.Kind, target)
	}
	if len(steps)-done == 1 {
		b.WriteString(" One leg remains: run it as a single click/navigate (a chain needs at least 2 legs), then verify the final state.")
	} else {
		b.WriteString(" Run them as one new chain on the approved origin, then verify the final state.")
	}
	return b.String()
}
