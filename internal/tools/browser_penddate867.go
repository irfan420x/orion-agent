package tools

// r867 penddate867 (login-cancel benchmark readiness): after
// a cancel, the account page commonly shows the FUTURE state
// with an effective date ("Your plan will change to Spotify
// Free on 12 January 2027", "You'll keep Premium until
// 12 Jan 2027"). verifyState650 PASSes on that body evidence
// and both PASS paths omit the snapshot dump (r690
// standalone, r682 chain), so the pending date was dropped
// and the deterministic final told the owner only "verified
// Free" while the paid plan remains until the date.
//
// Pure platform-independent core (Windows-ready): plain
// snapshot text in, verdict suffix out. Extraction reads the
// verifyBody650 body only — header lines and the Interactive
// elements affordance section never supply the excerpt —
// and requires BOTH a pending-change marker and a date in
// the same short token window, so a dateless "will change
// soon" or a bare renewal date appends nothing. The excerpt
// is quoted page evidence, sanitised and quote-stripped so
// core's suffix anchor (anchoredChainVerdict683) stays
// unambiguous. FAIL verdicts are unchanged: their snapshot
// is kept for diagnosis.

import (
	"strconv"
	"strings"
)

// pendMarkers867 are lower-case token sequences that mark a
// pending plan change. Deliberately narrow: generic "until"
// or "ends" alone (trial/marketing copy) does not qualify.
var pendMarkers867 = [][]string{
	{"will", "change"},
	{"changes", "to"},
	{"premium", "until"},
	{"plan", "until"},
	{"takes", "effect"},
	{"effective", "on"},
	{"cancellation", "takes"},
	{"cancelled", "on"},
	{"canceled", "on"},
}

var pendMonths867 = map[string]bool{
	"jan": true, "january": true, "feb": true, "february": true,
	"mar": true, "march": true, "apr": true, "april": true,
	"may": true, "jun": true, "june": true, "jul": true,
	"july": true, "aug": true, "august": true, "sep": true,
	"sept": true, "september": true, "oct": true, "october": true,
	"nov": true, "november": true, "dec": true, "december": true,
}

// pendDateToken867 reports whether a token window carries a
// date: a month name beside a day/year number, an ISO
// yyyy-mm-dd token, or a d/m/yyyy-style token.
func pendDateToken867(toks []string) bool {
	for i, tok := range toks {
		t := strings.Trim(tok, ".,;:()")
		if pendMonths867[strings.ToLower(t)] {
			for _, near := range toks[max(0, i-2):min(len(toks), i+3)] {
				n := strings.Trim(near, ".,;:()")
				if _, err := strconv.Atoi(n); err == nil && len(n) >= 1 {
					return true
				}
			}
		}
		parts := strings.FieldsFunc(t, func(r rune) bool {
			return r == '-' || r == '/'
		})
		if len(parts) == 3 {
			allNum := true
			for _, p := range parts {
				if _, err := strconv.Atoi(p); err != nil {
					allNum = false
				}
			}
			if allNum && (len(parts[0]) == 4 || len(parts[2]) == 4) {
				return true
			}
		}
	}
	return false
}

// pendChangeSuffix867 returns the verdict suffix quoting the
// pending-change evidence, or "" when the snapshot body
// carries no marker+date window.
func pendChangeSuffix867(snap string) string {
	toks := strings.Fields(verifyBody650(snap))
	lower := make([]string, len(toks))
	for i, tok := range toks {
		lower[i] = strings.ToLower(strings.Trim(tok, ".,;:()\"'"))
	}
	for i := range lower {
		for _, marker := range pendMarkers867 {
			if i+len(marker) > len(lower) {
				continue
			}
			match := true
			for j, m := range marker {
				if lower[i+j] != m {
					match = false
					break
				}
			}
			if !match {
				continue
			}
			// Window: a few tokens of lead-in context plus
			// the marker and what follows (date must ride
			// inside it).
			start := max(0, i-4)
			end := min(len(toks), i+len(marker)+10)
			if !pendDateToken867(toks[i:end]) {
				continue
			}
			excerpt := strings.Join(toks[start:end], " ")
			excerpt = strings.ReplaceAll(excerpt, "\"", "'")
			excerpt = sanitizeSessionField(excerpt, 160)
			if excerpt == "" {
				continue
			}
			return " Pending change shown on page: \"" + excerpt +
				"\" (current plan may remain until that date)."
		}
	}
	return ""
}
