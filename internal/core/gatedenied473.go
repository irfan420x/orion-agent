package core

import (
	"strings"

	"github.com/irfan/orion/internal/model"
)

// r473 lane A gatedenied473 (Vega detfinal454 verdict
// 9584ada1 residual 2): gate denial sets cf.chainDone +
// cf.chainDenied (recordChainOutcome416, terminal so a
// denied chain is never re-prompted), and detfinal454
// delivery fires on forceFinalStep && cf.chainDone. An
// owner-denied type/click chain with a Title in hand thus
// delivered "Verified from the live tab" as the clean final
// — the Title was real, but the legs never executed and the
// answer never said so.
//
// Fix: when the chain was gate-denied and its legs were not
// later completed, the deterministic final names the denial
// and that the type/click legs were not executed, keeping
// the real Page/Title evidence. No title evidence returns
// "" and today's tool-free/model path runs unchanged; a
// successful chain's Verified final is byte-identical;
// chainDone budget/synth/repair semantics are untouched.

// chainDeniedUndone473 reports whether this turn's chain
// was denied at the gate and its legs never later completed
// (a later approved retry that completes every leg clears
// the denial wording, not the denial record).
func (s *toolTurnState) chainDeniedUndone473() bool {
	return s.cf.chainDenied && !s.chainLegsComplete456()
}

// deterministicDeniedFinal473 is deterministicChainFinal454
// for a gate-denied chain: honest denial wording plus the
// verified Page/Title evidence in hand, zero provider call.
func deterministicDeniedFinal473(msgs []model.Message) string {
	title := titleEvidence452(stripSoftBudgetNotices(msgs))
	if title == "" {
		return ""
	}
	return "The browser type/click action was denied at the permission gate, so those legs were not executed. The page that was open:\n" +
		strings.TrimPrefix(title, "• ")
}
