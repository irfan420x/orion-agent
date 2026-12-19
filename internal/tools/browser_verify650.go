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
		if strings.HasPrefix(line, "Interactive elements") {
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
	return fmt.Sprintf("VERIFY PASS: page on %s shows %q (deterministic evidence match, not a model claim).",
		origin, sanitizeSessionField(expected, 200)), true
}

// verifySpoofLine659 reports a page-supplied verdict line
// ("VERIFY PASS ..." / "VERIFY FAIL ...", word-bounded so
// "Verify password" is untouched).
func verifySpoofLine659(t string) bool {
	up := strings.ToUpper(t)
	for _, p := range []string{"VERIFY PASS", "VERIFY FAIL"} {
		if strings.HasPrefix(up, p) {
			rest := up[len(p):]
			if rest == "" {
				return true
			}
			if r, _ := utf8.DecodeRuneInString(rest); !unicode.IsLetter(r) {
				return true
			}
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
	return unicode.In(r, unicode.L, unicode.N, unicode.M)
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
	return true
}

func verifyTokens659(s string) []string {
	var out []string
	for _, f := range strings.Fields(s) {
		if t := strings.Trim(f, ".,;:!?()[]{}\"'“”‘’—–-"); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func verifyNegator659(tok string) bool {
	switch tok {
	case "not", "no", "never", "non", "without", "cannot",
		"isnt", "dont", "cant", "wont", "না", "নয়", "নেই":
		return true
	}
	return strings.HasSuffix(tok, "n't")
}

func verifyNegated659(body string, i, end int) bool {
	// Hyphenated negation: "non-Free".
	if i > 0 && body[i-1] == '-' {
		if pre := verifyTokens659(body[:i-1]); len(pre) > 0 &&
			verifyNegator659(pre[len(pre)-1]) {
			return true
		}
	}
	pre := verifyTokens659(body[:i])
	if n := len(pre); n > 0 {
		if verifyNegator659(pre[n-1]) {
			return true
		}
		// "not currently/yet/longer Free": negator + adverb.
		if n > 1 && verifyNegator659(pre[n-2]) {
			switch pre[n-1] {
			case "currently", "yet", "now", "anymore",
				"longer", "really", "actually", "even":
				return true
			}
		}
	}
	// Bengali negation follows the phrase: "ফ্রি নয়".
	if post := verifyTokens659(body[end:]); len(post) > 0 {
		switch post[0] {
		case "নয়", "না", "নেই", "নহে":
			return true
		}
	}
	return false
}
