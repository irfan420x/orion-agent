package core

// r654 Lane A acctsteer654: planning steer for multi-step
// account tasks (Atlas benchmark 4df03ca7: email-code login ->
// account -> cancel -> verify Free, lean). Claim 8a3bc1c2.
//
// Root cause: all six benchmark actions exist (grant647,
// accept_dialog648, enter_code649, verify650, chain652,
// leansnap653) but nothing teaches their ORDER, and the
// benchmark ask never arms the browser lane: browserIntent379
// needs a browser word or webCtx+open/click/type verb, so
// "Spotify Premium cancel koro" is false — no pre-reveal, no
// steer, step 1 detours. Even when 379 fires its steer teaches
// the search one-call flow and never mentions enter_code,
// chain, accept_dialog or verify, so the model snapshot-wanders
// click-by-click and can claim success unverified.
//
// Fix, mediaplay580 pattern: pure intent core (strings/regexp
// only, Windows-ready, no OS layer) + pre-reveal browser + ONE
// sequence steer replacing the 379 steer on that turn, yielding
// to media580/581 and winstate587. Non-account turns are
// byte-identical: no reveal, no steer.
//
// r661 acctneg661 (Vega 11327363, claim c4b88bdd): the intent
// core armed on explicit negations and questions/how-forms —
// EN/BN/roman negation + interrogative guards now keep those
// turns on today's path, and the steer carries a perform-only-
// what-was-asked qualifier, expect_origin on every leg that
// requires it, and a never-repeat code/password guard.

import (
	"regexp"
	"strings"
)

// Latin verbs/nouns match on word boundaries so "accounting" or
// "planner" never arm; Bengali forms match as substrings.
var (
	acctVerb654  = regexp.MustCompile(`\b(?:cancel|unsubscribe|downgrade|upgrade|renew|delete|close|change|remove|batil|bondho)\b`)
	acctNoun654  = regexp.MustCompile(`\b(?:subscription|premium|account|plan|membership|billing)\b`)
	acctLogin654 = regexp.MustCompile(`\b(?:login|log in|sign in)\b`)
	acctCode654  = regexp.MustCompile(`\b(?:code|otp|verification)\b`)
	// r661 acctneg661 (Vega 11327363): negation/question guards.
	// Latin forms match on word boundaries (standalone roman "na"
	// is the koro-na negation); Bengali forms match as substrings.
	acctNeg661 = regexp.MustCompile(`\b(?:do not|don't|dont|never|not|na)\b`)
	acctAsk661 = regexp.MustCompile(`\b(?:how|should i|should we|what happens|what if|what will happen|did you|did i|have you|can i|could i|may i|will i|would i|do i|is it possible|why|whether)\b`)
)

// accountTaskIntent654 reports whether input asks to perform a
// multi-step account task in the browser: mutate a subscription
// /account/plan, or log in with a one-time code. Narrow on
// purpose: both a mutation verb AND an account noun (or login
// AND code) are required, so price questions, play/pause,
// download-cancel, file/window close and how-to questions keep
// today's path. A false positive costs one tool definition plus
// the steer; a false negative keeps the tool_search path.
func accountTaskIntent654(input string) bool {
	s := strings.ReplaceAll(strings.ToLower(input), "’", "'")
	// r661: explicit negation ("do not cancel…", "premium cancel
	// koro na", "সাবস্ক্রিপশন বাতিল করো না") and questions/how-forms
	// ("should I cancel…?", "cancel kora jabe ki?", "কিভাবে বাতিল
	// করবো?") ask for an answer, not performance — arming the
	// destructive sequence steer on them contradicts the user
	// (Vega 11327363). A false negative here keeps the tool_search
	// path, so the guards err wide; polite perform requests
	// ("can you cancel…?") carry none of these forms and still arm.
	if acctNeg661.MatchString(s) || acctAsk661.MatchString(s) {
		return false
	}
	if containsAny379(s, "show me", "tell me", "what is", "what's",
		"ta ki", "ki hobe", "korle ki", "jabe ki", "kora jabe",
		"hobe ki", "ki bhabe", "kivabe", "kibhabe", "kemne",
		"কিভাবে", "কীভাবে", "কি হবে", "কী হবে", "করলে কি",
		"যাবে কি", "করা যাবে", "কেন", "কখন",
		" না", "করোনা", "করিসনা", "করবেননা") || strings.HasPrefix(s, "না ") {
		return false
	}
	verb := acctVerb654.MatchString(s) ||
		containsAny379(s, "বাতিল", "বন্ধ কর", "মুছে", "ডিলিট")
	noun := acctNoun654.MatchString(s) ||
		containsAny379(s, "সাবস্ক্রিপশন", "অ্যাকাউন্ট", "প্রিমিয়াম", "প্ল্যান")
	if verb && noun {
		return true
	}
	login := acctLogin654.MatchString(s) || strings.Contains(s, "লগইন")
	code := acctCode654.MatchString(s) || strings.Contains(s, "কোড")
	return login && code
}

// accountFirstActionSteer654 rides after the history on an
// account-task turn only. It names the benchmark sequence in
// order so the model spends one call per leg instead of
// snapshot-wandering, and forbids an unverified success claim.
const accountFirstActionSteer654 = "Account task: perform only what the user actually asked — if the ask is negated or a question, answer without acting. The browser tool is already available — do not tool_search for it, and do not use web_search, web_fetch or shell_exec first. Work in this order, one browser call per leg, no snapshot wandering between legs: (1) navigate to the service's account/subscription page; (2) if it asks for a login code, use enter_code with expect_origin set to the snapshot Origin and the code field's selector — never type a code or password yourself and never repeat a code or password in your reply; (3) chain the account legs (Account -> Subscription -> Cancel/Change) in ONE chain call with expect_origin and click_text steps on the snapshot Origin, ending the chain with an assert_text step for the expected end state (e.g. {\"assert_text\":\"Free\"}) so the VERIFY verdict rides the same call; (4) if a confirm dialog was dismissed, accept_dialog with expect_origin and its exact message, then re-run that click/chain leg; (5) only if the chain carried no assert_text leg, verify with expect_origin the expected end state (e.g. text=Free). Answer only from the VERIFY verdict — never claim success on FAIL or without verify."

// preRevealAccount654 reveals browser for this session when the
// turn is an account task and the tool is registered, so step 1
// already offers it. Returns true when the steer should ride.
func (a *Agent) preRevealAccount654(input string) bool {
	if !accountTaskIntent654(input) {
		return false
	}
	if _, ok := a.tools.Get("browser"); !ok {
		return false
	}
	if allowed, _ := a.skillAllows("browser"); !allowed {
		return false
	}
	a.revealTools([]string{"browser"})
	return true
}
