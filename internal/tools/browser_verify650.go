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
		if strings.HasPrefix(line, "Page: ") ||
			strings.HasPrefix(line, "Origin: ") ||
			strings.HasPrefix(line, "Title: ") {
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
		want == "" || body == "" || !strings.Contains(body, want) {
		return fmt.Sprintf("VERIFY FAIL: expected state %q NOT verified on %s — page evidence does not show it; do not claim success, snapshot and check what state the page is actually in.",
			sanitizeSessionField(expected, 200), origin), false
	}
	return fmt.Sprintf("VERIFY PASS: page on %s shows %q (deterministic evidence match, not a model claim).",
		origin, sanitizeSessionField(expected, 200)), true
}
