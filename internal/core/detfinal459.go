package core

// r459 lane A detfinal459: Atlas 841d5135 homepage retest
// 16755tok title only, result NOT done (exact prompt/trace
// UNVERIFIED). Root cause class, code-verified: r456
// groq456 widened detfinal454 to simple-flow turns with
// !armedUndone434(), but armedUndone434 requires EXTRACTED
// legs (cs.value/cs.label). A type/click turn whose intent
// never extracted — armed-but-empty (secret refusal,
// paraphrase extraction miss) or unarmed paraphrase (r455
// chainArm441 bare box/title narrowing) — therefore reads
// as open-only "no legs pending": the homepage Title is
// delivered as the clean deterministic Verified final and
// the r400/r416 recovery+chain grants are suppressed
// (titleInHand456), so type/click/result never run, under
// cap because the deterministic final cuts provider calls.
//
// Fix: the deterministic simple-flow final and the grant
// suppression apply only when the owner input carries NO
// type/click/search intent at all — the groq456 open-only /
// login-verify / title-report case. Any chain intent signal
// with legs not done keeps the pre-r456 reserve/provider
// path and its grants. chainDone delivery (legs done or
// gate-denied terminal) is unchanged, and arming/extraction
// are NOT widened (Vega over-arm FIX-NEEDED stands): this
// predicate only ever withholds a deterministic final, so a
// false positive costs the provider final on an open-only
// turn that mentions a type/click word — never a refusal,
// never a synthesized leg, never credential typing.

import (
	"regexp"
	"strings"
)

// chainClickSearchIntent459 covers the click/submit/search
// verbs the type-intent detectors (427/429) do not: a
// click-only or bare-search turn is still a chain turn whose
// homepage title is not the result.
var chainClickSearchIntent459 = regexp.MustCompile(`(?i)\b(?:click|clicking|press|pressing|submit|submitting|search|searching)\b`)

// chainIntent459 reports whether the owner input asks for
// any type/click/search action, armed or not, extracted or
// not. Open/read/verify/title-report inputs return false.
func chainIntent459(input string) bool {
	if chainForceIntent404(input) || chainTypeIntent427(input) ||
		chainTypeIntent429(input) || chainClickSearchIntent459.MatchString(input) {
		return true
	}
	return strings.Contains(input, "ক্লিক")
}
