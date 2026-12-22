package tools

// r650 browser gap #6: deterministic state-change assertion
// (benchmark 4df03ca7 — cancel must end in verified Free, not
// a model claim). Pure platform-independent core: given the
// expected state text and snapshot evidence, compute the
// verdict. No browser/OS calls here (Windows-ready: this core
// ports unchanged, only the snapshot wiring in
// browser_session.go is browser-specific). Fail-closed: empty
// expected/evidence, or expected text found only in the
// Page/Origin/Title header lines, is NOT verified.

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// normalizeVerify650 lower-cases and collapses whitespace so
// page line breaks do not defeat a state phrase.
func normalizeVerify650(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(s)), " ")
}

// verifyBody650 strips the snapshot header lines (Page:,
// Origin:, Title:) so a URL/title containing the expected
// words cannot fake body evidence, and cuts the trailing
// Interactive elements section (r658, Vega 0961ee71): element
// labels/hrefs are affordances ("Switch to Spotify Free"
// exists before the state change), not state evidence.
func verifyBody650(snap string) string {
	var keep []string
	for _, line := range strings.Split(snap, "\n") {
		// r664: trimmed — an indented elements header is still
		// the affordance section, not body evidence. r676
		// (Vega adda0b03): normalised first-two-tokens, so a
		// lowercase / double-space lookalike header cuts too.
		toks := verifyTokens659(strings.ToLower(line))
		// r686 (Vega cfbdc14f): singular lookalike header cuts
		// too, but only header-like (colon-ended, like the
		// genuine producer line) — a body sentence beginning
		// "Interactive elements are listed below" must not cut
		// all following evidence (false refuse).
		if len(toks) >= 2 && toks[0] == "interactive" &&
			(toks[1] == "elements" || toks[1] == "element") &&
			strings.HasSuffix(strings.TrimSpace(line), ":") {
			break
		}
		// r659: trimmed, so an indented header-like line in the
		// body cannot supply the phrase either; and a page-
		// supplied VERIFY PASS/FAIL line is a spoofed verdict,
		// never state evidence.
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "Page: ") ||
			strings.HasPrefix(t, "Origin: ") ||
			strings.HasPrefix(t, "Title: ") ||
			verifySpoofLine659(t) {
			continue
		}
		// r676: split-line spoof — previous kept line ends in
		// "verify" and this line starts pass/fail: strip both.
		if len(toks) > 0 && (toks[0] == "pass" || toks[0] == "fail") {
			for k := len(keep) - 1; k >= 0; k-- {
				prev := verifyTokens659(strings.ToLower(keep[k]))
				if len(prev) == 0 {
					continue
				}
				if prev[len(prev)-1] == "verify" {
					keep = keep[:k]
					toks = nil
				}
				break
			}
			if toks == nil {
				continue
			}
		}
		keep = append(keep, line)
	}
	return strings.Join(keep, "\n")
}

// verifySnapshotOrigin658 returns the Origin header value from
// the snapshot header block only (contiguous Page/Origin/Title
// lines before the body), so page text cannot spoof the
// binding. The real header carries a hint suffix after the
// origin; the first field is the canonical origin.
func verifySnapshotOrigin658(snap string) string {
	for _, line := range strings.Split(snap, "\n") {
		switch {
		case strings.HasPrefix(line, "Origin: "):
			if f := strings.Fields(line); len(f) >= 2 {
				return f[1]
			}
			return ""
		case strings.HasPrefix(line, "Page: ") ||
			strings.HasPrefix(line, "Title: "):
			continue
		default:
			return ""
		}
	}
	return ""
}

// verifyState650 returns the deterministic verdict line and
// whether the expected state is proven by the evidence.
func verifyState650(expected, origin, snap string) (string, bool) {
	want := normalizeVerify650(expected)
	body := normalizeVerify650(verifyBody650(snap))
	// r658: bind evidence to expect_origin exactly — a redirect
	// during settle+snapshot must not PASS under the expected
	// origin's name; missing/mismatched header fails closed
	// with the generic wording (no actual-origin leak).
	if origin == "" || verifySnapshotOrigin658(snap) != origin ||
		want == "" || body == "" || !verifyMatch659(body, want) {
		return fmt.Sprintf("VERIFY FAIL: expected state %q NOT verified on %s — page evidence does not show it; do not claim success, snapshot and check what state the page is actually in.",
			sanitizeSessionField(expected, 200), origin), false
	}
	// r867 penddate867: PASS omits the snapshot dump in both
	// callers (r690/r682), so a pending-change effective date
	// in the body must ride the verdict line itself or the
	// owner is told "verified Free" while the paid plan
	// remains until that date.
	return fmt.Sprintf("VERIFY PASS: page on %s shows %q (deterministic evidence match, not a model claim).",
		origin, sanitizeSessionField(expected, 200)) + pendChangeSuffix867(snap), true
}

// verifySpoofLine659 reports a page-supplied verdict line.
// r664 (Vega 7618cba9): quoted/echoed forms ("> VERIFY PASS",
// "\"VERIFY PASS ...\"", "Note: VERIFY PASS", mid-line, double
// space/tab) are the same spoof class — any line carrying the
// consecutive token sequence verify+(pass|fail) is stripped.
// "Verify password" is untouched (password != pass token).
func verifySpoofLine659(t string) bool {
	toks := verifyTokens659(strings.ToLower(t))
	for i := 0; i+1 < len(toks); i++ {
		if toks[i] == "verify" && (toks[i+1] == "pass" || toks[i+1] == "fail") {
			return true
		}
	}
	return false
}

// verifyMatch659 (r659, Vega 0961ee71 residuals): an occurrence
// counts only at a word boundary (not "Freestyle"/"Freedom")
// and not negated ("not Free", "isn't Free", "non-Free",
// Bengali post-negation "ফ্রি নয়"). Any clean occurrence
// passes; substring-only or all-negated evidence fails closed.
// Pure core, platform-independent (Windows-ready).
func verifyMatch659(body, want string) bool {
	for from := 0; ; {
		i := strings.Index(body[from:], want)
		if i < 0 {
			return false
		}
		i += from
		end := i + len(want)
		if verifyBoundary659(body, i, end) &&
			!verifyNegated659(body, i, end) {
			return true
		}
		from = i + 1
	}
}

func verifyWordRune659(r rune) bool {
	// r664: "_" joins identifiers ("spotify_free" is not the
	// state word "Free").
	return r == '_' || unicode.In(r, unicode.L, unicode.N, unicode.M)
}

func verifyBoundary659(body string, i, end int) bool {
	if i > 0 {
		if r, _ := utf8.DecodeLastRuneInString(body[:i]); verifyWordRune659(r) {
			return false
		}
	}
	if end < len(body) {
		if r, _ := utf8.DecodeRuneInString(body[end:]); verifyWordRune659(r) {
			return false
		}
	}
	// r664 hyphen-compound policy, r686 dash-rune generalisation
	// (Vega cfbdc14f): "ad-Free"/"ad–Free"/"ad—Free"/
	// "Free-trial"/"Free–trial" is a modifier compound, not the
	// state word alone; a space on ONE side of the dash is
	// still a compound ("ad -Free", "ad –Free", "Free -trial");
	// fully spaced ("Premium — Free", "Free - manage") stays a
	// clean separator.
	if verifyDashCompoundBefore686(body, i) ||
		verifyDashCompoundAfter686(body, end) {
		return false
	}
	return true
}

// verifyTokens659 extracts word-rune tokens, splitting on ANY
// non-word separator (r676, Vega adda0b03: whitespace-only
// splitting let VERIFY-PASS / VERIFY/PASS / VERIFY.PASS /
// VERIFY_PASS spoof tokens survive). An apostrophe between
// letters stays inside the token ("isn't" -> "isn't", so the
// n't negator suffix still fires); "_" separates here even
// though the boundary check treats it as joining.
// verifyDash686 reports dash runes that form compounds:
// hyphen, en dash, em dash (r686); r688 widens to the other
// Unicode dashes pages actually emit — hyphen U+2010,
// non-breaking hyphen U+2011, figure dash U+2012, horizontal
// bar U+2015, minus U+2212, fullwidth hyphen-minus U+FF0D,
// soft hyphen U+00AD — which previously let "ad<U+2010>Free"
// count as the clean state word (false PASS).
func verifyDash686(r rune) bool {
	switch r {
	case '-', '–', '—', '‐', '‑', '‒', '―', '−', '－', '­':
		return true
	}
	return false
}

// verifyDashCompoundBefore686: body[:i] ends word+dash,
// word+dash+space, or word+space+dash.
func verifyDashCompoundBefore686(body string, i int) bool {
	rest := body[:i]
	space := strings.HasSuffix(rest, " ")
	rest = strings.TrimSuffix(rest, " ")
	r, size := utf8.DecodeLastRuneInString(rest)
	if !verifyDash686(r) {
		return false
	}
	rest = rest[:len(rest)-size]
	spaceBefore := strings.HasSuffix(rest, " ")
	if space && spaceBefore {
		return false // fully spaced separator
	}
	rest = strings.TrimSuffix(rest, " ")
	if rest == "" {
		return false
	}
	r, _ = utf8.DecodeLastRuneInString(rest)
	return verifyWordRune659(r)
}

// verifyDashCompoundAfter686: body[end:] starts dash+word,
// dash+space+word, or space+dash+word.
func verifyDashCompoundAfter686(body string, end int) bool {
	rest := body[end:]
	space := strings.HasPrefix(rest, " ")
	rest = strings.TrimPrefix(rest, " ")
	r, size := utf8.DecodeRuneInString(rest)
	if !verifyDash686(r) {
		return false
	}
	rest = rest[size:]
	spaceAfter := strings.HasPrefix(rest, " ")
	if space && spaceAfter {
		return false
	}
	rest = strings.TrimPrefix(rest, " ")
	if rest == "" {
		return false
	}
	r, _ = utf8.DecodeRuneInString(rest)
	return verifyWordRune659(r)
}

func verifyTokens659(s string) []string {
	s = strings.ReplaceAll(s, "’", "'")
	runes := []rune(s)
	var out []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			out = append(out, string(cur))
			cur = nil
		}
	}
	for idx, r := range runes {
		switch {
		case unicode.In(r, unicode.L, unicode.N, unicode.M):
			cur = append(cur, r)
		case r == '\'' && len(cur) > 0 && idx+1 < len(runes) &&
			unicode.In(runes[idx+1], unicode.L):
			cur = append(cur, r)
		case (r == '\u200c' || r == '\u200d') && len(cur) > 0:
			cur = append(cur, r)
		default:
			flush()
		}
	}
	flush()
	return out
}

func verifyNegator659(tok string) bool {
	switch tok {
	case "not", "no", "never", "non", "without", "cannot",
		"nor", "neither", "none",
		"isnt", "dont", "cant", "wont", "না", "নয়", "নেই":
		return true
	}
	return strings.HasSuffix(tok, "n't")
}

func verifyNegated659(body string, i, end int) bool {
	// r664 (Vega 7618cba9): clause-scope pre-negation — a
	// negator anywhere before the phrase in the same clause
	// ("not at all Free", "never been Free", "no longer
	// currently Free") negates; a clause boundary (.!?;,—–
	// or spaced dash) resets ("Not Premium — Spotify Free",
	// "No ads. Spotify Free" stay clean). r676 (Vega
	// adda0b03): colon dropped from the reset set — "Not:
	// Spotify Free" must not discard its negator.
	start := 0
	// r688: every Unicode dash in verifyDash686 resets too.
	for _, b := range []string{".", "!", "?", ";", ",", "—", "–",
		"‐", "‑", "‒", "―", "−", "－", "­", " - "} {
		if j := strings.LastIndex(body[:i], b); j >= start {
			start = j + len(b)
		}
	}
	for _, tok := range verifyTokens659(body[start:i]) {
		if verifyNegator659(tok) {
			return true
		}
	}
	// Post-negation, clause-scope token scan (r676: was a
	// 4-field cap, so a distant Bengali নয় escaped). The
	// scan stops at the first clause punctuation or spaced
	// dash, so "Free, not Premium" / "ফ্রি প্ল্যান, প্রিমিয়াম
	// নয়" stay clean; 32-token cap bounds pathological
	// clauses.
	post := body[end:]
	// r686 (Vega cfbdc14f): clause-punctuated answer negation —
	// "Free, nope" / "Free — nah" — the clause stop below
	// discarded the trailing answer word. Only punctuation/
	// dash may intervene; "Free, no ads" stays clean.
	{
		rest := strings.TrimSpace(post)
		rest = strings.TrimLeft(rest, "?,")
		if r, size := utf8.DecodeRuneInString(rest); verifyDash686(r) {
			rest = rest[size:]
		}
		if toks := verifyTokens659(strings.TrimSpace(rest)); len(toks) > 0 &&
			(toks[0] == "nope" || toks[0] == "nah") {
			return true
		}
	}
	answerQ := strings.HasPrefix(post, "?")
	var toks []string
	for _, f := range strings.Fields(strings.TrimPrefix(post, "?")) {
		if f == "-" {
			break
		}
		toks = append(toks, verifyTokens659(f)...)
		if strings.ContainsAny(f, ",.!?;:—–‐‑‒―−－­") || len(toks) >= 32 {
			break
		}
	}
	// EN answer form: "Spotify Free? No — Premium" (r676:
	// "Nope" too; a bare trailing "nope" also negates).
	if len(toks) > 0 && (toks[0] == "nope" || toks[0] == "nah" ||
		(answerQ && (toks[0] == "no" || toks[0] == "not" ||
			toks[0] == "never"))) {
		return true
	}
	// EN trailing: "Free no longer ...", "Free not anymore"
	// (r676: "no more", "never again" too; but "Free, not
	// Premium" stays clean via the clause stop above).
	if len(toks) > 1 && ((toks[0] == "no" &&
		(toks[1] == "longer" || toks[1] == "more")) ||
		(toks[0] == "never" && toks[1] == "again") ||
		(toks[0] == "not" && (toks[1] == "anymore" || toks[1] == "any"))) {
		return true
	}
	// Bengali negation follows the phrase, possibly distant:
	// "ফ্রি নয়", "ফ্রি কোনোভাবেই আর কখনো নয়" (clause-scope).
	for _, tok := range toks {
		switch tok {
		case "নয়", "না", "নেই", "নহে":
			return true
		}
	}
	return false
}
