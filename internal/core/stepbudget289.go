package core

import "fmt"

// Per-step token accounting + budget-aware planning checkpoints
// (r289 lane A, unioned r317 lane B onto main 1ad169da; Vega
// b4fb0e47 FIX-NEEDED). Root cause: the model planned blind — no
// usage signal during the turn until the step-count soft notice
// (no real numbers, turnplan.go) or the ceiling projection removed
// its tools entirely (turnceiling.go), which is exactly when
// planning is no longer possible. A browser/computer step re-sends
// the whole prompt plus snapshot/screenshot, so half the ceiling
// can go on retrying a login wall with no signal to switch to
// cheaper evidence, batch, or stop and report the blocker while
// tools are still available. The r314 simple-browser budget
// (browserbudget314.go) steers read-only browser flows under
// 25,000, but complex/login flows (131,072 grace ceiling),
// general turns (65,536) and explicit-owner-ceiling turns had no
// checkpoint and no per-step accounting log on main.
//
// Two bounded mechanisms, no new config, ceiling value unchanged:
//   - a per-step usage log line (prompt/completion/total for the
//     step, cumulative turn total incl. side/subagent legs,
//     ceiling, pct) so journal/stats can attribute burn per step;
//   - one planning checkpoint notice per tier (50%, 75% of the
//     ceiling) injected before a step whose tools are still
//     available — never on the projection-forced final step, where
//     ceilingFinalNotice already speaks. It rides the soft-budget
//     marker, so transcript stripping/extraction rules apply
//     unchanged. A disabled ceiling or unreported usage is inert,
//     exactly like the projection.
//
// Vega b4fb0e47: tiers, notice accounting and log pct follow the
// EFFECTIVE ceiling (effectiveTurnCeiling(flowActive)) — the
// ceiling actually enforced that step — never the base
// perTurnCeiling(). Against the base, a browser-flow turn would
// get its checkpoints at 25%/37.5% of the enforced grace ceiling
// and the notice would understate steps-left, risking premature
// finish/blocker reports in exactly the login flow this targets.
// While the r314 simple-browser budget binds, its 12,500/18,750
// steering already speaks and the general checkpoint is
// suppressed (no double steering).

// budgetCheckpointTier classifies cumulative usage against the
// effective ceiling: 75 at/above three quarters, 50 at/above
// half, else 0. Subtraction form avoids float and overflow at
// any realistic ceiling (config caps it at 10,000,000).
func budgetCheckpointTier(used, ceiling int) int {
	if ceiling <= 0 || used <= 0 {
		return 0
	}
	switch {
	case used >= ceiling-ceiling/4: // >= 75%
		return 75
	case used >= ceiling/2: // >= 50%
		return 50
	default:
		return 0
	}
}

// budgetCheckpointNotice is the in-flight planning notice for one
// tier crossing. It states the accounting (used/effective
// ceiling/pct, last step's prompt size, estimated steps left at
// that size) and the planning moves that actually save tokens in
// browser/computer work, without claiming tools are gone — they
// are not, yet.
func budgetCheckpointNotice(used, ceiling, lastPromptTokens int) string {
	pct := 0
	if ceiling > 0 && used > 0 {
		pct = used * 100 / ceiling
		if pct > 100 {
			pct = 100
		}
	}
	stepsLeft := "an unknown number of"
	if lastPromptTokens > 0 && ceiling > used {
		stepsLeft = fmt.Sprintf("~%d", (ceiling-used)/lastPromptTokens)
	} else if lastPromptTokens > 0 {
		stepsLeft = "~0"
	}
	stepWord := "steps"
	if stepsLeft == "~1" {
		stepWord = "step"
	}
	return fmt.Sprintf("%s — not from the user] Budget checkpoint: this turn has used %d of its %d token ceiling (%d%%); "+
		"the last step's prompt alone was ~%d tokens, so at that size roughly %s more %s fit before the ceiling forces a tool-free final answer. "+
		"Plan the rest of the task inside that: batch independent tool calls into one step, prefer the cheapest evidence that settles the question "+
		"(page text/extract over snapshot, snapshot over screenshot), and do not retry the same failing step — especially a login/sign-in wall: "+
		"if it is blocked, stop and report the blocker or ask the user instead of spending the remaining budget on repeats. "+
		"If the evidence already gathered answers the task, finish now.",
		softBudgetNoticeMarker, used, ceiling, pct, lastPromptTokens, stepsLeft, stepWord)
}
