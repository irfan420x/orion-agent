package core

import (
	"strings"

	"github.com/irfan/orion/internal/model"
)

// deterministicChainFinal454 (r454, Atlas 99406ca8 repeat452
// FAIL): the chain succeeded and the verified Title was in
// hand, an extra snapshot read about:blank, then reserve-final
// forced the tool-free step and the routed free model
// deterministically 400'd — "The toolcall model requires a
// non-empty 'tools' array; it can only respond with a tool
// choice" (ScaleDown via or-free, errors.log 03:28:23Z).
// Free routing made the lean gate a coin flip: the pass routed
// to a tool-free-tolerant model, both repeats did not.
// providerfinal448/repeat452 deterministic partial delivery is
// an error card, not a clean answer, so the gate still failed
// with the title already verified.
//
// When the simple-browser budget already forces evidence-only
// synthesis (forceFinalStep) and the chain legs are done
// (cf.chainDone), a further provider call can only rephrase
// evidence in hand — and may 400 on request shape alone. If
// verified Title evidence is in the transcript, deliver it
// deterministically as the clean final: zero extra provider
// call, zero extra tokens, stable on every repeat. No title
// evidence returns "" and today's tool-free path runs
// unchanged (honest blank, no fabricated answer); normal-
// budget turns never reach here, so the model final there is
// byte-identical.
func deterministicChainFinal454(msgs []model.Message) string {
	title := titleEvidence452(stripSoftBudgetNotices(msgs))
	if title == "" {
		return ""
	}
	return "Verified from the live tab:\n" + strings.TrimPrefix(title, "• ")
}
