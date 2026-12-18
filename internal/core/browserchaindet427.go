package core

// r427 lane A chaindet427: Atlas cd4ca693 live fail — chaindet423
// promoted main 155115db + deployed, plain/refused/deduped,
// ceiling 27625, type/click/title NOT done. The synth
// args-replacement site (agent.go, pre-gate) is verified; refusal
// proves extractChainSynth409 still returned empty (exact prompt
// UNVERIFIED). Remaining extraction-empty / wrong-leg class:
//
//   - Value capture rejected whole when a site name intervenes
//     before the field ("type orion agent in the DuckDuckGo
//     search box and click Search"): the value cut needs
//     in/into/on+(the)?+search box directly, so the capture keeps
//     the field suffix and the "search box" reject kills it.
//     Now captures are sanitized (field/site/click suffix
//     truncated) before the reject guards, not discarded.
//   - Type-like verbs put/input/query (find/look up in search
//     context) extracted nothing: label-only synth, value leg
//     missing. Value-before-field with no verb likewise.
//   - Banglish (romanized Bengali) value-before-verb: "browser e
//     duckduckgo.com khule search box e orion agent type kore
//     Search click kore title bolo" — verb-first captures are the
//     auxiliary ("kore title bolo"), likhe/search-kore forms
//     likewise, and the click label capture is "kore title bolo",
//     never "Search". Prior rounds added Bengali script only.
//
// Innocent paths preserved: legs from owner input only, secret
// guard (r423 typed-context + leg recheck) unchanged — put/likhe
// password still refuses via leg recheck; read-only untouched;
// unextractable value still never click-only synthesizes
// (type-intent gate extended to the new verbs); approval/origin/
// credential/editable guards downstream unchanged.

import (
	"regexp"
	"strings"
)

var (
	// Field/site suffixes truncated from a value capture instead
	// of rejecting the whole capture (site-intervening form).
	chainValueSuffix427 = regexp.MustCompile(`(?i)\s+(?:in|into|on|at)\s+(?:the\s+)?(?:duckduckgo|google|youtube)(?:\.com)?(?:'s)?\s+(?:search\s+box|search\s+field|box|field)\b.*$|\s+(?:in|into|on|at)\s+(?:the\s+)?(?:search\s+box|search\s+field)\b.*$|\s+(?:search\s+box|search\s+field)\b.*$|\s+(?:kore|koro|korun|dao)\b.*$`)
	chainPutInput427    = regexp.MustCompile(`(?is)\b(?:put|input|query)\b\s+(.+)$`)
	chainFind427        = regexp.MustCompile(`(?is)\b(?:find|look\s+up)\b\s+(.+)$`)
	chainBeforeField427 = regexp.MustCompile(`(?is)(.+?)\s+(?:in|into|to)\s+(?:the\s+)?(?:duckduckgo|google|youtube)?\s*(?:search\s+box|search\s+field)\b`)
	chainQuoted427      = regexp.MustCompile(`"([^"]+)"|'([^']+)'|“([^”]+)”`)
)

// sanitizeValue427 truncates field/site/auxiliary suffixes from a
// value capture ("orion agent in the DuckDuckGo search box" ->
// "orion agent") so the reject guards see the query itself.
func sanitizeValue427(v string) string {
	return strings.TrimSpace(chainValueSuffix427.ReplaceAllString(v, ""))
}

// startsAux427 reports whether a capture is only a Banglish
// auxiliary phrase ("kore title bolo" captured after an English
// verb in a Banglish sentence), never a value or label.
func startsAux427(s string) bool {
	fields := strings.Fields(strings.ToLower(s))
	if len(fields) == 0 {
		return true
	}
	switch fields[0] {
	case "kore", "koro", "korun", "dao", "bolo", "bolen", "bolun":
		return true
	}
	return false
}

// clauseValue427 extracts the value from the clause segment
// before a Banglish verb or field phrase: field/open prefixes
// and earlier clauses are stripped, a quoted span wins, and
// question/report clauses are rejected (not a typed value).
func clauseValue427(seg string) (string, bool) {
	seg = strings.TrimSpace(seg)
	if m := chainQuoted427.FindStringSubmatch(seg); m != nil {
		span := strings.TrimSpace(m[1] + m[2] + m[3])
		if span != "" && !strings.Contains(strings.ToLower(span), "://") {
			return span, true
		}
	}
	for {
		changed := false
		for _, sep := range []string{
			" search box e ", " search box-e ", " box e ",
			" khule ", " khulo ", " browser e ",
			" duckduckgo te ", " google e ", " youtube e ",
			", ", "; ", " kore ", " and then ", " then ",
		} {
			if j := strings.LastIndex(strings.ToLower(seg), sep); j >= 0 {
				seg = strings.TrimSpace(seg[j+len(sep):])
				changed = true
			}
		}
		if !changed {
			break
		}
	}
	// Strip leading filler/verb words ("put orion agent",
	// "open duckduckgo.com orion agent" keeps the site token
	// rejected below, so only pure filler is stripped).
	for {
		fields := strings.Fields(seg)
		if len(fields) == 0 {
			return "", false
		}
		switch strings.ToLower(fields[0]) {
		case "put", "type", "enter", "input", "query", "please",
			"the", "a", "an", "browser", "search":
			seg = strings.TrimSpace(strings.Join(fields[1:], " "))
		default:
			goto stripped
		}
	}
stripped:
	seg = strings.TrimSpace(strings.Trim(seg, `"'“”.,;:!?`))
	lower := strings.ToLower(seg)
	if seg == "" || len(seg) > 512 || startsAux427(seg) {
		return "", false
	}
	for _, bad := range []string{
		".com", "://", "search box", "search field", "title",
		"button", "click", "kore", "bolo", "টাইপ", "ক্লিক",
	} {
		if strings.Contains(lower, bad) {
			return "", false
		}
	}
	switch strings.Fields(lower)[0] {
	case "tell", "what", "show", "read", "report", "check", "see",
		"open", "navigate", "visit", "ki", "kita":
		return "", false
	}
	return seg, true
}

// putInputRest427: put/input/query value rests. Put requires a
// field context ("put X in the search box"); find/look up
// require search context, so a read-only find never synthesizes
// a type leg on an armed click turn.
func putInputRest427(input string) (string, bool) {
	lower := strings.ToLower(input)
	if loc := chainPutInput427.FindStringSubmatchIndex(input); loc != nil {
		verb := strings.ToLower(strings.Fields(input[loc[0]:])[0])
		if verb != "put" || strings.Contains(lower, "search box") ||
			strings.Contains(lower, "search field") ||
			strings.Contains(lower, " box") {
			return input[loc[2]:loc[3]], true
		}
	}
	if strings.Contains(lower, "search") ||
		strings.Contains(lower, "duckduckgo") ||
		strings.Contains(lower, "google") {
		if m := chainFind427.FindStringSubmatch(input); m != nil {
			return m[1], true
		}
	}
	return "", false
}

// banglishValueRest427 extracts <value> from romanized-Bengali
// value-before-verb phrasing: "<value> type kore" / "<value>
// likhe" / "<value> search kore" (search implies the Search
// leg, mirroring r416). The value is the clause before the verb.
func banglishValueRest427(input string) (string, bool, bool) {
	lower := strings.ToLower(input)
	for _, verb := range []struct {
		text   string
		search bool
	}{
		{" type kore", false}, {" type koro", false},
		{" likhe", false}, {" likho", false},
		{" lekho", false}, {" likhun", false},
		{" search kore", true}, {" search koro", true},
		{" khuje", true}, {" khujo", true}, {" khujun", true},
	} {
		i := strings.Index(lower, verb.text)
		if i < 0 {
			continue
		}
		if v, ok := clauseValue427(input[:i]); ok {
			return v, verb.search, true
		}
	}
	return "", false, false
}

// valueBeforeFieldRest427: "<value> in the search box, click
// Search" with no type verb at all.
func valueBeforeFieldRest427(input string) (string, bool) {
	m := chainBeforeField427.FindStringSubmatch(input)
	if m == nil {
		return "", false
	}
	return clauseValue427(m[1])
}

// banglishLabel427 extracts <label> from "<label> click kore" /
// "<label> button e click kore": the last clause before click,
// minus a trailing button/e/te, last one or two words.
func banglishLabel427(input string) (string, bool) {
	lower := strings.ToLower(input)
	i := -1
	for _, verb := range []string{" click kore", " click koro", " click korun"} {
		if j := strings.Index(lower, verb); j >= 0 && (i < 0 || j < i) {
			i = j
		}
	}
	if i < 0 {
		return "", false
	}
	seg := strings.TrimSpace(input[:i])
	for _, sep := range []string{", ", "; ", " kore ", " likhe ", " khule "} {
		if j := strings.LastIndex(strings.ToLower(seg), sep); j >= 0 {
			seg = strings.TrimSpace(seg[j+len(sep):])
		}
	}
	for _, suf := range []string{" button e", " botton e", " button", " e", " te"} {
		if strings.HasSuffix(strings.ToLower(seg), suf) {
			seg = strings.TrimSpace(seg[:len(seg)-len(suf)])
		}
	}
	fields := strings.Fields(strings.Trim(seg, `"'“”.,;:!?`))
	if len(fields) == 0 {
		return "", false
	}
	label := fields[len(fields)-1]
	if len(fields) >= 2 {
		switch strings.ToLower(label) {
		case "in", "up", "out":
			label = fields[len(fields)-2] + " " + label
		}
	}
	ll := strings.ToLower(label)
	switch ll {
	case "", "kore", "koro", "title", "bolo", "button", "e", "te",
		"it", "there", "something", "anything":
		return "", false
	}
	if strings.Contains(ll, ".com") || len(label) > 192 {
		return "", false
	}
	if ll == "search" {
		return "Search", true
	}
	return label, true
}

// chainTypeIntent427 extends the typeVerb gate to the new
// verbs so an unextractable value never click-only synthesizes.
// "input" as a noun ("click the input button") is not intent.
func chainTypeIntent427(input string) bool {
	lower := strings.ToLower(input)
	if strings.Contains(lower, " likhe") ||
		strings.Contains(lower, " likho") ||
		strings.Contains(lower, " type kore") ||
		strings.Contains(lower, " search kore") {
		return true
	}
	for _, verb := range []string{"put", "input", "query"} {
		for _, loc := range regexp.MustCompile(`\b`+verb+`\b\s+(\S+)`).
			FindAllStringSubmatch(lower, -1) {
			switch loc[1] {
			case "box", "field", "button", "the":
				if verb == "input" {
					continue
				}
			}
			return true
		}
	}
	return false
}
