package core

// r456 lane B armedsplit456: Vega armedbudget434 FIX-NEEDED
// 30b469e0 — split-leg success defeats the invariant.
// recordChainOutcome416 set cf.chainDone on ANY successful leg
// call, so standalone type-ok with the click leg still undone
// was treated as chain-complete everywhere chainDone is read:
// the r416 reserve continuation exemption was lost, synth409 /
// repair432 deterministic completion refused, and detfinal454
// could deliver the deterministic final with a leg undone
// (red proof: type-ok + click-fail ended at 2 provider calls
// with a "Verified" final, click never retried). On the r434
// tree the same hole also released the 25k budget (128,000 /
// 131,072 burn); r439 whole-turn binding bounded that half,
// but chainDone semantics stayed split-blind.
//
// Fix: per-leg completion against the extracted legs.
// cf.typeDone456 / cf.clickDone456 record which legs have
// succeeded; cf.chainDone is set only when every extracted
// leg (cs.value -> type, cs.label -> click) is done. Gate
// denial stays terminal (chainDone + chainDenied, never
// re-prompt a denied chain), and turns with no extracted legs
// (secret/login/unarmed) keep legacy any-leg-success
// chainDone, so r289 grace and synth terminality there are
// unchanged. A failed leg marks nothing.
//
// r521 lane A legcontent521: Vega armedsplit456 verdict
// 59e785bf residuals 1-2 — leg identity was content-blind:
// a wrong-value type + wrong-label click still set
// chainDone, and an empty type counted as the type leg, so
// the turn could end chain-complete (Verified final) with
// the owner's actual legs never done. A leg now counts only
// when its content matches the extracted owner intent
// (normalized, containment either way, so cased/spaced/
// expanded forms still count). Empty content never counts.
// A selector-only click (no text) still counts — a known
// selector is a legitimate click whose label is unknowable
// here; a click carrying a WRONG text does not count even
// with a selector. No extracted leg on that side keeps
// legacy non-empty-content counting.
//
// r527 lane A legmatch527: Vega legcontent521 verdict
// 6847228a residuals 1-2 — raw substring containment let
// trivial substrings complete a leg ("agent"/"or" for
// "orion agent", "ear"/"S"/"Searching" for "Search"), and
// punctuation was not normalized ("orion-agent" rejected
// for "orion agent", leg never completes). Matching is now
// token-boundary with punctuation normalized to spaces.
//
// r539 lane A legglue539: Vega legmatch527 verdict 933df950
// residual 1 — the non-ASCII substring fallback was
// direction- and boundary-blind: glued ASCII ("xঢাকা")
// and partial words ("খুঁজু" for "খুঁজুন") completed a leg.
// The fallback is now expansion-only with an ASCII-glue
// boundary check; shortening uses the head-prefix rule.
//
// r540 lane A legaccent540: Vega legmatch527 verdict
// 933df950 residual 5 — matching was accent-sensitive
// ("café" != "cafe", fail-closed), so a legit diacritic
// leg never completed against plain-ASCII content (or the
// reverse, or decomposed vs precomposed). normLeg521 now
// folds Latin diacritics to base letters; other scripts'
// marks are untouched.
//
// r541 lane A legtail541: Vega legmatch527 verdict 933df950
// residual 4 — shortening was head-prefix only, so a legit
// tail-shortened leg ("settings" for "account settings")
// never counted while the symmetric head form at >=half
// coverage did. Shortening is now symmetric (head-prefix or
// tail-suffix, both >=half character coverage); under-half
// tail tokens ("101", "now", "agent") still fail closed.

import (
	"encoding/json"
	"strings"
	"unicode"
	"unicode/utf8"
)

// foldLatin540 maps a lowercased Latin letter carrying a
// diacritic to its base letter(s) (r540 legaccent540).
// The module is stdlib-only, so this is a bounded table
// over Latin-1, Latin Extended-A and the Vietnamese block
// instead of a normalization library. ok=false leaves the
// rune unchanged.
func foldLatin540(r rune) (string, bool) {
	switch {
	case r >= 'à' && r <= 'å' || r >= 'ā' && r <= 'ą' ||
		r >= '\u1ea0' && r <= '\u1eb7':
		return "a", true
	case r == 'æ':
		return "ae", true
	case r == 'ç' || r >= 'ć' && r <= 'č':
		return "c", true
	case r == 'ð' || r == 'ď' || r == 'đ':
		return "d", true
	case r >= 'è' && r <= 'ë' || r >= 'ē' && r <= 'ě' ||
		r >= '\u1eb8' && r <= '\u1ec7':
		return "e", true
	case r >= 'ĝ' && r <= 'ģ':
		return "g", true
	case r == 'ĥ' || r == 'ħ':
		return "h", true
	case r >= 'ì' && r <= 'ï' || r >= 'ĩ' && r <= 'ı' ||
		r >= '\u1ec8' && r <= '\u1ecb':
		return "i", true
	case r == 'ĳ':
		return "ij", true
	case r == 'ĵ':
		return "j", true
	case r == 'ķ':
		return "k", true
	case r >= 'ĺ' && r <= 'ł':
		return "l", true
	case r == 'ñ' || r >= 'ń' && r <= 'ŋ':
		return "n", true
	case r >= 'ò' && r <= 'ö' || r == 'ø' ||
		r >= 'ō' && r <= 'ő' ||
		r >= '\u1ecc' && r <= '\u1ee3':
		return "o", true
	case r == 'œ':
		return "oe", true
	case r >= 'ŕ' && r <= 'ř':
		return "r", true
	case r >= 'ś' && r <= 'š' || r == '\u0219':
		return "s", true
	case r == 'ß':
		return "ss", true
	case r >= 'ţ' && r <= 'ŧ' || r == '\u021b':
		return "t", true
	case r >= 'ù' && r <= 'ü' || r >= 'ũ' && r <= 'ų' ||
		r >= '\u1ee4' && r <= '\u1ef1':
		return "u", true
	case r == 'ŵ':
		return "w", true
	case r == 'ý' || r == 'ÿ' || r == 'ŷ' ||
		r >= '\u1ef2' && r <= '\u1ef9':
		return "y", true
	case r >= 'ź' && r <= 'ž':
		return "z", true
	}
	return "", false
}

// normLeg521 normalizes leg content for comparison:
// casefolded, Latin diacritics folded to base letters
// (r540), punctuation/symbols become spaces, whitespace
// collapsed. Letters, digits and combining marks survive,
// so Bengali vowel signs are preserved (r527); only
// combining diacritical marks (the Latin accent blocks)
// are dropped, so decomposed "cafe\u0301" equals "café".
func normLeg521(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '\u0300' && r <= '\u036f' ||
			r >= '\u1ab0' && r <= '\u1aff' ||
			r >= '\u1dc0' && r <= '\u1dff' {
			continue
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) ||
			unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Mc, r) {
			lower := unicode.ToLower(r)
			if folded, ok := foldLatin540(lower); ok {
				b.WriteString(folded)
			} else {
				b.WriteRune(lower)
			}
			continue
		}
		b.WriteByte(' ')
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

// legTokensContiguous527 reports whether needle tokens occur
// as a contiguous subsequence of haystack tokens.
func legTokensContiguous527(haystack, needle []string) bool {
	if len(needle) == 0 || len(needle) > len(haystack) {
		return false
	}
	for i := 0; i+len(needle) <= len(haystack); i++ {
		ok := true
		for j := range needle {
			if haystack[i+j] != needle[j] {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

// legContentMatches521 reports whether call content counts
// as the extracted leg (r527 token-boundary rules): content
// must be non-empty after normalization; no extracted leg
// keeps legacy counting. Otherwise the extracted tokens
// must occur contiguously in the content tokens (exact and
// expanded forms: "orion agent", "the orion agent review",
// "search button"), or the content tokens must be a
// head-prefix or tail-suffix of the extracted tokens
// covering at least half its characters ("Search" for
// "Search now" and "settings" for "account settings"
// count, r541; "agent"/"orion" for "orion agent" and
// "101"/"now" do not). A non-ASCII
// substring fallback keeps no-space scripts working in the
// expansion direction only (r539: extracted inside longer
// content, >=2 runes, >=half coverage, never glued to an
// ASCII letter/digit — "ঢাকায়"/"搜索按钮" count, "xঢাকা"
// does not; partial-word shortening "খুঁজু" for "খুঁজুন"
// fails closed via the head-prefix rule). Trivial
// substrings and morphological variants ("ear", "S",
// "Searching") never count; punctuated forms
// ("orion-agent") do.
func legContentMatches521(content, extracted string) bool {
	c := normLeg521(content)
	e := normLeg521(extracted)
	if e == "" {
		// r537 legpunct537 (Vega legmatch527 residual 2): a
		// punctuation-only extracted leg ("!!!") normalizes
		// to empty but is not a missing leg — conflating the
		// two let any content complete it. It counts only on
		// an exact raw match. A truly empty extracted leg
		// keeps legacy non-empty-content counting.
		if strings.TrimSpace(extracted) != "" {
			return strings.TrimSpace(content) == strings.TrimSpace(extracted)
		}
		return c != ""
	}
	if c == "" {
		return false
	}
	if c == e {
		return true
	}
	ct := strings.Fields(c)
	et := strings.Fields(e)
	if legTokensContiguous527(ct, et) {
		return true
	}
	if len(ct) < len(et) &&
		2*utf8.RuneCountInString(c) >= utf8.RuneCountInString(e) {
		if legTokensContiguous527(et[:len(ct)], ct) {
			return true
		}
		// r541 legtail541: tail-suffix shortening, ASCII only.
		// Non-ASCII legs keep the r539 bound (tail tokens fail
		// closed: "খুঁজুন" for "ঢাকা খুঁজুন" never counts).
		ascii := true
		for _, r := range e {
			if r > unicode.MaxASCII {
				ascii = false
				break
			}
		}
		if ascii && legTokensContiguous527(et[len(et)-len(ct):], ct) {
			return true
		}
	}
	// No-space scripts (r539 legglue539): substring fallback
	// in the expansion direction only — the extracted leg
	// inside longer content ("ঢাকায়" for "ঢাকা", "搜索按钮"
	// for "搜索"). Shortening never uses substring: partial
	// words ("খুঁজু" for "খুঁজুন") fail closed, exactly like
	// ASCII; the head/tail token rule above is the only
	// shortening path. The extracted side must
	// contain a non-ASCII rune, be at least 2 runes, cover
	// half the content, and occur at a position not glued to
	// an ASCII letter/digit ("xঢাকা"/"ঢাকাx" never count).
	// Same-script glued expansion remains a documented bound:
	// it is indistinguishable from a legit suffixed label.
	if utf8.RuneCountInString(e) >= 2 &&
		2*utf8.RuneCountInString(e) >= utf8.RuneCountInString(c) {
		nonASCII := false
		for _, r := range e {
			if r > unicode.MaxASCII {
				nonASCII = true
				break
			}
		}
		if nonASCII {
			for from := 0; from < len(c); {
				i := strings.Index(c[from:], e)
				if i < 0 {
					break
				}
				i += from
				glued := false
				if i > 0 {
					r, _ := utf8.DecodeLastRuneInString(c[:i])
					glued = r <= unicode.MaxASCII &&
						(unicode.IsLetter(r) || unicode.IsDigit(r))
				}
				if !glued && i+len(e) < len(c) {
					r, _ := utf8.DecodeRuneInString(c[i+len(e):])
					glued = r <= unicode.MaxASCII &&
						(unicode.IsLetter(r) || unicode.IsDigit(r))
				}
				if !glued {
					return true
				}
				from = i + 1
			}
		}
	}
	return false
}

// chainLegs456 reports which chain legs one browser call
// carries, content-checked against the extracted intent
// (r521): a type action is the type leg only when its value
// matches cs.value, a click action the click leg only when
// its text matches cs.label (or it is selector-only), and a
// navigate carries the type leg via value and/or the click
// leg via text (the synth409 chain shape). Malformed
// arguments carry no legs.
func (s *toolTurnState) chainLegs456(arguments string) (typeLeg, clickLeg bool) {
	var parsed struct {
		Action   string `json:"action"`
		Value    string `json:"value"`
		Text     string `json:"text"`
		Selector string `json:"selector"`
	}
	if err := json.Unmarshal([]byte(arguments), &parsed); err != nil {
		return false, false
	}
	switch strings.ToLower(strings.TrimSpace(parsed.Action)) {
	case "type":
		return legContentMatches521(parsed.Value, s.cs.value), false
	case "click":
		if strings.TrimSpace(parsed.Text) == "" {
			// Selector-only click: legitimate known-selector
			// click; an empty click carries no leg.
			return false, strings.TrimSpace(parsed.Selector) != ""
		}
		return false, legContentMatches521(parsed.Text, s.cs.label)
	case "navigate":
		return legContentMatches521(parsed.Value, s.cs.value),
			legContentMatches521(parsed.Text, s.cs.label)
	}
	return false, false
}

// chainLegShape521 reports whether a browser call is
// leg-shaped (type/click/navigate action) regardless of
// content match — used so gate denial stays terminal (r521).
func chainLegShape521(arguments string) bool {
	var parsed struct {
		Action string `json:"action"`
	}
	if err := json.Unmarshal([]byte(arguments), &parsed); err != nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(parsed.Action)) {
	case "type", "click", "navigate":
		return true
	}
	return false
}

// chainLegsComplete456 reports whether every extracted leg
// has succeeded. No extracted legs: complete on any leg
// success (legacy chainDone semantics for secret/login and
// unarmed turns, where extraction is empty by design).
func (s *toolTurnState) chainLegsComplete456() bool {
	if s.cs.value == "" && s.cs.label == "" {
		return s.cf.typeDone456 || s.cf.clickDone456
	}
	if s.cs.value != "" && !s.cf.typeDone456 {
		return false
	}
	if s.cs.label != "" && !s.cf.clickDone456 {
		return false
	}
	return true
}
