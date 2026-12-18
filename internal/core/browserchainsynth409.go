package core

// r409 lane A chainsynth: Atlas b863e479 live fail (defsel406
// promoted f4ecdcda + deployed) — chain-force refused the first
// plain navigate, the weak model plain navigated again through
// the r404 escape hatch, reserve-final + provider 400,
// type/click/title NOT done at 15933 tokens. Atlas: deterministic
// chain synthesis from task intent, not model choice.
//
// Root cause: every layer still needs the model to EMIT the
// chain — steer (r379/r400), refusal (r404, escape executes the
// repeat), default selector (r406, only reached if a value leg
// exists). Three live rounds prove the free model does not
// reliably emit it, so the executed plain navigate spends the
// simple-browser step and reserve-final ends the turn.
//
// Fix: parse the OWNER's input once at turn start (type value +
// click label, narrow patterns below). On an armed type/click
// turn, a plain navigate is rewritten BEFORE the assistant
// message is recorded and before the gate, into the one-call
// chain: same url + value + text, NO selector (defsel406
// resolves textarea/input[name=q] exactly-one-visible in-page).
// History, approval card and execution therefore all show the
// same synthesized call; origin/credential/editable guards
// downstream are unchanged. Synthesis fires once per turn, only
// before any browser action, and only with an extractable
// value or click label; otherwise the r404 refusal + escape is
// byte-identical. Model-emitted chains and read-only turns are
// untouched.
//
// r412: Atlas e1b3cdac — synth deployed but not triggering.
// Refusal firing proves armed+plain-key, so extraction was
// empty: verb-first English only. Field-first, bare search
// verb and Bengali value/label-first phrasings now extract;
// armed-but-empty logs (no input echo) in agent.go.
//
// r416: Atlas deefc590 — navigate + homepage title, type/click
// NOT done, reserve-final, 24,467 tok; exact prompt/sequence
// UNVERIFIED, so the whole fall-through class is closed:
// search/enter/write/খুঁজ arming (chainforce), partial-chain
// completion (only missing extracted legs added, model fields
// kept), extract/auto-with-URL rewritten to the navigate chain,
// synth completion after a prior browser action while legs are
// undone (repeat plain navigate on a continuation becomes the
// chain, not a navdedup stub), implied Search click leg for
// search-verb intent (typing alone never submits), navigate+legs
// classified complex, and one reserve chain exemption while
// armed legs are undone (agent.go). Fires once; a gate-denied
// or succeeded chain is terminal (cf.chainDone).
//
// Security: value/label come from the owner's own input only,
// never page/model text; secret-looking input (password/otp/
// pin/token/...) is never synthesized; caps mirror browserargs
// (value 512B, text 192B) and control/format characters refuse
// synthesis, so the approval card can show exactly what runs.

import (
	"encoding/json"
	"regexp"
	"strings"

	"github.com/irfan/orion/internal/browserargs"
	"github.com/irfan/orion/internal/permissions"
)

// chainSynth409 is the extracted owner intent for one turn.
type chainSynth409 struct {
	value string // type leg value; "" = none extracted
	label string // click leg text; "" = none extracted
	done  bool   // synthesis already fired this turn
}

// Go RE2 has no lookahead, so extraction is verb+rest regex
// plus delimiter cutting in code (cutSynth409).
var (
	chainSynthValueVerb409 = regexp.MustCompile(`(?is)\b(?:type|typing|fill|enter|entering|write|writing|search\s+for|searching\s+for)\b\s+(?:in\s+)?(.+)$`)
	// r412: field-first phrasing (Atlas e1b3cdac armed-but-empty:
	// "type in the search box <value>" captured the field and was
	// rejected, discarding the label too).
	chainSynthFieldFirst412 = regexp.MustCompile(`(?is)\b(?:type|typing|fill|enter|entering|write|writing)\b\s+(?:(?:in|into|on)\s+)?(?:the\s+)?(?:search\s+box|search\s+field|box|field|input)\b\s*(?:with\s+|:\s*)?(.+)$`)
	chainSynthSearchVerb412 = regexp.MustCompile(`(?is)\bsearch\b\s+(.+)$`)
	chainSynthLabelVerb409  = regexp.MustCompile(`(?is)\b(?:click|clicking|press|pressing)\b\s*:?\s*(?:on\s+)?(?:the\s+)?(.+)$`)
	// r542: a comma clause ending in a Banglish likhe/type-kore
	// verb is a separate instruction clause, never part of an
	// earlier bare put/input/query value ("input orion agent,
	// note likhe rakho..." captured through the clause once
	// the bare put rest correctly won over the likhe rest).
	chainSynthValueCut409 = regexp.MustCompile(`(?i)\s+(?:and|then)\s+(?:click|clicking|press|pressing|submit|tell|report|read)\b|\s*[,;]\s*(?:click|clicking|press|pressing|submit|tell|report|read)\b|\s*[,;][^,;.!?\n]*\b(?:likhe|likho|lekho|likhun|type\s+kore|type\s+koro|search\s+kore|search\s+koro)\b|\s+(?:in|into|on)\s+(?:the\s+)?(?:search\s+box|search\s+field|box|field)\b|\s+(?:on|in)\s+(?:duckduckgo\.com|duckduckgo|google|youtube)\b|[.!?\n]`)
	// r516: " to " is cut purpose-aware in cutLabelTo516, not
	// here — a blanket cut truncated "Log in to your account".
	chainSynthLabelCut409 = regexp.MustCompile(`(?i)\s+button\b|\s*[,;.]|\s+(?:and|then)\s+|\n`)
)

// cutSynth409 takes the text after a verb: a quoted span keeps
// inner spaces up to its closing quote; otherwise cut at the
// earliest delimiter.
func cutSynth409(rest string, cut *regexp.Regexp) string {
	rest = strings.TrimSpace(rest)
	for _, q := range [][2]string{{`"`, `"`}, {"'", "'"}, {"“", "”"}} {
		if strings.HasPrefix(rest, q[0]) {
			if end := strings.Index(rest[len(q[0]):], q[1]); end > 0 {
				return rest[len(q[0]) : len(q[0])+end]
			}
			return ""
		}
	}
	if loc := cut.FindStringIndex(rest); loc != nil {
		rest = rest[:loc[0]]
	}
	return strings.TrimSpace(rest)
}

// extractChainSynth409 parses owner input. Zero value = no
// synthesis (fallback path). Only called on armed turns.
func extractChainSynth409(input string) chainSynth409 {
	lower := strings.ToLower(input)
	// r423: typed-value secret context only; a bare mention
	// (budget "tokens", "needs no password") must not kill
	// synthesis of a plain query. Extracted legs are re-checked
	// below via chainSecretRefuse423.
	if chainSecretRefuse423(input, "", "") {
		return chainSynth409{}
	}
	var out chainSynth409
	// r412 candidate value rests, most specific first: field-first,
	// verb-first, bare search verb, Bengali value-first
	// (<value> টাইপ/লিখে). First candidate that survives the
	// reject guards wins. r416: a rest sourced from a search verb
	// (search/search for/খুঁজ) implies the Search click leg when
	// no label was extracted — typing alone never submits, so a
	// value-only chain could never reach the results title.
	type valueRest416 struct {
		rest   string
		search bool
	}
	var rests []valueRest416
	if m := chainSynthFieldFirst412.FindStringSubmatch(input); m != nil {
		rests = append(rests, valueRest416{rest: m[1]})
	}
	if m := chainSynthColon423.FindStringSubmatch(input); m != nil {
		rests = append(rests, valueRest416{rest: m[2],
			search: strings.EqualFold(m[1], "search")})
	}
	if m := chainSynthFieldColon423.FindStringSubmatch(input); m != nil {
		rests = append(rests, valueRest416{rest: m[1]})
	}
	if m := chainSynthValueVerb409.FindStringSubmatch(input); m != nil {
		rests = append(rests, valueRest416{rest: m[1],
			search: strings.Contains(lower, "search for") ||
				strings.Contains(lower, "searching for")})
	}
	if rest, ok := searchVerbRest412(input); ok {
		rests = append(rests, valueRest416{rest: rest, search: true})
	}
	if rest, search, ok := bengaliValueRest412(input); ok {
		rests = append(rests, valueRest416{rest: rest, search: search})
	}
	// r427: put/input/query verbs, Banglish value-before-verb,
	// value-before-field (browserchaindet427.go). r528 (Vega
	// 2ea8ddfe residual 3): Banglish value-before-verb precedes
	// a determiner-led put rest, mirroring Bengali-script
	// order above — in "put the book in the box, orion agent
	// likhe..." the likhe clause carries the typed value, not
	// the earlier determiner-led put object. r542 (Vega
	// c7a345e7 mixextract528 residual 1): a bare put rest is
	// the explicit typed value and wins over a later likhe
	// clause ("put orion agent in the box, note likhe
	// rakho..." extracted "note").
	banglishRest, banglishSearch, banglishOK := banglishValueRest427(input)
	putRest, putBare, putOK := putInputRest427(input)
	if putOK && putBare {
		rests = append(rests, valueRest416{rest: putRest})
	}
	if banglishOK {
		rests = append(rests, valueRest416{rest: banglishRest, search: banglishSearch})
	}
	if putOK && !putBare {
		rests = append(rests, valueRest416{rest: putRest})
	}
	if rest, ok := valueBeforeFieldRest427(input); ok {
		rests = append(rests, valueRest416{rest: rest})
	}
	if rest, ok := quotedValueRest423(input); ok {
		rests = append(rests, valueRest416{rest: rest})
	}
	// r429: phrasing-independent last resort — scaffolding-strip
	// leftover in search context (browserchaindet429.go).
	if rest, ok := genericSearchValue429(input); ok {
		rests = append(rests, valueRest416{rest: rest, search: true})
	}
	searchValue416 := false
	for _, cand := range rests {
		rest := cand.rest
		v := cutSynth409(rest, chainSynthValueCut409)
		v = strings.TrimSpace(strings.Trim(v, `"'“”`))
		// r518 (Vega 12696e6f residual 3): an explicitly
		// quoted span is owner-specified literal text, never
		// instruction — no suffix/aux trimming and no
		// startsAux427 rejection, or type "করে দেখুন" is
		// rejected whole and the generic fallback invents
		// the truncated tail "দেখুন". Secret/control/length
		// guards below still apply.
		quoted518 := strings.HasPrefix(strings.TrimSpace(rest), `"`) ||
			strings.HasPrefix(strings.TrimSpace(rest), "'") ||
			strings.HasPrefix(strings.TrimSpace(rest), "“")
		if !quoted518 {
			// r427: truncate field/site/auxiliary suffixes
			// instead of rejecting the whole capture.
			v = sanitizeValue427(v)
			v = trimAux429(v)
			v = strings.TrimSuffix(v, " please")
		}
		// Reject captures that are really the field, a pronoun
		// placeholder, or a missed delimiter.
		lv := strings.ToLower(v)
		switch {
		case v == "" || len(v) > 512:
		case strings.Contains(lv, "search box") || strings.Contains(lv, "search field"):
		case lv == "the" || lv == "it" || lv == "something" || lv == "anything":
		case strings.Contains(lv, " click") || strings.Contains(lv, " then "):
			// covers " clicking" too (" click" prefix)
		case !quoted518 && (strings.Contains(lv, " likhe") ||
			strings.Contains(lv, " likho") ||
			strings.Contains(lv, " lekho") ||
			strings.Contains(lv, " likhun")):
			// r557 (Vega 9a603c58 residual 5): a capture
			// containing the Banglish write verb is the
			// instruction clause ("e hello likhe search
			// press" field-first rest), never the value;
			// the likhe-clause rest carries the real value.
		case strings.Contains(lv, "ক্লিক") || strings.Contains(lv, "টাইপ"):
		case !quoted518 && startsAux427(v):
		case startsReport429(v):
		case hasSynthControl409(v):
		default:
			out.value = v
			searchValue416 = cand.search
		}
		if out.value != "" {
			break
		}
	}
	// r445 clickaux445: an auxiliary captured as the label
	// ("click করো") is cleared, never executed; the clearing
	// is remembered so the implied Search leg below can fire
	// in search context instead of a type-only chain that
	// never submits.
	labelAuxCleared445 := false
	// r518 (Vega 12696e6f residual 4): quoted label is literal
	// button text (click "খুলুন" / "করে দেখুন"); the aux
	// guard and clause reduction must not clear it into a
	// wrong recovery ("browser").
	labelQuoted518 := false
	if m := chainSynthLabelVerb409.FindStringSubmatch(input); m != nil {
		raw := strings.TrimSpace(m[1])
		labelQuoted518 = strings.HasPrefix(raw, `"`) ||
			strings.HasPrefix(raw, "'") ||
			strings.HasPrefix(raw, "“")
		l := cutLabelTo516(strings.TrimSpace(cutSynth409(m[1], chainSynthLabelCut409)))
		if !labelQuoted518 {
			// r556 (Vega 9a603c58 residual 2): press/click
			// capture "<label> বাটনে click করো" is the
			// pre-marker label, never marker+click+aux
			// garbage.
			fields := strings.Fields(l)
			for i := 1; i+1 < len(fields); i++ {
				switch fields[i] {
				case "বাটনে", "বাটন", "বক্সে", "বক্স", "ফিল্ডে", "ফিল্ড":
					if fields[i+1] == "click" || fields[i+1] == "ক্লিক" {
						l = strings.Join(fields[:i], " ")
					}
				}
			}
		}
		if l != "" && !labelQuoted518 && startsAux427(l) {
			labelAuxCleared445 = true
		}
		ll := strings.ToLower(l)
		switch {
		case l == "" || len(l) > 192:
		case ll == "it" || ll == "there" || ll == "something" ||
			ll == "anything" || ll == "button" || ll == "link":
		case !labelQuoted518 && startsAux427(l):
		case hasSynthControl409(l):
		default:
			out.label = l
		}
		if out.label == "" {
			labelQuoted518 = false
		}
	}
	if out.label == "" {
		// r412 Bengali label-first: <label> ক্লিক / <label> বাটনে ক্লিক.
		if l, ok := bengaliLabel412(input); ok && len(l) <= 192 &&
			!hasSynthControl409(l) {
			out.label = l
		}
	}
	if out.label == "" {
		// r427 Banglish label-first: <label> click kore.
		if l, ok := banglishLabel427(input); ok &&
			!hasSynthControl409(l) {
			out.label = l
		}
	}
	// r429: clause-sized label captures reduce to the button
	// word. r518: a quoted literal label is never reduced.
	if !labelQuoted518 {
		out.label = sanitizeLabel429(out.label)
	}
	// r445: final validity gate for every label source — a
	// clause reduced to its last token can still land on an
	// auxiliary ("... সার্চ করো ক্লিক" -> "করো"); clear it so
	// recovery/implied legs decide, never click garbage.
	// r518: quoted literal label exempt (residual 4).
	if out.label != "" && !labelQuoted518 && startsAux427(out.label) {
		out.label = ""
		labelAuxCleared445 = true
	}
	// r445: a Bengali সার্চ label in search context is the
	// English Search button (mirrors banglish search->Search);
	// outside search context the literal label is untouched.
	if out.label == "সার্চ" && chainSearchContext429(input) {
		out.label = "Search"
	}
	if out.label == "" && out.value != "" && labelAuxCleared445 &&
		chainSearchContext429(input) {
		// r445 implied submit leg: click intent was present
		// but its label was auxiliary garbage; in search
		// context with a typed value the submit leg is Search.
		out.label = "Search"
	}
	if out.label == "" && out.value != "" && submitSearchLabel423(input) {
		// r423 implied submit leg in search context.
		out.label = "Search"
	}
	if out.label == "" && out.value != "" && searchValue416 {
		// r416 implied submit leg for search-verb intent; the
		// approval card shows text=Search exactly as it runs.
		out.label = "Search"
	}
	// A click label alone synthesizes a click-only chain only
	// when no type verb was present: type intent with an
	// unextractable value must fall back, never click empty.
	// A value alone synthesizes a type-only chain.
	// r518 (Vega 12696e6f residual 6): "Type button e click
	// করো" — Type is the button name (noun), not a type verb;
	// counting it as type intent killed the click-only chain
	// at this gate even after the label recovered. A value
	// verb whose rest starts button/box/field is noun use
	// (nounRest441 precedent).
	valueVerb518 := false
	for _, m := range chainSynthValueVerb409.FindAllStringSubmatch(input, -1) {
		if !nounRest441(m[1]) {
			valueVerb518 = true
			break
		}
	}
	// r531 (Vega 3178762b residual 5): click/press/ক্লিক
	// টাইপ and টাইপ বাটনে are literal-label noun use, not
	// type intent (chainTypeIntent429 precedent).
	typeNoun531 := input
	for _, noun := range []string{
		"click টাইপ", "press টাইপ", "ক্লিক টাইপ",
		"টাইপ বাটনে", "টাইপ বাটন",
		// r556 (Vega 9a603c58 residuals 2+6): টাইপ/সার্চ
		// before a box/field marker is noun use too.
		"টাইপ বক্সে", "টাইপ বক্স", "টাইপ ফিল্ডে", "টাইপ ফিল্ড",
		"সার্চ বাটনে", "সার্চ বাটন", "সার্চ বক্সে", "সার্চ বক্স",
		"সার্চ ফিল্ডে", "সার্চ ফিল্ড",
	} {
		typeNoun531 = strings.ReplaceAll(typeNoun531, noun, " ")
	}
	typeVerb := valueVerb518 ||
		chainSynthFieldFirst412.MatchString(input) ||
		chainSynthColon423.MatchString(input) ||
		chainTypeIntent427(input) ||
		chainTypeIntent429(typeNoun531) ||
		strings.Contains(typeNoun531, "টাইপ") ||
		strings.Contains(input, "লিখ") ||
		strings.Contains(input, "খুঁজ")
	if typeVerb && out.value == "" {
		return chainSynth409{}
	}
	if chainSecretRefuse423(input, out.value, out.label) {
		return chainSynth409{}
	}
	return out
}

// searchVerbRest412 returns the text after a bare "search" verb
// ("search orion agent and click Search"). A "search" that is
// really the click label or the field (click Search, the Search
// button, search box) is skipped: RE2 has no lookbehind, so the
// preceding/following word is checked in code.
func searchVerbRest412(input string) (string, bool) {
	for _, loc := range chainSynthSearchVerb412.FindAllStringSubmatchIndex(input, -1) {
		rest := input[loc[2]:loc[3]]
		first := strings.ToLower(strings.Fields(rest + " ")[0])
		// r557 (Vega 9a603c58 residual 5): search before
		// click/press/ক্লিক is the label noun ("...likhe
		// search click kore"), never a search verb — its
		// rest sanitized to the invented value "click" and
		// preceded the correct Banglish likhe rest.
		if first == "box" || first == "field" || first == "button" ||
			first == "for" || first == "click" || first == "press" ||
			first == "ক্লিক" {
			continue
		}
		before := strings.ToLower(strings.TrimSpace(input[:loc[0]]))
		if strings.HasSuffix(before, "click") ||
			strings.HasSuffix(before, "press") ||
			strings.HasSuffix(before, " the") {
			continue
		}
		return rest, true
	}
	return "", false
}

// bengaliValueRest412 extracts <value> from Bengali value-first
// phrasing: "<value> টাইপ করে" / "<value> লিখে" / r416
// "<value> খুঁজে" (search). The value is the last clause before
// the verb (after খুলে/করে/comma), quoted or bare; returned as
// a rest for cutSynth409, with search=true for খুঁজ verbs.
func bengaliValueRest412(input string) (string, bool, bool) {
	for _, verb := range []struct {
		text   string
		search bool
	}{
		{" টাইপ", false}, {" লিখে", false}, {" লিখুন", false},
		{" লেখো", false}, {" খুঁজে", true}, {" খুঁজুন", true},
		{" খোঁজো", true}, {" সার্চ", true},
	} {
		i := strings.Index(input, verb.text)
		if i < 0 {
			continue
		}
		// r531 (Vega 3178762b residual 4): noun-সার্চ/টাইপ
		// ("সার্চ বাটনে click করো") is the click label,
		// never a value-first verb — the site prefix became
		// invented value "browser e example".
		if verb.text == " সার্চ" || verb.text == " টাইপ" {
			rest := input[i+len(verb.text):]
			// r556 (Vega 9a603c58 residual 6): box/field
			// markers are noun use too ("সার্চ বক্সে").
			noun := false
			for _, marker := range []string{
				" বাটনে", " বাটন", " বক্সে", " বক্স",
				" ফিল্ডে", " ফিল্ড",
			} {
				if strings.HasPrefix(rest, marker) {
					noun = true
					break
				}
			}
			if noun {
				continue
			}
		}
		seg := input[:i]
		for _, sep := range []string{"খুলে ", "করে ", ", ", "। ", "বক্সে "} {
			if j := strings.LastIndex(seg, sep); j >= 0 {
				seg = seg[j+len(sep):]
			}
		}
		seg = strings.TrimSpace(seg)
		// r518 (Vega 12696e6f residual 5): সার্চ/টাইপ right
		// after click/ক্লিক is the click label object, not a
		// value-first verb — "click সার্চ" on example.com
		// made the instruction prefix the value ("open
		// example", cut at the .com period). Mirror
		// searchVerbRest412's click-before guard.
		if strings.HasSuffix(strings.ToLower(seg), "click") ||
			strings.HasSuffix(strings.ToLower(seg), "press") ||
			strings.HasSuffix(seg, "ক্লিক") {
			continue
		}
		// r440 chaindetfix440 (Vega f5f50f5f): noun-সার্চ
		// ("...খুলে সার্চ রেজাল্টের টাইটেল পড়ো", read-only) made
		// the browser/site prefix the value: separators need a
		// trailing space, so a seg-final খুলে/করে survived.
		// Strip it, drop a leading ব্রাউজারে, and reject a seg
		// that is only browser/site words — zero legs.
		for {
			trimmed := strings.TrimSpace(strings.TrimSuffix(
				strings.TrimSuffix(seg, " খুলে"), " করে"))
			trimmed = strings.TrimSpace(
				strings.TrimPrefix(trimmed, "ব্রাউজারে "))
			if trimmed == seg {
				break
			}
			seg = trimmed
		}
		if seg != "" && !bengaliSiteOnly440(seg) {
			return seg, verb.search, true
		}
	}
	return "", false, false
}

// bengaliSiteOnly440 reports a Bengali value seg made only of
// browser/site words ("duckduckgo.com", "ব্রাউজারে google") —
// the noun-সার্চ prefix, never a query.
func bengaliSiteOnly440(seg string) bool {
	for _, f := range strings.Fields(strings.ToLower(seg)) {
		switch strings.Trim(f, `"'“”.,;:!?()[]{}`) {
		case "ব্রাউজারে", "ব্রাউজার", "browser", "the", "in", "খুলে", "করে",
			// r531 (Vega 3178762b residual 4): romanized
			// site-prefix tokens are scaffolding too.
			"e", "te", "khule", "khulo", "kore", "koro", "dao",
			"বাটনে", "বাটন",
			"duckduckgo.com", "duckduckgo", "google.com", "google",
			"youtube.com", "youtube":
		default:
			return false
		}
	}
	return true
}

// bengaliLabel412 extracts <label> from "<label> ক্লিক" /
// "<label> বাটনে ক্লিক": the last clause before ক্লিক, minus a
// trailing বাটনে/বাটন.
func bengaliLabel412(input string) (string, bool) {
	i := strings.Index(input, " ক্লিক")
	if i < 0 {
		return "", false
	}
	// r531 (Vega 3178762b residual 3): label after ক্লিক
	// ("ক্লিক সার্চ") is the literal button text; the
	// label-before clause reduction landed on "and". An
	// auxiliary after ক্লিক ("সার্চ বাটনে ক্লিক করো")
	// falls through to label-before recovery.
	if rest := strings.TrimSpace(input[i+len(" ক্লিক"):]); rest != "" {
		// r556 (Vega 9a603c58 residual 3): label after
		// ক্লিক is multiword ("ক্লিক Sign in with
		// Google"), bounded by aux/title/button/comma.
		var kept []string
		for _, f := range strings.Fields(rest) {
			cand := strings.Trim(f, `"'“”.,;:!?।`)
			if cand == "" || startsAux427(cand) {
				break
			}
			switch strings.ToLower(cand) {
			case "title", "টাইটেল", "button", "বাটনে", "বাটন",
				"and", "then", "আর", "এবং":
				goto collected
			}
			kept = append(kept, cand)
			if strings.HasSuffix(f, ",") || strings.HasSuffix(f, "।") ||
				len(kept) >= 5 {
				break
			}
		}
	collected:
		if len(kept) > 0 {
			return cutLabelTo516(strings.Join(kept, " ")), true
		}
	}
	seg := input[:i]
	for _, sep := range []string{"করে ", "লিখে ", ", ", "। "} {
		if j := strings.LastIndex(seg, sep); j >= 0 {
			seg = seg[j+len(sep):]
		}
	}
	seg = strings.TrimSpace(seg)
	seg = strings.TrimSuffix(seg, " বাটনে")
	seg = strings.TrimSuffix(seg, " বাটন")
	if seg == "" || strings.Contains(seg, "টাইপ") {
		return "", false
	}
	// r531: a clause ending in a conjunction has no label
	// before ক্লিক ("...browser and ক্লিক করো").
	if fields := strings.Fields(seg); len(fields) > 0 {
		switch strings.ToLower(fields[len(fields)-1]) {
		case "and", "then", "আর", "এবং":
			return "", false
		}
	}
	return strings.TrimSpace(strings.Trim(seg, `"'“”`)), true
}

func hasSynthControl409(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

// synthesizeChain409 rewrites one navigate-shaped call into
// the one-call chain when owner intent was extracted. Returns
// the new arguments, or "" to leave the call untouched. Fires
// once per turn. r416: plain navigate, partial chain (only
// missing extracted legs added; model selector/value/text
// kept), and extract/auto/default-with-URL (wrong-action read
// on an armed turn) all complete deterministically, including
// after a prior browser action while legs are still undone —
// a repeat plain navigate on a reserve continuation becomes
// the chain instead of a navdedup stub. Never after the chain
// succeeded or was gate-denied (cf.chainDone). Legs bind to
// the call's own URL origin; approval stays URL-bound and the
// downstream credential/editable/readback guards are unchanged.
func (s *toolTurnState) synthesizeChain409(toolName, arguments string) string {
	if !s.cf.armed || s.cs.done || s.cf.chainDone {
		return ""
	}
	if s.cs.value == "" && s.cs.label == "" {
		return ""
	}
	if permissions.NormalizeToolName(toolName) != "browser" {
		return ""
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(arguments), &fields); err != nil {
		return ""
	}
	field := func(k string) string {
		var v string
		if raw, ok := fields[k]; ok && json.Unmarshal(raw, &v) == nil {
			return v
		}
		return ""
	}
	url := strings.TrimSpace(field("url"))
	if url == "" || url == "about:blank" {
		return "" // chain needs an origin to bind approval to
	}
	action := strings.ToLower(strings.TrimSpace(field("action")))
	switch action {
	case "navigate":
	case "extract", "auto", "":
		// Wrong-action read: a selector here is extraction/
		// session scoping, not a type target — ambiguous,
		// leave the call untouched. r436: expect_origin is
		// handled below (same-origin strips, cross refuses).
		if strings.TrimSpace(field("selector")) != "" {
			return ""
		}
	default:
		return ""
	}
	// r436 (Atlas 4948eea): stray expect_origin/direction on
	// a navigate-shaped call used to ride into the synthesized
	// chain, making it Parse-invalid while cs.done consumed
	// the once. Same-origin expect_origin strips (origin binds
	// from url); cross-origin refuses without consuming.
	if origin := strings.TrimSpace(field("expect_origin")); origin != "" {
		urlOrigin, err := browserargs.OriginOf(url)
		if err != nil || urlOrigin != canonicalOrigin436(origin) {
			return ""
		}
		delete(fields, "expect_origin")
	}
	delete(fields, "direction")
	addValue := s.cs.value != "" && strings.TrimSpace(field("value")) == ""
	addText := s.cs.label != "" && strings.TrimSpace(field("text")) == ""
	if action == "navigate" && !addValue && !addText {
		return "" // model chain already carries the legs
	}
	// Drop empty chain fields the model may have sent; a
	// present empty selector would fail browserargs and block
	// the defsel406 default.
	for _, k := range []string{"selector", "value", "text"} {
		if raw, ok := fields[k]; ok {
			var v string
			if json.Unmarshal(raw, &v) == nil &&
				strings.TrimSpace(v) == "" {
				delete(fields, k)
			}
		}
	}
	if action != "navigate" {
		raw, err := json.Marshal("navigate")
		if err != nil {
			return ""
		}
		fields["action"] = raw
	}
	if addValue {
		raw, err := json.Marshal(s.cs.value)
		if err != nil {
			return ""
		}
		fields["value"] = raw
	}
	if addText {
		raw, err := json.Marshal(s.cs.label)
		if err != nil {
			return ""
		}
		fields["text"] = raw
	}
	out, err := json.Marshal(fields)
	if err != nil {
		return ""
	}
	// r436: never emit a Parse-invalid chain or consume the
	// once on a shape the tool can never execute.
	if _, err := browserargs.Parse(out); err != nil {
		return ""
	}
	s.cs.done = true
	return string(out)
}
