package core

// F22 continue-after-verify (stability FIX-PLAN F22, P1):
// an authenticated VERIFY PASS (verifyfinal655/862) used to
// end the whole turn at the step boundary, before any
// provider call — so a second leg of the same request
// ("verify Free, then translate blue") was silently dropped.
//
// Fix: the deterministic result becomes evidence handed back
// to the provider on the next step, tools still offered (a
// tool-free final 400s on toolcall-only models, r454/r623),
// with an instruction to finish the remaining parts of the
// original request and to carry the result verbatim into the
// final answer. Core enforces the carry: a final answer that
// omits the evidence gets it appended deterministically, so
// the provider cannot drop or rephrase away a verdict, and a
// failed/denied leg's honest text rides along even if the
// provider claims otherwise.
//
// Deterministic delivery remains only as the explicit
// partial fallback: provider failure, budget stop, or step
// exhaustion after evidence is in hand delivers a labelled
// partial report (result obtained + remaining work not done)
// instead of losing the leg or claiming full success. All
// anchoring/authentication/task-stamp checks upstream are
// unchanged — they decide what counts as evidence; F22 only
// changes when the turn may end. A newer authenticated
// VERIFY FAIL supersedes a handed-back PASS (the r660
// superseded rule), so a stale PASS is never appended after
// the state was re-checked and found wanting.
//
// Token bound: the continuation is an ordinary loop step —
// max-steps, the per-turn ceiling hard stop, the simple-
// browser budget, and the daily usage limit all still bind
// before any further provider spend; hitting one delivers
// the partial report with zero extra calls. No phrase lists:
// the provider decides what remains of the request.

import "strings"

// evidenceF22 is one deterministic leg result handed back to
// the provider: kind is verify, text is the
// exact deterministic final that used to end the turn.
type evidenceF22 struct {
	kind string
	text string
}

// handbackNoticeF22 is the system notice carrying newly
// obtained evidence into the continuation step.
func handbackNoticeF22(ev []evidenceF22) string {
	var b strings.Builder
	b.WriteString("[Orion evidence hand-back — not from the user] " +
		"One part of the user's request already produced the deterministic result below. " +
		"Do not repeat that part. Complete any remaining parts of the original request " +
		"(tools are available), then give one final answer that includes this result " +
		"verbatim. If nothing remains, conclude with an answer that includes it. " +
		"Never claim a failed or denied result succeeded.")
	for _, e := range ev {
		b.WriteString("\n\n")
		b.WriteString(e.text)
	}
	return b.String()
}

// ensureEvidenceF22 appends any handed-back evidence the
// provider's final answer omitted, verbatim.
func ensureEvidenceF22(answer string, ev []evidenceF22) string {
	for _, e := range ev {
		if e.text == "" || strings.Contains(answer, e.text) {
			continue
		}
		if strings.TrimSpace(answer) != "" {
			answer += "\n\n"
		}
		answer += e.text
	}
	return answer
}

// partialEvidenceF22 is the explicit partial report for when
// work must stop after evidence is in hand (provider failure,
// budget, step exhaustion): what was obtained, verbatim, and
// that any remaining part was not done. Never a success claim
// for the whole request; a FAIL/denied text stays honest.
func partialEvidenceF22(ev []evidenceF22, reason string) string {
	var b strings.Builder
	b.WriteString("Partial result — " + reason +
		", so any remaining part of your request was not done.")
	if len(ev) > 0 {
		b.WriteString("\n\nResult already obtained:")
		for _, e := range ev {
			b.WriteString("\n\n")
			b.WriteString(e.text)
		}
	}
	return b.String()
}

// dropVerifyEvidenceF22 removes handed-back verify evidence
// (superseded by a newer authenticated FAIL).
func dropVerifyEvidenceF22(ev []evidenceF22) []evidenceF22 {
	out := ev[:0]
	for _, e := range ev {
		if e.kind != "verify" {
			out = append(out, e)
		}
	}
	return out
}
