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
	// r528: verb-only pattern — the old rest-to-end capture
	// made FindAll see only the first occurrence, so a later
	// bare-value occurrence was invisible to extraction.
	chainPutInputVerb528 = regexp.MustCompile(`(?i)\b(put|input|query)\b\s+`)
	chainFind427         = regexp.MustCompile(`(?is)\b(?:find|look\s+up)\b\s+(.+)$`)
	chainBeforeField427  = regexp.MustCompile(`(?is)(.+?)\s+(?:in|into|to)\s+(?:the\s+)?(?:duckduckgo|google|youtube)?\s*(?:search\s+box|search\s+field)\b`)
	chainQuoted427       = regexp.MustCompile(`"([^"]+)"|'([^']+)'|“([^”]+)”`)
)

// sanitizeValue427 truncates field/site/auxiliary suffixes from a
// value capture ("orion agent in the DuckDuckGo search box" ->
// "orion agent") so the reject guards see the query itself.
func sanitizeValue427(v string) string {
	return strings.TrimSpace(chainValueSuffix427.ReplaceAllString(v, ""))
}

// startsAux427 reports whether a capture is only an auxiliary
// phrase ("kore title bolo" captured after an English verb in
// a Banglish sentence), never a value or label. r445
// clickaux445 (Atlas 33c1536d live FAIL 23,272 tok, value
// "orion agent" correct, click text "করো" garbage): the guard
// was romanized-only, so a Bengali auxiliary after click
// ("click করো") became the label leg and blocked every
// recovery path. Bengali auxiliaries are instruction in every
// phrasing family, exactly like their romanized forms; real
// labels (Search, Home, Sign in with Google) never start with
// one.
func startsAux427(s string) bool {
	fields := strings.Fields(strings.ToLower(s))
	if len(fields) == 0 {
		return true
	}
	// r518 (Vega 12696e6f residual 1): করবেন/কর/খোলো/বল are
	// the same auxiliary family; danda । is sentence
	// punctuation, so "করো।" is still the auxiliary.
	switch strings.Trim(fields[0], `"'“”.,;:!?।`) {
	case "kore", "koro", "korun", "dao", "bolo", "bolen", "bolun",
		// r556 (Vega 9a603c58 residual 4): khulo/দিন are
		// the same auxiliary family after click.
		"khulo",
		"করে", "করো", "করুন", "করতে", "করবেন", "কর",
		"দাও", "দিয়ে", "দিন",
		"বলো", "বলুন", "বলতে", "বল", "খুলো", "খুলুন", "খুলে",
		"খোলো", "লিখো", "লেখো", "লিখুন":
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
			// r531 (Vega 3178762b residual 6): field-e
			// clause separator, box-e precedent — "search
			// field e hello likhe" polluted to "field e hello".
			" search field e ", " search field-e ",
			" field e ", " field-e ",
			" khule ", " khulo ", " browser e ",
			" duckduckgo te ", " google e ", " youtube e ",
			", ", "; ", " kore ", " and then ", " then ",
		} {
			if j := strings.LastIndex(strings.ToLower(seg), sep); j >= 0 {
				seg = strings.TrimSpace(seg[j+len(sep):])
				changed = true
			}
			// r557 (Vega 9a603c58 residual 7): stacked
			// markers ("search box e field e hello likhe")
			// leave the second marker seg-initial, where
			// the leading-space separator never matches —
			// strip a seg-initial marker too.
			if marker := strings.TrimSpace(sep); marker != "" &&
				strings.HasPrefix(strings.ToLower(seg), marker+" ") {
				seg = strings.TrimSpace(seg[len(marker)+1:])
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
// nounRest441 reports a rest that is really the field/button
// noun phrase after a noun-used verb ("click the input
// button" -> rest "button", "click the input box" -> "box"):
// r441 Vega 73eaad20 item 1, innocent click-only turns must
// never synthesize a type leg typing "button".
func nounRest441(rest string) bool {
	fields := strings.Fields(strings.ToLower(rest))
	for i := range fields {
		fields[i] = strings.Trim(fields[i], `"'“”.,;:!?`)
	}
	if len(fields) > 0 && fields[0] == "the" {
		fields = fields[1:]
	}
	if len(fields) == 0 {
		return true
	}
	switch fields[0] {
	case "button", "box", "field",
		// r531 (Vega 3178762b residual 2): Bengali button/
		// box/field nouns are noun use too ("Type বাটনে").
		"বাটনে", "বাটন", "বক্সে", "বক্স", "ফিল্ডে", "ফিল্ড":
		return true
	}
	return false
}

// r542: bare reports whether the chosen rest is a bare-value
// occurrence (not determiner-led), so extractChainSynth409
// can order it against the Banglish rest (Vega c7a345e7
// mixextract528 residual 1).
func putInputRest427(input string) (string, bool, bool) {
	lower := strings.ToLower(input)
	// r528 (Vega 2ea8ddfe residual 3): in a mixed-intent turn
	// the first occurrence may be a determiner-led physical/
	// system object ("query my database, put orion agent...")
	// while a later occurrence carries the bare typed value.
	// Prefer the first bare-value occurrence; a lone
	// determiner-led occurrence keeps its existing behaviour.
	var first string
	firstBare := false
	for _, loc := range chainPutInputVerb528.FindAllStringSubmatchIndex(input, -1) {
		verb := strings.ToLower(input[loc[2]:loc[3]])
		rest := input[loc[1]:]
		if nounRest441(rest) {
			continue // noun use, not a type verb (r441)
		}
		if verb == "put" && !strings.Contains(lower, "search box") &&
			!strings.Contains(lower, "search field") &&
			!strings.Contains(lower, " box") {
			continue
		}
		fields := strings.Fields(strings.ToLower(rest))
		object, next := "", ""
		if len(fields) > 0 {
			object = fields[0]
		}
		if len(fields) > 1 {
			next = fields[1]
		}
		determiner, skip := chainObjectDeterminerNext543(verb, object, next)
		if first == "" {
			first = rest
			firstBare = !determiner && !skip
		}
		if !determiner && !skip &&
			chainClauseInitial528(input[:loc[0]]) {
			return rest, true, true
		}
	}
	if first != "" {
		return first, firstBare, true
	}
	if strings.Contains(lower, "search") ||
		strings.Contains(lower, "duckduckgo") ||
		strings.Contains(lower, "google") {
		if m := chainFind427.FindStringSubmatch(input); m != nil &&
			!nounRest441(m[1]) &&
			!strings.HasSuffix(strings.ToLower(
				strings.TrimSpace(m[1])), " button") {
			return m[1], true, true
		}
	}
	return "", false, false
}

// chainClauseInitial528 reports whether a put/input/query
// occurrence starts a clause (turn start, or after , ; . or
// and/then), so bare-value preference in putInputRest427
// never promotes a noun use buried mid-phrase ("query my
// database about put options") over the real first rest.
// r552 (Vega c7a345e7 mixextract528 residual 2): colon,
// please/also lead-ins and a trailing newline are clause
// breaks too; TrimSpace alone erased the newline.
func chainClauseInitial528(prefix string) bool {
	if strings.HasSuffix(strings.TrimRight(strings.ToLower(prefix), " \t"), "\n") {
		return true
	}
	prefix = strings.TrimSpace(strings.ToLower(prefix))
	if prefix == "" {
		return true
	}
	switch prefix[len(prefix)-1] {
	case ',', ';', '.', ':':
		return true
	}
	return strings.HasSuffix(prefix, " and") ||
		strings.HasSuffix(prefix, " then") ||
		strings.HasSuffix(prefix, " please") ||
		strings.HasSuffix(prefix, " also") ||
		prefix == "please" || prefix == "also"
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
// minus a trailing button/e/te, last one or two words. r445:
// the auxiliary after click may be Bengali script ("Search
// button e click করো", "সার্চ বাটনে click করো") — same recovery,
// বাটনে/বাটন suffix stripped like button e.
func banglishLabel427(input string) (string, bool) {
	lower := strings.ToLower(input)
	i := -1
	for _, verb := range []string{
		" click kore", " click koro", " click korun",
		" click করে", " click করো", " click করুন",
		// r518 (Vega 12696e6f residual 2): দাও/বলো after
		// click is the same instruction auxiliary; the real
		// label before the click must be recovered, not an
		// invented Search. r531 (Vega 3178762b residual 1):
		// the whole startsAux427 family (বলুন/করবেন/খোলো/
		// বল + romanized dao/bolo/bolun) is the same
		// auxiliary after click.
		" click দাও", " click বলো", " click বলুন",
		" click করবেন", " click কর", " click খোলো",
		" click খুলো", " click খুলুন", " click বল",
		" click dao", " click bolo", " click bolun",
		" click bolen",
		// r556 (Vega 9a603c58 residual 4): দিন/khulo too.
		" click দিন", " click khulo",
	} {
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
	// r518 (Vega 12696e6f residual 6): an explicit button
	// marker means the preceding word IS the label, even
	// when it is Box/Type/Field; the reject set below exists
	// for unmarked clause-reduction landings only.
	buttonMarked := false
	for _, suf := range []string{
		" button e", " botton e", " button", " e", " te",
		" বাটনে", " বাটন",
		// r556 (Vega 9a603c58 residual 1): field/box nouns
		// are markers too ("Type ফিল্ডে/বক্সে click করো").
		" ফিল্ডে", " ফিল্ড", " বক্সে", " বক্স",
	} {
		if strings.HasSuffix(strings.ToLower(seg), suf) {
			if suf != " e" && suf != " te" {
				buttonMarked = true
			}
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
	if startsAux427(label) {
		return "", false // r445: auxiliary is never the label
	}
	if buttonMarked {
		switch ll {
		case "box", "field", "type",
			// r556 (Vega 9a603c58 residual 2): টাইপ/সার্চ
			// before a marker is the literal label.
			"টাইপ", "সার্চ":
			return label, true // r518 residual 6
		}
	}
	switch ll {
	case "", "kore", "koro", "title", "bolo", "button", "e", "te",
		"it", "there", "something", "anything",
		// r445: last-token fallback on a clause with no real
		// preceding label lands on a conjunction, the field,
		// or the type verb ("...search box and click করো"
		// -> "and", "...likhe click করো" -> "likhe") — none
		// is a button label; reject so implied legs decide.
		"and", "then", "box", "field", "type", "click",
		"likhe", "likho", "lekho", "likhun",
		"আর", "এবং", "বক্সে", "বক্স", "ফিল্ডে", "ফিল্ড", "টাইপ", "ক্লিক",
		"লিখে", "লিখুন":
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
// r441 (Vega 73eaad20 item 2): find/look-up in search context
// and the value-before-field shape are type intent too —
// "find it on duckduckgo and click Search" and "something in
// the search box, click Search" must not click-only fire on
// an empty box.
func chainTypeIntent427(input string) bool {
	lower := strings.ToLower(input)
	for _, form := range []string{
		" likhe", " likho", " lekho", " likhun",
		" type kore", " type koro",
		" search kore", " search koro",
		" khuje", " khujo", " khujun",
	} {
		if strings.Contains(lower, form) {
			return true
		}
	}
	if _, ok := valueBeforeFieldRest427(input); ok {
		// Value-before-field shape with a value-like clause
		// (incl. pronoun placeholders the synth loop rejects);
		// "click Search in the search box" clause-rejects and
		// stays click-only innocent.
		return true
	}
	if (strings.Contains(lower, "search") ||
		strings.Contains(lower, "duckduckgo") ||
		strings.Contains(lower, "google") ||
		strings.Contains(lower, "youtube")) &&
		chainFind427.MatchString(input) {
		return true // find/look up in search context (r441)
	}
	return putInputQueryIntent441(input)
}

// putInputQueryIntent441 reports put/input/query used as a
// type verb, noun uses excluded ("click the input button").
// Shared by the gate (chainTypeIntent427) and the generic
// fallback intent (chainTypeIntent429) — the generic fallback
// must NOT inherit find/value-before-field intent, or its
// scaffolding strip invents values ("look up it" -> "up").
func putInputQueryIntent441(input string) bool {
	lower := strings.ToLower(input)
	for _, verb := range []string{"put", "input", "query"} {
		for _, loc := range regexp.MustCompile(`\b`+verb+`\b\s+(\S+)`).
			FindAllStringSubmatch(lower, -1) {
			switch strings.Trim(loc[1], `"'“”.,;:!?`) {
			case "box", "field", "button":
				continue // noun use (r441)
			case "the":
				if verb == "input" {
					continue
				}
			}
			return true
		}
	}
	return false
}

// chainArm441 arms pure put/input/query/likhe/find/value-
// before-field forms with no click/search/type word (r441,
// Vega 73eaad20 item 3): "put orion agent in the box, tell me
// the title" / "input orion agent, tell me the title" never
// armed, so extraction never ran and the chain never fired —
// the chain-not-done class of Atlas 8c61b5c3 lean FAIL (exact
// prompt UNVERIFIED). Context-gated so innocent non-browser
// put/input stays unarmed; noun uses are excluded by
// chainTypeIntent427. A false arm costs at most the r404
// refusal+escape on a plain navigate; synthesis still needs
// extracted legs and the approval card shows exactly what runs.
// r455 (Vega 1dc73f25 item 2): bare "box"/"title" are too weak
// alone ("put the book in the box", "query the database for
// the title", "put the title on the poster" armed) — context
// now needs a stronger browser signal: search/search-box/
// field/browser/site, or the title-report shape ("tell me
// the title" / "title bolo" / "page title").
// r508 (Vega 66695280 union444 item 2): the title-report shape
// alone is still too weak when the put/query/input object is
// definite-article-led — "put the book in the box, tell me the
// title" / "query the database, tell me the title" armed and
// extraction invented the physical/system object as the type
// value. Weak context (title-report/bolo only, no search/
// field/browser/site signal) no longer arms that class;
// bare-value real forms ("put orion agent in the box, tell me
// the title") and strong-context forms still arm.
// r514 (Vega 1a5710ab residuals 1-3): the r508 veto was
// definite-article-only and turn-global, and strong context
// was raw substring. Non-definite determiner/possessive-led
// and quoted objects ("put this/my/a book...", `put "the
// book"...`) still armed on weak context; "research" (contains
// search) and "field trip" manufactured strong context for
// innocents; and one definite object vetoed a real bare-value
// form in the same turn ("put orion agent in the box, query
// the database, tell me the title" under-armed). Now object
// classification is per occurrence (weak context arms iff a
// bare-value occurrence or a non-put/query/input intent such
// as likhe exists) and latin strong words are word-boundary
// matched, with field-trip excluded (chainForceVerb416
// precedent). Extraction and secret guards untouched —
// extraction alone still returns the object, safe only behind
// this armed gate.
var (
	chainStrongWord514 = regexp.MustCompile(`\b(?:search(?:ing|ed|es)?|browsers?|duckduckgo|google|youtube)\b`)
	chainField514      = regexp.MustCompile(`\bfields?\b`)
	chainObject514     = regexp.MustCompile(`\b(put|query|input)\s+(\S+)(?:\s+(\S+))?`)
)

// chainFieldStrong514 reports a field/fields mention that is
// an input field, not a field trip. r525 (Vega 2ea8ddfe
// residual 2): sentence punctuation after trip(s) ("field
// trip." / "field trips," / "field-trip.") escaped the old
// prefix match; compare the first following word stripped of
// punctuation instead. r544 (Vega cc9eb7ab chaindet525
// residual 2): separators beyond space/hyphen escaped too —
// tab/LF/CR left an empty/glued word, en/em dash stayed glued
// to trip, possessive "trip's" != "trip". Strip whitespace +
// dash-class separators, split on any whitespace, and drop a
// possessive suffix before comparing. Comma/colon/semicolon
// are not separators: a real "field, ..." stays strong.
func chainFieldStrong514(lower string) bool {
	for _, loc := range chainField514.FindAllStringIndex(lower, -1) {
		rest := strings.TrimLeft(lower[loc[1]:], " \t\r\n-–—")
		word := rest
		if i := strings.IndexAny(word, " \t\r\n"); i >= 0 {
			word = word[:i]
		}
		word = strings.Trim(word, `.,;:!?()[]"'’`)
		word = strings.TrimSuffix(word, "'s")
		word = strings.TrimSuffix(word, "’s")
		if word == "trip" || word == "trips" {
			continue // field trip(s): location, not a field
		}
		return true
	}
	return false
}

// chainObjects514 classifies each put/query/input occurrence
// by its object: determiner/possessive-led (optional opening
// quote, hyphenated determiner included) is a physical/system
// object, anything else is a bare typed value. Noun uses
// ("click the input button", "input the ...") are skipped,
// mirroring putInputQueryIntent441.
func chainObjects514(lower string) (bare, determiner bool) {
	for _, m := range chainObject514.FindAllStringSubmatch(lower, -1) {
		det, skip := chainObjectDeterminerNext543(m[1], m[2], m[3])
		switch {
		case skip:
		case det:
			determiner = true
		default:
			bare = true
		}
	}
	return bare, determiner
}

// chainObjectDeterminerNext543 is chainObjectDeterminer514
// with the following token: r543 (Vega cc9eb7ab chaindet525
// residual 3) a sole quantifier is the typed value itself
// ("put one/all/each in the box", "input one, tell me..."),
// not a determiner-led physical object — r525 classified the
// first token alone and under-armed it. Quantifier+noun
// ("put one book...", "query all databases...") stays
// determiner-led; a quantifier-led multi-word value is
// indistinguishable from that innocent and stays unarmed.
func chainObjectDeterminerNext543(verb, rawToken, rawNext string) (determiner, skip bool) {
	token := strings.Trim(rawToken, `"'“”‘’.,;:!?()[]`)
	head := token
	if i := strings.Index(head, "-"); i >= 0 {
		head = head[:i]
	}
	switch head {
	case "each", "every", "all", "another", "one", "two",
		"no", "both", "either", "neither",
		// r545 (Vega cc9eb7ab chaindet525 residual 1): the
		// next quantifier/ordinal ring gets the same sole-
		// value exception ("put three/many/first in the
		// box" is the typed value, not a physical object).
		"three", "four", "five", "six", "seven", "eight",
		"nine", "ten", "eleven", "twelve",
		"several", "many", "few", "most", "various",
		"certain", "other", "whole", "enough",
		"first", "second", "next", "last":
		next := strings.Trim(rawNext, `"'“”‘’.,;:!?()[]`)
		switch {
		case strings.HasSuffix(rawToken, ","),
			strings.HasSuffix(rawToken, ";"):
			return false, false // clause end: sole value
		}
		switch next {
		case "", "in", "into", "on", "at", "inside",
			"and", "then", "tell", "title", "bolo":
			return false, false // field prep / report: sole value
		}
	}
	return chainObjectDeterminer514(verb, rawToken)
}

// chainObjectDeterminer514 classifies one put/query/input
// object token (lowercase): skip = noun use, determiner =
// determiner/possessive/quantifier-led physical/system
// object, neither = bare typed value. Shared by arming
// (chainObjects514) and extraction preference (r528
// putInputRest427) so both layers agree per occurrence.
func chainObjectDeterminer514(verb, rawToken string) (determiner, skip bool) {
	token := strings.Trim(rawToken, `"'“”‘’.,;:!?()[]`)
	switch token {
	case "box", "field", "button":
		return false, true // noun use (r441)
	case "the":
		if verb == "input" {
			return false, true
		}
	}
	head := token
	if i := strings.Index(head, "-"); i >= 0 {
		head = head[:i]
	}
	switch head {
	case "the", "this", "that", "these", "those", "a", "an",
		"my", "your", "his", "her", "its", "our", "their",
		"some", "any",
		// r525 (Vega 2ea8ddfe residual 1): quantifier-led
		// objects are physical/system objects too.
		"each", "every", "all", "another", "one", "two",
		"no", "both", "either", "neither",
		// r545 (Vega cc9eb7ab chaindet525 residual 1): the
		// next ring — number words, quantifiers and
		// ordinals ("three books", "many databases",
		// "first book") — is determiner-led too; a sole
		// token stays the typed value via the r543 check
		// in chainObjectDeterminerNext543 above.
		"three", "four", "five", "six", "seven", "eight",
		"nine", "ten", "eleven", "twelve",
		"several", "many", "few", "most", "various",
		"certain", "other", "whole", "enough",
		"first", "second", "next", "last":
		return true, false
	}
	// Possessive check on the raw token: the trim above
	// strips a trailing apostrophe, which would hide plural
	// possessives (teachers').
	raw := strings.Trim(rawToken, `"“”.,;:!?()[]`)
	if strings.HasSuffix(raw, "'s") ||
		strings.HasSuffix(raw, "’s") ||
		strings.HasSuffix(raw, "s'") ||
		strings.HasSuffix(raw, "s’") {
		return true, false // possessive-led object (incl. plural)
	}
	return false, false
}

func chainArm441(input string) bool {
	lower := strings.ToLower(input)
	strong := browserIntent379(input)
	if !strong {
		// r462 (Vega a83edd3e item 4): bare website/webpage
		// dropped — a location noun, not a browser-task
		// signal; it armed innocents ("query the database
		// on the website") and helped no real extraction.
		// r514: latin words word-boundary matched so
		// research/battlefield/fieldwork stay innocent;
		// .com (site suffix) and সার্চ (no ASCII boundary)
		// stay substring.
		strong = chainStrongWord514.MatchString(lower) ||
			chainFieldStrong514(lower) ||
			strings.Contains(lower, ".com") ||
			strings.Contains(input, "সার্চ")
	}
	if strong {
		return chainTypeIntent427(input)
	}
	weak := false
	for _, w := range []string{
		"tell me the title", "title bolo", "page title",
		"bolo", "টাইটেল",
	} {
		if strings.Contains(lower, w) ||
			strings.Contains(input, w) {
			weak = true
			break
		}
	}
	if !weak {
		return false
	}
	if bare, determiner := chainObjects514(lower); determiner && !bare {
		// Every put/query/input object is determiner-led:
		// innocent unless a separate likhe-family intent
		// carries the turn (find/value-before-field need
		// strong context, handled above).
		for _, form := range []string{
			" likhe", " likho", " lekho", " likhun",
			" type kore", " type koro",
			" search kore", " search koro",
			" khuje", " khujo", " khujun",
		} {
			if strings.Contains(lower, form) {
				return chainTypeIntent427(input)
			}
		}
		return false
	}
	return chainTypeIntent427(input)
}
