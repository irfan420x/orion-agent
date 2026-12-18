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
// homepage title is not the result. r480 detfinal480 (Vega
// 9e7b9865 FIX-NEEDED): tap/chap/scroll paraphrases and
// log-in/sign-in phrases added — they delivered the same
// false-Verified homepage final. Log/sign-in are phrases
// only, so bare "verify the login page" innocents stay
// false; a false positive only withholds the deterministic
// final, never refuses or synthesizes a leg.
var chainClickSearchIntent459 = regexp.MustCompile(`(?i)\b(?:click|clicking|press|pressing|submit|submitting|search|searching|tap|tapping|chap|scroll|scrolling|log\s+(?:me\s+)?in|sign\s+(?:me\s+)?in)\b`)

// chainResultsPage484 covers the Vega detfinal480 residual
// (91042bbb): "go to the results page" navigation and
// Banglish "login koro" missed chainIntent459, delivering
// the homepage Title as the deterministic Verified final
// with the action never done. Navigation verbs only, so
// open-only "open the results page and tell me its title"
// innocents stay false; a false positive only withholds
// the deterministic final, never refuses or synthesizes.
// r529 paraphrase529 (Vega 19f44429 residual 2): Banglish
// widened to results-page-e-giye-dekho/dekhen, bare
// results-page jao/jan/jaben (no -e), and login kore
// dao/din/den/felo with space or hyphen (kore-dao).
// r553 paraphrase553 (Vega 7e0b96ef residual 2): Banglish
// widened to results page giye dekho (no -e), results
// page e giye jan, results page theke jan, hyphenated
// results-page-e, and login kore felun (formal).
var chainResultsPage484 = regexp.MustCompile(`(?i)\b(?:go|get|take\s+me|navigate|head|move|proceed|continue|jump)\b[^.]{0,30}?\bresults?[\s-]+page\b|\blog[\s-]*in\s+kor(?:o|en|ben|e[\s-]+(?:dao|din|den|felo|felun))\b|\bresults?[\s-]+page(?:[\s-]*e)?\s+(?:jao|jan|jaben|giye\s+(?:dekho|dekhen|jan|jao)|theke\s+(?:jan|jao|jaben))\b`)

// r553 paraphrase553 (Vega 7e0b96ef residual 1): weak verbs
// widened to shows/showed/brought(-me-to), and show/
// showing + bare results (no "page"), still title-gated.
// r529 paraphrase529 (Vega 19f44429 residual 1): weak verbs
// widened to showing/bringing/visits/visited, still
// title-gated. r522 paraphrase522 (Vega e7991b53 residuals):
// weak verbs widened to show/bring/bring-me-to/visiting,
// Banglish to jan/jaben + korben/kore-dao in
// chainResultsPage484.
// chainResultsPageWeak493 covers the Vega union485 residual
// (f6e93034): "show me / bring up / visit the results page"
// missed chainIntent459, same false-Verified homepage class.
// These verbs are weak/open-like and overlap title-report
// innocents, so they count only when the turn carries no
// title-report ask at all — "show me the results page
// title" and "visit the results page and tell me its title"
// stay false, consistent with the open-results-page+title
// pin. A false positive only withholds the deterministic
// final, never refuses or synthesizes.
var chainResultsPageWeak493 = regexp.MustCompile(`(?i)\bshow(?:ing|s|ed)?(?:\s+me)?\b[^.]{0,30}?\bresults?(?:[\s-]+page)?\b|\b(?:bring(?:ing)?(?:\s+(?:up|me(?:\s+to)?))?|brought(?:[\s-]+me(?:[\s-]+to)?)?|visit(?:ing|s|ed)?)\b[^.]{0,30}?\bresults?[\s-]+page\b`)

var chainTitleReport493 = regexp.MustCompile(`(?i)\btitle\b`)

// chainIntent459 reports whether the owner input asks for
// any type/click/search action, armed or not, extracted or
// not. Open/read/verify/title-report inputs return false.
func chainIntent459(input string) bool {
	if chainForceIntent404(input) || chainTypeIntent427(input) ||
		chainTypeIntent429(input) || chainClickSearchIntent459.MatchString(input) ||
		chainResultsPage484.MatchString(input) {
		return true
	}
	if chainResultsPageWeak493.MatchString(input) &&
		!chainTitleReport493.MatchString(input) {
		return true
	}
	return strings.Contains(input, "ক্লিক") || strings.Contains(input, "চাপ") ||
		strings.Contains(input, "লগইন কর")
}
