package tools

// r302 browser-empty: auto's headless success predicate was
// transport success (err == nil), not evidence of content. A
// JS-shell / consent / captcha / bot-wall page on HTTP 200 with
// zero visible text and zero links shaped honestly ("[no visible
// text extracted...]") yet auto claimed "headless extract
// worked" and never tried the Firefox session / real window —
// the fallback legs that exist for exactly this shape.
// httpstatus-300 covers 401/403/429/5xx walls; this covers the
// 200 contentless wall. Decision rests on the structured page,
// never on matching shaped prose (page text could forge it).

import "strings"

// headlessContentless302 reports whether a rendered headless page
// carries no evidence of content: no visible text and no links.
// A links-only page rendered something and stays terminal; a
// title alone (e.g. "Just a moment") is not content.
func headlessContentless302(page *browserPage) bool {
	if page == nil {
		return false
	}
	return strings.TrimSpace(page.Text) == "" && len(page.Links) == 0
}

// headlessContentlessReason302 is the attempts-list reason when
// auto falls through past a contentless headless render.
const headlessContentlessReason302 = "rendered page had no visible text or links (JS shell / consent / bot wall?)"
