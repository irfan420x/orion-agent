package core

// r429 lane A chaindet429: Atlas 83a2f34c live fail — chaindet427
// promoted main 183d731e + deployed, plain navigate refused only,
// ceiling 29172, type/click/title NOT done. Refusal proves
// armed+plain-url (checkChainForce404/plainNavigateKey400b), and
// synthesizeChain409 converts exactly that shape iff extraction
// is non-empty, so extractChainSynth409 returned empty again
// (exact prompt UNVERIFIED). Rounds 409/412/416/423/427 each
// added verb/phrasing lists and the live phrasing still fell
// outside them — verb-list extraction is whack-a-mole.
//
// Class fix: a phrasing-independent LAST-RESORT extraction,
// tried only after every existing rest fails. In search context
// with type/search intent, strip scaffolding tokens (open /
// browser / site / domain / search-box / type / click / title /
// tell + Banglish and Bengali equivalents, URLs, budget numbers)
// from the owner's own input; the leftover 1-8 tokens are the
// value, with the implied Search leg. Garbage-leg guards ride
// along: a candidate starting with a conjunction/report clause
// ("and tell me the title", captured after a label "Search") is
// rejected so the generic rest can win, trailing Banglish/
// Bengali auxiliaries ("orion agent দিয়ে") are trimmed, and a
// clause-sized click label (contains a domain/scaffolding) is
// reduced to its last token ("... Search" -> "Search").
//
// Innocent paths preserved: click-only turns (no type/search
// intent) never invent a value; a value-less type instruction
// leaves no leftover and still falls back to refusal+escape;
// the r423 secret guard runs before extraction and the leg
// recheck after, so a typed password never synthesizes; legs
// come from owner input only and the approval card shows
// exactly what runs.

import (
	"regexp"
	"strings"
)

// Scaffolding tokens that are instruction, never query content,
// in the three phrasing families seen live (English, Banglish,
// Bengali script). "agent" is deliberately absent: it is query
// content in the acceptance task.
var chainScaffold429 = map[string]bool{
	// English instruction / filler.
	"open": true, "opening": true, "opened": true, "go": true,
	"going": true, "goto": true, "navigate": true, "navigating": true,
	"visit": true, "visiting": true, "browser": true, "firefox": true,
	"chromium": true, "website": true, "site": true, "web": true,
	"page": true, "homepage": true, "home": true, "results": true,
	"result": true, "title": true, "heading": true, "tell": true,
	"report": true, "read": true, "show": true, "see": true,
	"check": true, "what": true, "is": true, "are": true,
	"the": true, "a": true, "an": true, "and": true, "or": true,
	"to": true, "of": true, "in": true, "into": true, "on": true,
	"at": true, "for": true, "with": true, "using": true,
	"use": true, "used": true, "back": true, "me": true,
	"my": true, "i": true, "you": true, "your": true, "we": true,
	"want": true, "wanted": true, "need": true, "please": true,
	"just": true, "now": true, "first": true, "then": true,
	"after": true, "that": true, "this": true, "it": true,
	"do": true, "does": true, "done": true, "finish": true,
	"complete": true, "task": true, "turn": true, "step": true,
	"steps": true, "tool": true, "tools": true, "one": true,
	"single": true, "call": true, "only": true, "keep": true,
	"under": true, "below": true, "within": true, "maximum": true,
	"max": true, "limit": true, "ceiling": true, "budget": true,
	"tokens": true, "token": true, "lean": true, "cheap": true,
	"fast": true, "quickly": true,
	// Type / click / search instruction.
	"type": true, "typing": true, "typed": true, "enter": true,
	"entering": true, "write": true, "writing": true, "written": true,
	"fill": true, "put": true, "input": true, "query": true,
	"search": true, "searching": true, "click": true, "clicking": true,
	"press": true, "pressing": true, "hit": true, "tap": true,
	"submit": true, "button": true, "link": true, "box": true,
	"field": true, "look": true, "looking": true, "find": true,
	"finding": true, "duckduckgo": true, "google": true,
	"youtube": true, "bing": true,
	// Banglish (romanized Bengali) instruction / filler.
	"e": true, "te": true, "ta": true, "tar": true, "ar": true,
	"ebong": true, "khule": true, "khulo": true, "khula": true,
	"kore": true, "koro": true, "korun": true, "kor": true,
	"dao": true, "diye": true, "dia": true, "bolo": true,
	"bolen": true, "bolun": true, "bolte": true, "likhe": true,
	"likho": true, "lekho": true, "likhun": true, "likha": true,
	"likhte": true, "giye": true, "jeye": true, "ami": true,
	"tumi": true, "apni": true, "amar": true, "tomar": true,
	"dekho": true, "dekha": true, "janao": true, "janaw": true,
	"hobe": true, "chai": true, "chao": true, "korte": true,
	"khuje": true, "khujo": true, "khujun": true, "khoj": true,
	"boxe": true,
	// Bengali script instruction / filler.
	"ব্রাউজারে": true, "ব্রাউজার": true, "খুলে": true, "খুলুন": true,
	"খুলো": true, "করে": true, "করো": true, "করুন": true,
	"করতে": true, "দিয়ে": true, "দাও": true, "বলো": true,
	"বলুন": true, "বলতে": true, "লিখে": true, "লিখুন": true,
	"লেখো": true, "লিখতে": true, "টাইপ": true, "ক্লিক": true,
	"সার্চ": true, "বক্সে": true, "বক্স": true, "বাটনে": true,
	"বাটন": true, "টাইটেল": true, "পেজ": true, "গিয়ে": true,
	"যেয়ে": true, "খুঁজে": true, "খুঁজুন": true, "খোঁজ": true,
	"এ": true, "তে": true, "টা": true, "আর": true, "এবং": true,
	"আমি": true, "তুমি": true, "আপনি": true, "আমার": true,
	"দেখো": true, "জানাও": true, "হবে": true, "চাই": true,
	"ডাকডাকগো": true, "গুগল": true, "ইউটিউব": true,
	"ওয়েবসাইট": true, "হোমপেজ": true, "রেজাল্ট": true,
	// r440: noun-সার্চ read-only residue (Vega f5f50f5f) must
	// not become a generic-fallback value.
	"রেজাল্টের": true, "ফলাফলের": true, "পড়ো": true,
	"পড়ুন": true, "পড়ে": true,
	"ফলাফল": true, "শিরোনাম": true, "কি": true, "কী": true,
}

var chainGenericIntent429 = regexp.MustCompile(`(?i)\b(?:type|typing|typed|enter|entering|write|writing|fill|likhe|likho|lekho|likhun|search\s+for|searching|search\s+kore|search\s+diye|look\s+for|looking\s+for)\b`)

// chainTypeIntent429 reports type/search intent for the generic
// fallback and the click-only gate: a turn that wants typing
// must never click-only synthesize with an empty box.
// r441: put/input/query go through the noun-guarded
// putInputQueryIntent441 — "click the input button" is
// click-only innocent, its label leg must survive (Vega
// 73eaad20 item 1). Find/value-before-field gate intent lives
// in chainTypeIntent427, ORed at the synth gate; it must not
// widen this generic-fallback intent ("look up it" -> "up").
func chainTypeIntent429(input string) bool {
	// r518 (Vega 12696e6f residuals 5+6): noun uses are not
	// type intent — "Type button e click করো" (Type is the
	// button name) and "click সার্চ" / "সার্চ বাটনে" (সার্চ
	// is the click label object) must stay click-only, or
	// this gate kills the recovered label leg.
	intentInput := chainTypeNoun518.ReplaceAllString(input, " ")
	if chainGenericIntent429.MatchString(intentInput) ||
		putInputQueryIntent441(input) {
		return true
	}
	lower := strings.ToLower(input)
	if strings.Contains(lower, "search box for") ||
		strings.Contains(lower, "search field for") {
		return true
	}
	search518 := input
	for _, noun := range []string{
		"click সার্চ", "ক্লিক সার্চ", "সার্চ বাটনে", "সার্চ বাটন",
		// r531 (Vega 3178762b residual 5): press সার্চ and
		// click/press/ক্লিক টাইপ are the same literal-label
		// noun use; টাইপ বাটনে likewise.
		"press সার্চ", "click টাইপ", "press টাইপ",
		"ক্লিক টাইপ", "টাইপ বাটনে", "টাইপ বাটন",
	} {
		search518 = strings.ReplaceAll(search518, noun, " ")
	}
	return strings.Contains(search518, "টাইপ") ||
		strings.Contains(input, "লিখ") ||
		strings.Contains(input, "খুঁজ") ||
		strings.Contains(search518, "সার্চ")
}

// r531 (Vega 3178762b residuals 2+6): enter-class value
// verbs and Bengali button/box/field nouns are noun use
// too ("enter button e click করো", "Type বাটনে click
// করো"). No trailing \b: RE2 \b is ASCII-only and never
// fires after a Bengali noun.
var chainTypeNoun518 = regexp.MustCompile(`(?i)\b(?:type|typing|fill|enter|entering|write|writing)\s+(?:button|box|field|বাটনে|বাটন|বক্সে|বক্স|ফিল্ডে|ফিল্ড)(?:\s|$|[,.;:!?।])`)

func chainSearchContext429(input string) bool {
	lower := strings.ToLower(input)
	// r518 (Vega 12696e6f residual 5): bare সার্চ is the
	// verb/label itself, not context evidence — it made
	// "click সার্চ" on example.com convert to Search and let
	// the generic fallback invent a value ("open example").
	// সার্চ বক্স/ফিল্ড (search box/field) is real context.
	return strings.Contains(lower, "duckduckgo") ||
		strings.Contains(lower, "google") ||
		strings.Contains(lower, "youtube") ||
		strings.Contains(lower, "search box") ||
		strings.Contains(lower, "search field") ||
		strings.Contains(input, "সার্চ বক্স") ||
		strings.Contains(input, "সার্চ ফিল্ড") ||
		strings.Contains(input, "ডাকডাকগো") ||
		strings.Contains(input, "গুগল")
}

// genericSearchValue429 is the last-resort value source: strip
// scaffolding from the owner input, leftover is the query.
// Gated on search context + type/search intent; more than 8
// leftover tokens is too ambiguous to type blind.
func genericSearchValue429(input string) (string, bool) {
	if !chainSearchContext429(input) || !chainTypeIntent429(input) {
		return "", false
	}
	var keep []string
	for _, tok := range strings.Fields(strings.ReplaceAll(input, "-", " ")) {
		tok = strings.Trim(tok, `"'“”.,;:!?()[]{}<>`)
		if tok == "" {
			continue
		}
		lower := strings.ToLower(tok)
		if chainScaffold429[lower] {
			continue
		}
		if strings.Contains(lower, "://") ||
			strings.HasPrefix(lower, "www.") ||
			strings.Contains(lower, ".com") ||
			strings.Contains(lower, ".org") ||
			strings.Contains(lower, ".net") ||
			strings.Contains(lower, ".io") ||
			strings.Contains(lower, ".bd") {
			continue // URL / domain, never query content here
		}
		if isBudgetNumber429(lower) {
			continue
		}
		keep = append(keep, tok)
	}
	if len(keep) == 0 || len(keep) > 8 {
		return "", false
	}
	return strings.Join(keep, " "), true
}

// isBudgetNumber429 drops token-budget figures ("25000",
// "25,000", "25k") that ride along in lean-turn instructions.
func isBudgetNumber429(tok string) bool {
	s := strings.TrimSuffix(tok, "k")
	s = strings.ReplaceAll(s, ",", "")
	if len(s) < 4 && !strings.HasSuffix(tok, "k") {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return len(s) > 0
}

// trimAux429 drops trailing Banglish/Bengali auxiliaries from
// an extracted candidate ("orion agent দিয়ে" -> "orion agent").
// Leading conjunctions are NOT trimmed: "and click Search" must
// stay rejected by startsReport429, never become a value.
func trimAux429(v string) string {
	fields := strings.Fields(v)
	for len(fields) > 0 {
		switch strings.ToLower(fields[len(fields)-1]) {
		case "diye", "dia", "dao", "kore", "koro", "bolo",
			"দিয়ে", "দাও", "করে", "করো", "বলো":
			fields = fields[:len(fields)-1]
			continue
		}
		break
	}
	return strings.Join(fields, " ")
}

// startsReport429 reports a candidate that is really the
// report clause captured after a click label ("Search and tell
// me the title" -> value "and tell me the title"), never a query.
func startsReport429(v string) bool {
	lower := strings.ToLower(strings.TrimSpace(v))
	return strings.HasPrefix(lower, "and ") ||
		strings.HasPrefix(lower, "then ") ||
		strings.HasPrefix(lower, "tell me") ||
		strings.HasPrefix(lower, "report back")
}

// sanitizeLabel429 reduces a clause-sized label capture (the
// whole instruction prefix before ক্লিক/click) to its last
// token, the button word. r441 (Vega 9637f1e6): only a
// domain/URL capture, or a clearly clause-sized one (>5
// tokens, scaffolding-majority), reduces — multiword button
// labels ("Sign in with Google", "Log in to your account")
// pass through untouched even though they contain scaffolding
// words (in/with/to/your).
func sanitizeLabel429(l string) string {
	fields := strings.Fields(l)
	if len(fields) == 0 {
		return l
	}
	// r516 (Vega 1a5710ab residual 4): trailing politeness is
	// instruction, never the button word — strip please/now
	// before the clause decision so "Log in to your account
	// please now" keeps its label instead of reducing to
	// "now". A sole-token label is never emptied.
	// r524 (Vega 52486ebd residuals 1+4): "now" is part of a
	// short CTA label ("Buy now", "Apply now please"), so it
	// strips only when instruction-shaped — preceded by
	// please, or on a clause-sized capture (>5 tokens) where
	// clause reduction would otherwise land on it. A capture
	// of nothing but politeness ("please now") is no label.
	norm524 := func(f string) string {
		return strings.ToLower(strings.Trim(f, `"'“”.,;:!?`))
	}
	if len(fields) > 1 {
		allPolite, anyPlease := true, false
		for _, f := range fields {
			switch norm524(f) {
			case "please":
				anyPlease = true
			case "now":
			default:
				allPolite = false
			}
			if !allPolite {
				break
			}
		}
		if allPolite {
			// r555 (Vega dac34031 residual 4): all-now with
			// no please is a repeated CTA word, collapse
			// to one Now; please+now stays no label.
			if !anyPlease {
				return strings.Trim(fields[0], `"'“”.,;:!?`)
			}
			return ""
		}
	}
	for len(fields) > 1 {
		switch norm524(fields[len(fields)-1]) {
		case "please":
			fields = fields[:len(fields)-1]
			continue
		case "now":
			// r536 (Vega 993486f8 residual 5): repeated
			// trailing now is instruction duplication,
			// collapse to the single CTA now.
			if norm524(fields[len(fields)-2]) == "please" ||
				norm524(fields[len(fields)-2]) == "now" ||
				len(fields) > 5 {
				fields = fields[:len(fields)-1]
				continue
			}
		}
		break
	}
	// r555 (Vega dac34031 residual 5): stripping a trailing
	// now/please can leave punctuation residue on the new
	// last token ("Shop now, now" -> "Shop now,").
	fields[len(fields)-1] = strings.TrimRight(
		fields[len(fields)-1], ",;:")
	l = strings.Join(fields, " ")
	if strings.Contains(l, ".com") || strings.Contains(l, "://") {
		return strings.Trim(fields[len(fields)-1], `"'“”.,;:!?`)
	}
	if len(fields) <= 5 {
		return l
	}
	scaffold := 0
	for _, f := range fields {
		if chainScaffold429[strings.ToLower(
			strings.Trim(f, `"'“”.,;:!?`))] {
			scaffold++
		}
	}
	if scaffold*2 <= len(fields) {
		return l // real multiword label, not a clause
	}
	return strings.Trim(fields[len(fields)-1], `"'“”.,;:!?`)
}

// cutLabelTo516 cuts a purpose clause at " to " ("Search to
// see the results" -> "Search", "Continue to checkout" ->
// "Continue") but keeps a real multiword label whose head is
// an auth phrasal and whose remainder is a determiner-headed
// noun phrase ("Log in to your account" stays whole). r516,
// Vega 1a5710ab residual 4.
// r524 (Vega 52486ebd residuals 2+3): the keep is narrowed to
// possessive/demonstrative + account-class noun, or a
// proper-noun remainder ("Log in to Facebook"); the/a/an
// remainders ("Sign up to the newsletter") cut to the auth
// head, out/off heads join the auth set, and a later purpose
// " to " cuts even after a keep ("...your account to
// continue" -> "...your account").
// r536 (Vega 993486f8 residuals 1-4): plural account nouns,
// lowercase service targets ("facebook"), possessive + any
// noun ("our newsletter") and the + account-class noun keep;
// the keep is BOUNDED to the noun phrase, trailing words drop
// ("my account settings" -> "my account").
func cutLabelTo516(l string) string {
	fields := strings.Fields(l)
	for i, f := range fields {
		if !strings.EqualFold(f, "to") || i == 0 || i == len(fields)-1 {
			continue
		}
		head := strings.ToLower(strings.Join(fields[:i], " "))
		switch head {
		case "log in", "sign in", "sign up", "log on", "sign on",
			"log out", "sign out", "log off", "sign off":
			if n := keepAuthRemainder536(fields[i+1:]); n > 0 {
				end := i + 1 + n
				for j := i + 1; j < end && j < len(fields); j++ {
					if strings.EqualFold(fields[j], "to") &&
						j < len(fields)-1 {
						end = j
						break
					}
				}
				if end > len(fields) {
					end = len(fields)
				}
				return strings.Join(fields[:end], " ")
			}
		}
		return strings.Join(fields[:i], " ")
	}
	return l
}

func accountClass536(tok string) bool {
	switch strings.ToLower(strings.Trim(tok, `"'“”.,;:!?`)) {
	case "account", "accounts", "profile", "profiles",
		"dashboard", "dashboards", "workspace", "workspaces":
		return true
	}
	return false
}

// keepAuthRemainder536 returns how many remainder tokens are
// label text (0 = purpose clause, cut): possessive/
// demonstrative + noun ("your accounts", "our newsletter",
// optionally + account-class noun "your facebook account"),
// the + account-class noun, or a service/target token in any
// case ("Facebook", "facebook", optionally + account-class
// noun). Purpose-verb heads ("to continue/view/see") and
// the/a/an + non-account noun ("the newsletter", r524) cut.
func keepAuthRemainder536(rest []string) int {
	if len(rest) == 0 {
		return 0
	}
	norm := func(s string) string {
		return strings.ToLower(strings.Trim(s, `"'“”.,;:!?`))
	}
	switch norm(rest[0]) {
	case "your", "my", "our", "this", "that":
		// r555 (Vega dac34031 residual 3): possessive +
		// purpose verb is a clause, not a noun phrase
		// ("our continue reading", "your continue").
		if len(rest) < 2 || norm(rest[1]) == "to" ||
			purposeHead555(norm(rest[1])) {
			return 0
		}
		if len(rest) >= 3 && accountClass536(rest[2]) {
			return 3
		}
		return 2
	case "the":
		if len(rest) >= 2 && accountClass536(rest[1]) {
			return 2
		}
		return 0
	case "a", "an", "it":
		return 0
	}
	// Purpose verbs are clauses, never the target name.
	if purposeHead555(norm(rest[0])) {
		return 0
	}
	if len(rest) >= 2 && accountClass536(rest[1]) {
		return 2
	}
	// r555 (Vega dac34031 residual 2): two-word service
	// names keep both tokens ("google drive").
	if len(rest) >= 2 && twoWordService555(norm(rest[0]), norm(rest[1])) {
		if len(rest) >= 3 && accountClass536(rest[2]) {
			return 3
		}
		return 2
	}
	return 1
}

// purposeHead555 reports a purpose-clause head token: base
// purpose verbs plus gerund and adverb forms (r555, Vega
// dac34031 residual 1 — "to managing/viewing/securely ..."
// kept truncated before). Explicit lists, never an -ing/-ly
// suffix rule, so service names (Grammarly) stay labels.
func purposeHead555(tok string) bool {
	switch tok {
	case "continue", "see", "view", "access", "manage",
		"check", "get", "start", "begin", "finish",
		"complete", "read", "watch", "use", "update",
		"change", "edit", "buy", "shop", "join",
		"register", "open", "visit", "go", "proceed",
		"continuing", "seeing", "viewing", "accessing",
		"managing", "checking", "getting", "starting",
		"beginning", "finishing", "completing", "reading",
		"watching", "using", "updating", "changing",
		"editing", "buying", "shopping", "joining",
		"registering", "opening", "visiting", "going",
		"proceeding",
		"securely", "quickly", "easily", "safely",
		"instantly", "automatically", "directly":
		return true
	}
	return false
}

func twoWordService555(first, second string) bool {
	switch first {
	case "google", "microsoft", "apple", "amazon":
	default:
		return false
	}
	switch second {
	case "drive", "docs", "sheets", "slides", "maps",
		"mail", "photos", "calendar", "meet", "cloud",
		"music", "tv", "prime", "one", "teams", "outlook":
		return true
	}
	return false
}
