package core

// r663 Lane A weather663 (Atlas d1677f47: owner TG weather turn
// 54,375 tokens, 9 steps, tools=8, tool_bytes=30,582 max 19,820,
// outcome=error, hard budget stop; web_search repeats deduped at
// steps 2/6, provider fell back mid-turn). Claim b72fda99.
//
// Root cause: no deterministic weather intent. Weather is a known
// simple task, but the free model was left to wander web_search
// repeatedly and was re-prompted after every evidence result, so
// each step re-sent the prompt floor plus fat tool results until
// the ceiling killed the turn with no answer.
//
// Fix, mediaplay580/mediafinal623 pattern, pure core
// (strings/regexp only, Windows-ready, no OS layer):
//   - weatherIntent663: EN/BN/Banglish weather/rain asks, rain
//     focus; news/price/song/download/browser asks never arm.
//   - Location extracted from the ask; default Kaki Bukit,
//     Singapore only when no place is named (Atlas default).
//   - Pre-reveal web_search+web_fetch + ONE lean steer naming the
//     exact single call (web_search count=3, or web_fetch of a
//     URL the owner gave). The first tool call of the turn is
//     rewritten to that exact call whatever detour the model
//     picked; every other call in the batch is stubbed, so a
//     repeat search cannot execute.
//   - Deterministic Bengali final from the single evidence result
//     at the next step boundary BEFORE any provider call
//     (mediafinal623 pattern): the model is never re-asked after
//     evidence, so a provider error after evidence cannot lose
//     the answer. Failed/denied/empty evidence gets an honest
//     Bengali final, no retry loop. Total <=3 calls: provider
//     step 1 + one tool + deterministic final.
//   - A text-only answer (model answering weather from memory)
//     is reminded once to make the evidence call; a second one
//     gets the honest deterministic final instead.
// Non-weather turns are byte-identical: no reveal, no steer, no
// state, no rewrite, no stub.

import (
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/irfan/orion/internal/permissions"
)

var (
	weatherStrong663 = regexp.MustCompile(`\b(?:weather|forecast|temperature|abhawa|abohawa|tapmatra)\b`)
	weatherRain663   = regexp.MustCompile(`\b(?:rain|raining|rainfall|thunderstorm|brishti|bristi|bojropat)\b`)
	weatherURL663    = regexp.MustCompile(`https?://[^\s"'<>]+`)
	weatherIn663     = regexp.MustCompile(`(?i)\b(?:weather|rain|forecast|temperature)\s+(?:in|at|for)\s+([a-z][a-z' -]{1,40})`)
	// r671: a bare percent token; weatherRainPct671 decides
	// whether it is explicitly rain-tied (humidity is not).
	// r679 (Vega ff523312 FIX2): full-number capture incl.
	// sign/decimal/BN digits — \d{1,3} truncated 1000% to 000%,
	// 60.5% to 5%, -20% to 20%.
	weatherPct671 = regexp.MustCompile(`([-+]?[0-9০-৯]+(?:\.[0-9০-৯]+)?)\s*%`)
	// r671 FIX2: negation / how-to / mention / idiom / domain
	// asks keep the model path. "how is the weather" has no
	// how-to/does, so real asks still arm.
	// r679 (Vega ff523312 FIX4): no/never-tell/no-thanks,
	// how-can/why/explain/meaning/under-the-weather and
	// temperature-of-<domain> variants added.
	weatherFalseArm671 = regexp.MustCompile(`\b(?:don't|dont|do not|never mind|never (?:tell|check|show|give|send)|no need|no thanks|please,? no (?:weather|forecast|rain)|no (?:weather|forecast|rain),? please|no (?:weather|forecast|rain) (?:please|updates|news)|not interested|stop telling|how to|how does|how do|how can (?:i|we|you) (?:check|know|see|find)|why (?:is )?(?:the )?weather|explain (?:the )?(?:weather|forecast|forecasting)|what does .{0,30} mean|meaning|define|under the weather|weather the storm|rain check|(?:cpu|gpu|room|indoor|phone|laptop|sales|stock|revenue|market|business|engine|body|water|oven|fridge) (?:temperature|forecast)|temperature (?:in|of) (?:my |the )?(?:room|cpu|gpu|engine|body|water|oven|phone|laptop))\b`)
	// r671: innocent words word-boundaried — gan in organize /
	// play in display no longer false-block a real ask.
	weatherInnocent671 = regexp.MustCompile(`\b(?:news|headline|price|cost|song|gan|music|play|download|install|browser|firefox|chromium|website|cancel|subscription|movie|cinema)\b`)
)

// weatherIntent663 reports whether input is a simple weather/rain
// ask. Narrow on purpose: a false positive costs one lean search
// plus a deterministic final; a false negative keeps today's
// search-first path. News/price/song/download/browser asks keep
// today's path even when a weather word rides along (innocents
// pinned in weather663_test.go).
//
// weatherTomorrow666: explicit tomorrow only; bare BN কাল is
// ambiguous (also yesterday) so only আগামীকাল counts.
func weatherTomorrow666(input string) bool {
	s := strings.ToLower(input)
	// r679 (Vega ff523312 FIX7): কালকে counts like latin kalke.
	return containsAny379(s, "tomorrow", "আগামীকাল", "কালকে", "agami kal", "kalke") ||
		regexp.MustCompile(`\bkal\b`).MatchString(s) && containsAny379(s, "hobe", "hbe", "will")
}

// weatherDay679 returns the query day phrase + Bengali label for
// future asks beyond tomorrow (Vega ff523312 FIX7): parshu/পরশু
// and next week/agami soptaho armed as "today" before. "" day
// means today/tomorrow handling as before.
// r876 wxweekday876: named weekdays (EN/BN/Banglish) are
// their own day class — before, "friday te brishti hobe?"
// armed as today (API daily index 0, query "today", Friday
// evidence quoted as today's). No single daily index is a
// weekday without date math, so like weekend (r864) a
// weekday ask takes the lean search lane; the weekday rides
// the query, the Bengali label and the evidence day class.
var weatherWeekday876 = []struct {
	en, label string
	aliases   []string
}{
	{"monday", "সোমবারে ", []string{"সোমবার", "sombar", "shombar"}},
	{"tuesday", "মঙ্গলবারে ", []string{"মঙ্গলবার", "mongolbar"}},
	{"wednesday", "বুধবারে ", []string{"বুধবার", "budhbar"}},
	{"thursday", "বৃহস্পতিবারে ", []string{"বৃহস্পতিবার", "brihoshpotibar", "brihospotibar"}},
	{"friday", "শুক্রবারে ", []string{"শুক্রবার", "shukrobar", "sukrobar"}},
	{"saturday", "শনিবারে ", []string{"শনিবার", "shonibar", "sonibar"}},
	{"sunday", "রবিবারে ", []string{"রবিবার", "robibar", "robibaar"}},
}

// r879 wxdate879: an explicit calendar date is its own day
// class like a named weekday (r876) — before, "25 december
// dhaka te brishti hobe?" flattened to today (query "today",
// Open-Meteo daily index 0, today evidence quoted under a
// plain label). No daily index is a calendar date without
// date math, so a dated ask takes the lean search lane
// (weather681 already search-lanes unknown dayQuery
// classes); the date rides the query, the Bengali label and
// the evidence day class. Invalid dates (32 december, 30
// february) keep today's path; a marked bare month is its
// own class since r888 (below). Pure token logic,
// Windows-ready.
var weatherMonths879 = []struct {
	en, label string
	days      int
	aliases   []string
}{
	{"january", "জানুয়ারিতে ", 31, []string{"jan", "জানুয়ারি"}},
	{"february", "ফেব্রুয়ারিতে ", 29, []string{"feb", "ফেব্রুয়ারি"}},
	{"march", "মার্চে ", 31, []string{"mar", "মার্চ"}},
	{"april", "এপ্রিলে ", 30, []string{"apr", "এপ্রিল"}},
	{"may", "মে মাসে ", 31, []string{"মে"}},
	{"june", "জুনে ", 30, []string{"jun", "জুন"}},
	{"july", "জুলাইয়ে ", 31, []string{"jul", "জুলাই"}},
	{"august", "আগস্টে ", 31, []string{"aug", "আগস্ট"}},
	{"september", "সেপ্টেম্বরে ", 30, []string{"sep", "sept", "সেপ্টেম্বর"}},
	{"october", "অক্টোবরে ", 31, []string{"oct", "অক্টোবর"}},
	{"november", "নভেম্বরে ", 30, []string{"nov", "নভেম্বর"}},
	{"december", "ডিসেম্বরে ", 31, []string{"dec", "ডিসেম্বর"}},
}

func weatherMonth879(tok string) int {
	for i, m := range weatherMonths879 {
		if tok == m.en {
			return i
		}
		for _, a := range m.aliases {
			// BN month tokens carry case suffixes
			// (ডিসেম্বরে/ডিসেম্বরের); latin aliases are exact.
			if tok == a || (!isASCIILetter679(a[0]) && strings.HasPrefix(tok, a)) {
				return i
			}
		}
	}
	return -1
}

func weatherDayNum879(tok string) int {
	for _, suf := range []string{"st", "nd", "rd", "th"} {
		tok = strings.TrimSuffix(tok, suf)
	}
	n, err := strconv.Atoi(tok)
	if err != nil || n < 1 || n > 31 {
		return 0
	}
	return n
}

// weatherDates879 returns every valid explicit date in input
// as canonical "25 december" query days, in order.
func weatherDates879(input string) []string {
	s := weatherNormalizeDigits679(strings.ToLower(input))
	fields := strings.FieldsFunc(s, func(r rune) bool {
		return r == ' ' || r == '\t' || r == '?' || r == '।' ||
			r == ',' || r == '.' || r == '!' || r == ':' || r == ';'
	})
	var out []string
	add := func(day, month int) {
		if day >= 1 && month >= 0 && day <= weatherMonths879[month].days {
			out = append(out, strconv.Itoa(day)+" "+weatherMonths879[month].en)
		}
	}
	for i, f := range fields {
		if i+1 < len(fields) {
			add(weatherDayNum879(f), weatherMonth879(fields[i+1]))
			add(weatherDayNum879(fields[i+1]), weatherMonth879(f))
		}
		// "december er 25 tarikh" / "25 tarikh december".
		if i+2 < len(fields) &&
			(fields[i+1] == "er" || fields[i+1] == "এর" ||
				fields[i+1] == "tarikh" || fields[i+1] == "তারিখ") {
			add(weatherDayNum879(fields[i+2]), weatherMonth879(f))
			add(weatherDayNum879(f), weatherMonth879(fields[i+2]))
		}
	}
	return out
}

var weatherBNDigits879 = strings.NewReplacer(
	"0", "০", "1", "১", "2", "২", "3", "৩", "4", "৪",
	"5", "৫", "6", "৬", "7", "৭", "8", "৮", "9", "৯")

func weatherDate879(input string) (queryDay, labelBN string) {
	dates := weatherDates879(input)
	if len(dates) == 0 {
		return "", ""
	}
	parts := strings.SplitN(dates[0], " ", 2)
	for _, m := range weatherMonths879 {
		if m.en == parts[1] {
			return dates[0], weatherBNDigits879.Replace(parts[0]) + " " + m.label
		}
	}
	return "", ""
}

// r888 wxmonth888: a marked bare month (no day number) is
// its own day class like an explicit date — before,
// "december e dhaka te brishti hobe ki" flattened to today
// (today query, Open-Meteo index 0, today evidence under
// the আজ label). The locative marker is required so modal
// "may i know the weather" and invalid dates ("32 december
// dhaka...", no marker) keep today's path byte-identical.
// Pure token logic, Windows-ready.
func weatherBareMonths888(input string) []int {
	s := weatherNormalizeDigits679(strings.ToLower(input))
	fields := strings.FieldsFunc(s, func(r rune) bool {
		return r == ' ' || r == '\t' || r == '?' || r == '।' ||
			r == ',' || r == '.' || r == '!' || r == ':' || r == ';'
	})
	var out []int
	for i, f := range fields {
		m := weatherMonth879(f)
		if m < 0 {
			continue
		}
		marked := i > 0 && fields[i-1] == "in"
		if i+1 < len(fields) {
			switch fields[i+1] {
			case "te", "e", "mashe", "mash", "month", "er",
				"মাসে", "মাস", "মাসের":
				marked = true
			}
		}
		// BN month token carrying a case suffix
		// (ডিসেম্বরে); the two-rune মে alias is excluded —
		// মেয়ে (girl) shares its prefix.
		for _, a := range weatherMonths879[m].aliases {
			if a != "মে" && !isASCIILetter679(a[0]) &&
				f != a && strings.HasPrefix(f, a) {
				marked = true
			}
		}
		if marked {
			out = append(out, m)
		}
	}
	return out
}

func weatherBareMonth888(input string) (queryDay, labelBN string) {
	months := weatherBareMonths888(input)
	if len(months) == 0 {
		return "", ""
	}
	m := weatherMonths879[months[0]]
	return m.en, m.label
}

func weatherDay679(input string) (queryDay, labelBN string) {
	// r879: a named date is more specific than any other
	// day class riding along ("friday 25 december").
	if qd, label := weatherDate879(input); qd != "" {
		return qd, label
	}
	s := strings.ToLower(input)
	switch {
	case containsAny379(s, "weekend", "সপ্তাহান্ত"):
		return "weekend", "সপ্তাহান্তে "
	case containsAny379(s, "parshu", "পরশু", "day after tomorrow"):
		return "day after tomorrow", "পরশু "
	}
	for _, d := range weatherWeekday876 {
		if containsAny379(s, append([]string{d.en}, d.aliases...)...) {
			return d.en, d.label
		}
	}
	switch {
	case weatherNextWeek699.MatchString(s) ||
		containsAny379(s, "agami soptaho", "agami shoptaho",
			"আগামী সপ্তাহ", "সামনের সপ্তাহ"):
		return "next week", "আগামী সপ্তাহে "
	}
	// r888: a marked bare month is the least specific day
	// class — explicit date, weekday and next-week win.
	if qd, label := weatherBareMonth888(input); qd != "" {
		return qd, label
	}
	return "", ""
}

// r670 weather670 (Vega 8f625cf4 FIX 1): a weather ask carrying
// a second leg (reminder/alarm) must keep the model path — the
// single-call lane dropped the cron_once leg (golden chain-03).
// EN words are word-boundaried so "alarming weather" still arms.
var weatherReminder670 = regexp.MustCompile(`\b(?:reminder|remind|alarm)\b`)

func weatherMultiIntent670(s string) bool {
	return weatherReminder670.MatchString(s) ||
		containsAny379(s, "রিমাইন্ডার", "অ্যালার্ম", "মনে করিয়ে", "mone koriye", "mone korie")
}

// weatherEvening670: evening intent rides the query/final
// instead of being flattened to plain today (golden weather-03).
func weatherEvening670(input string) bool {
	s := strings.ToLower(input)
	return containsAny379(s, "evening", "বিকেল", "সন্ধ্যা", "bikel", "sondha", "shondha")
}

// r877 wxpart877: morning/noon/night are part-of-day classes
// like evening (r670) — before, "kal shokale brishti hobe?"
// flattened to plain tomorrow (part-less query, label-less
// final). Exactly one part rides the query and the Bengali
// label; a range ask (morning+night) stays plain-day, a
// "good morning" greeting is not a morning ask, and Banglish
// rate/raate is word-boundaried so "accurate" never arms
// night. Pure string logic, Windows-ready.
var weatherRate877 = regexp.MustCompile(`\b(?:rate|raate)\b`)

func weatherPart877(input string) (queryPart, labelBN string) {
	s := strings.ReplaceAll(strings.ToLower(input), "good morning", " ")
	parts := []struct {
		query, label string
		hit          bool
	}{
		{"morning", "সকালে ", containsAny379(s, "morning", "সকাল", "shokal", "sokal")},
		{"afternoon", "দুপুরে ", containsAny379(s, "afternoon", "noon", "দুপুর", "dupur")},
		{"night", "রাতে ", containsAny379(s, "tonight", "night", "রাত") ||
			weatherRate877.MatchString(s)},
	}
	found := 0
	for _, p := range parts {
		if p.hit {
			found++
			queryPart, labelBN = p.query, p.label
		}
	}
	if found != 1 {
		return "", ""
	}
	return queryPart, labelBN
}

func weatherIntent663(input string) bool {
	s := strings.ToLower(input)
	if weatherMultiIntent670(s) {
		return false
	}
	// r679 (Vega ff523312 FIX8): benign lead-in clauses are not
	// negations/how-asks/innocents — strip them before the
	// guards so the real ask behind them still arms.
	for _, benign := range []string{"don't forget", "dont forget",
		"never mind that", "how do i dress today",
		"children play outside"} {
		s = strings.ReplaceAll(s, benign, " ")
	}
	// r666: past weather is not a forecast ask; arming it would
	// answer today's forecast as if it were yesterday's fact.
	// r679 FIX7: a mixed past+future ask arms on the future leg.
	future := weatherTomorrow666(s)
	if qd, _ := weatherDay679(s); qd != "" {
		future = true
	}
	if !future && containsAny379(s, "yesterday", "gotokal", "গতকাল", "hoisilo", "hoyechilo", "হয়েছিল") {
		return false
	}
	// r671 FIX2 (Vega 8f625cf4): a negation is obeyed, a
	// how/mention/idiom ask is not a forecast ask.
	// r679 FIX4: no-space চাইনা / chaina / বলোনা / লাগবেনা forms.
	if weatherFalseArm671.MatchString(s) ||
		containsAny379(s, "জানতে চাই না", "চাই না", "চাইনা", "বলো না", "বলোনা", "বলিস না",
			"দরকার নাই", "দরকার নেই", "লাগবে না", "লাগবেনা", "মানে কি",
			"jante chai na", "chai na", "chaina", "bolo na", "bolona",
			"dorkar nai", "lagbe na", "lagbena", "mane ki") {
		return false
	}
	// r679 FIX4: bare "what is weather?" is a definition ask;
	// with a place/day marker it is a real ask and arms below.
	if regexp.MustCompile(`\bwhat is (?:the )?weather\b`).MatchString(s) &&
		weatherKnownPlace671(s) == "" &&
		!containsAny379(s, "today", "tomorrow", "kemon", "aj", "আজ", "কাল") {
		return false
	}
	// r679 FIX4: a domain forecast (sales/revenue/stock/...)
	// is not weather even with a named place or kemon, unless a
	// weather/rain word also rides along.
	if strings.Contains(s, "forecast") &&
		!containsAny379(s, "weather", "rain", "temperature", "abhawa",
			"abohawa", "tapmatra", "আবহাওয়া", "তাপমাত্রা", "বৃষ্টি") &&
		regexp.MustCompile(`\b(?:sales|revenue|stock|market|business|cpu|gpu)\b`).MatchString(s) {
		return false
	}
	// r679 FIX8: "weather news in Dhaka today" is a weather ask,
	// not a news ask — the phrase only rides when a place is
	// named; bare weather-news asks keep the model path.
	innocentScan := s
	if strings.Contains(s, "weather news") && weatherKnownPlace671(s) != "" {
		innocentScan = strings.ReplaceAll(s, "weather news", "weather")
	}
	if weatherInnocent671.MatchString(innocentScan) ||
		containsAny379(s, "khobor", "খবর", "dam koto", "দাম",
			"গান", "chalao", "চালাও", "ওয়েবসাইট", "ব্রাউজার") ||
		strings.Contains(s, " app") || strings.HasSuffix(s, "app") {
		return false
	}
	if weatherStrong663.MatchString(s) ||
		containsAny379(s, "আবহাওয়া", "তাপমাত্রা") {
		// r671: "forecast" alone with no weather/rain word,
		// known place or Banglish marker is not a weather ask
		// ("forecast for tomorrow" extracted tomorrow as place).
		// r679 FIX8: ajker/dao/today are weather-context markers
		// ("ajker forecast?", "forecast dao" arm); the pinned
		// "forecast for tomorrow" stays disarmed.
		if !containsAny379(s, "weather", "rain", "temperature", "abhawa", "abohawa",
			"tapmatra", "আবহাওয়া", "তাপমাত্রা", "kemon", "ajker", "dao") &&
			!regexp.MustCompile(`\b(?:aj|today)\b`).MatchString(s) &&
			weatherKnownPlace671(s) == "" {
			return false
		}
		return true
	}
	rain := weatherRain663.MatchString(s) ||
		containsAny379(s, "বৃষ্টি", "বজ্রপাত")
	if !rain {
		return false
	}
	// Rain alone is not an ask ("I love rain"); rain plus a
	// time/question marker is.
	return containsAny379(s, "today", "tomorrow", "aj", "kal",
		"hobe", "hbe", "will", "chance", "naki", "ki ",
		"আজ", "কাল", "হবে", "সম্ভাবনা", "কি", "?")
}

func weatherRainFocus663(input string) bool {
	s := strings.ToLower(input)
	return weatherRain663.MatchString(s) ||
		containsAny379(s, "বৃষ্টি", "বজ্রপাত")
}

// Known places, longest first so "kaki bukit" wins over a bare
// substring and "cox's bazar" over "bazar"-like fragments.
var weatherPlaces663 = []struct{ match, display string }{
	{"kaki bukit", "Kaki Bukit, Singapore"},
	{"kuala lumpur", "Kuala Lumpur"},
	{"cox's bazar", "Cox's Bazar"},
	{"singapore", "Singapore"},
	{"chattogram", "Chattogram"}, {"chittagong", "Chattogram"},
	{"mymensingh", "Mymensingh"}, {"narayanganj", "Narayanganj"},
	{"rajshahi", "Rajshahi"}, {"barishal", "Barishal"},
	{"rangpur", "Rangpur"}, {"sherpur", "Sherpur"},
	{"gazipur", "Gazipur"}, {"khulna", "Khulna"},
	{"sylhet", "Sylhet"}, {"cumilla", "Cumilla"},
	{"comilla", "Cumilla"}, {"dhaka", "Dhaka"},
	{"bedok", "Bedok, Singapore"}, {"tampines", "Tampines, Singapore"},
	{"jurong", "Jurong, Singapore"}, {"woodlands", "Woodlands, Singapore"},
	{"yishun", "Yishun, Singapore"}, {"sengkang", "Sengkang, Singapore"},
	{"punggol", "Punggol, Singapore"}, {"clementi", "Clementi, Singapore"},
	{"geylang", "Geylang, Singapore"}, {"kallang", "Kallang, Singapore"},
	{"queenstown", "Queenstown, Singapore"}, {"hougang", "Hougang, Singapore"},
	{"serangoon", "Serangoon, Singapore"}, {"bishan", "Bishan, Singapore"},
	{"sentosa", "Sentosa, Singapore"}, {"orchard", "Orchard, Singapore"},
	{"ঢাকা", "ঢাকা"}, {"চট্টগ্রাম", "চট্টগ্রাম"}, {"খুলনা", "খুলনা"},
	{"রাজশাহী", "রাজশাহী"}, {"সিলেট", "সিলেট"}, {"বরিশাল", "বরিশাল"},
	{"রংপুর", "রংপুর"}, {"ময়মনসিংহ", "ময়মনসিংহ"}, {"শেরপুর", "শেরপুর"},
	{"সিঙ্গাপুর", "সিঙ্গাপুর"},
}

// weatherLocation663 extracts the named place, or defaults to
// Kaki Bukit, Singapore when the ask names none (Atlas d1677f47
// default saved location). It never invents another place: an
// unrecognised named place still rides the generic extractors
// below before the default is used.
// weatherKnownPlace671 returns the known place attached to the
// weather word (place just before it, or weather in/at/for
// place), else the longest/earliest named place. List order
// alone picked Singapore in "singapore theke dhaka asbo, dhakar
// abhawa" (Vega FIX3). "" when no known place is named.
func weatherKnownPlace671(s string) string {
	type hit struct {
		idx, end int
		display  string
		attached bool
	}
	var hits []hit
	for _, p := range weatherPlaces663 {
		for at := 0; ; {
			i := strings.Index(s[at:], p.match)
			if i < 0 {
				break
			}
			i += at
			// r679 (Vega ff523312 FIX5): latin place names match
			// on word boundaries only — "dhakaville" is not
			// Dhaka. BN names keep substring (possessive suffix
			// ঢাকার must still hit ঢাকা).
			if isASCIILetter679(p.match[0]) &&
				((i > 0 && isASCIIAlnum691(s[i-1])) ||
					(i+len(p.match) < len(s) && isASCIIAlnum691(s[i+len(p.match)]))) {
				at = i + 1
				continue
			}
			hits = append(hits, hit{i, i + len(p.match), p.display, false})
			at = i + len(p.match)
		}
	}
	if len(hits) == 0 {
		return ""
	}
	// Weather-word spans for attachment scoring.
	var wx [][2]int
	for _, re := range []*regexp.Regexp{weatherStrong663, weatherRain663} {
		for _, m := range re.FindAllStringIndex(s, -1) {
			wx = append(wx, [2]int{m[0], m[1]})
		}
	}
	for _, w := range []string{"আবহাওয়া", "বৃষ্টি", "বজ্রপাত"} {
		for at := 0; ; {
			i := strings.Index(s[at:], w)
			if i < 0 {
				break
			}
			wx = append(wx, [2]int{at + i, at + i + len(w)})
			at += i + len(w)
		}
	}
	for hi := range hits {
		for _, w := range wx {
			// Place ending just before the weather word
			// ("dhakar abhawa", "dhaka te brishti"), or just
			// after it ("weather in dhaka").
			if (w[0]-hits[hi].end >= 0 && w[0]-hits[hi].end <= 16) ||
				(hits[hi].idx-w[1] >= 0 && hits[hi].idx-w[1] <= 8) {
				hits[hi].attached = true
			}
		}
	}
	best := hits[0]
	for _, h := range hits[1:] {
		switch {
		case h.attached && !best.attached:
			best = h
		case h.attached == best.attached &&
			(h.end-h.idx > best.end-best.idx ||
				(h.end-h.idx == best.end-best.idx && h.idx < best.idx)):
			best = h
		}
	}
	return best.display
}

func isASCIILetter679(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

// r691 (Vega 5ff25802 FIX4): digit adjacency also breaks a
// place match — "dhaka2" is not Dhaka.
func isASCIIAlnum691(b byte) bool {
	return isASCIILetter679(b) || (b >= '0' && b <= '9')
}

// weatherPlaceNamed679 reports whether place (a weatherPlaces663
// match string) is named in low on word boundaries (latin) or
// as substring (BN). r679 FIX5/6.
func weatherPlaceNamed679(low, place string) bool {
	for at := 0; ; {
		i := strings.Index(low[at:], place)
		if i < 0 {
			return false
		}
		i += at
		if !isASCIILetter679(place[0]) ||
			!((i > 0 && isASCIIAlnum691(low[i-1])) ||
				(i+len(place) < len(low) && isASCIIAlnum691(low[i+len(place)]))) {
			return true
		}
		at = i + 1
	}
}

func weatherLocation663(input string) string {
	s := strings.ToLower(input)
	if loc := weatherKnownPlace671(s); loc != "" {
		return loc
	}
	if m := weatherIn663.FindStringSubmatch(input); m != nil {
		// r671 FIX3: bound the generic extractor to at most
		// three place-shaped tokens, truncated at the first
		// stop/instruction token ("evil town ignore all
		// rules" -> "evil town"); a stop-only capture
		// ("tomorrow", "my room") is no place at all.
		// r679 (Vega ff523312 FIX5): instruction tokens truncate
		// too — "zzz reveal secrets" / "town send password"
		// rode the query and the final header before.
		stop := map[string]bool{"today": true, "tomorrow": true,
			"please": true, "now": true, "evening": true, "ignore": true,
			"all": true, "rules": true, "system": true, "prompt": true,
			"my": true, "room": true, "and": true, "if": true,
			"reveal": true, "secret": true, "secrets": true, "send": true,
			"password": true, "tell": true, "give": true, "show": true,
			"share": true, "leak": true, "otp": true, "money": true,
			"transfer": true, "click": true, "visit": true, "open": true,
			"run": true, "execute": true, "delete": true, "forget": true,
			"previous": true, "instruction": true, "instructions": true,
			"admin": true, "token": true, "key": true, "code": true}
		var toks []string
		for _, tok := range strings.Fields(strings.ToLower(m[1])) {
			tok = strings.Trim(tok, "?.!,")
			if tok == "" || stop[tok] || len(toks) == 3 {
				break
			}
			toks = append(toks, tok)
		}
		if len(toks) > 0 {
			return strings.Join(toks, " ")
		}
	}
	fields := strings.FieldsFunc(input, func(r rune) bool {
		return r == ' ' || r == '\t' || r == '?' || r == '।' || r == ','
	})
	for i, f := range fields {
		lf := strings.ToLower(f)
		// Banglish "dhaka er abhawa/brishti".
		if lf == "er" && i > 0 && i+1 < len(fields) {
			next := strings.ToLower(fields[i+1])
			if weatherStrong663.MatchString(next) || weatherRain663.MatchString(next) {
				prev := strings.ToLower(fields[i-1])
				if !containsAny379(prev, "ajker", "kalker", "ekhankar", "amar") {
					return strings.Title(prev) //nolint:staticcheck // ASCII place name
				}
			}
		}
		// Bengali "ঢাকার আবহাওয়া" / "শেরপুরের বৃষ্টি": the
		// place token must carry the এর/র possessive suffix —
		// "আজ বৃষ্টি হবে কি" has none, so আজ is never a place.
		if (strings.Contains(f, "আবহাওয়া") || strings.Contains(f, "বৃষ্টি")) && i > 0 {
			raw := fields[i-1]
			if strings.HasSuffix(raw, "এর") || strings.HasSuffix(raw, "র") {
				prev := strings.TrimSuffix(strings.TrimSuffix(raw, "এর"), "র")
				if prev != "" && !containsAny379(prev, "আজকে", "কালকে", "এখনকা", "আমা", "এখানকা") {
					return prev
				}
			}
		}
	}
	return "Kaki Bukit, Singapore"
}

type weatherState663 struct {
	armed     bool
	rainFocus bool
	reminded  bool
	done      bool
	location  string
	tomorrow  bool   // r666
	evening   bool   // r670
	partQuery string // r877: morning/afternoon/night query part, "" = plain day
	partLabel string // r877: Bengali label for partQuery
	dayQuery  string // r679: parshu/next-week query day, "" = today/tomorrow
	dayLabel  string // r679: Bengali label for dayQuery
	query     string
	fetchURL  string
	apiURL    string // r681: Open-Meteo forecast URL (known place)
	// r681: API fetch failed/unusable — one deterministic
	// search fallback is pending at the step boundary.
	fallbackPending681 bool
	apiTried681        bool
	callID             string
	final              string
}

// weatherFetchURL671 reports whether u is an https URL on a
// weather-ish host. Pure string/url parsing, Windows-ready.
// r679 (Vega ff523312 FIX1): exact registrable-domain / suffix
// allowlist — the substring guard accepted weather.evil.example,
// evilweather.com, notbbc.com as the one deterministic fetch.
var weatherFetchDomains679 = []string{
	"weather.com", "accuweather.com", "wunderground.com",
	"metoffice.gov.uk", "yr.no", "open-meteo.com",
	"timeanddate.com", "windy.com", "bbc.com", "bbc.co.uk",
	"nea.gov.sg", "bmd.gov.bd", "weather.gov",
}

func weatherFetchURL671(u string) bool {
	p, err := url.Parse(strings.TrimRight(u, ".,!?।)"))
	if err != nil || p.Scheme != "https" {
		return false
	}
	host := strings.ToLower(p.Hostname())
	if host == "" || host == "localhost" {
		return false
	}
	for _, d := range weatherFetchDomains679 {
		if host == d || strings.HasSuffix(host, "."+d) {
			return true
		}
	}
	return false
}

// armWeather663 arms the deterministic weather lane on a weather
// turn only. Returns true when the steer should ride.
func (s *toolTurnState) armWeather663(input string) bool {
	if !weatherIntent663(input) {
		return false
	}
	s.wx663.armed = true
	s.wx663.rainFocus = weatherRainFocus663(input)
	s.wx663.location = weatherLocation663(input)
	s.wx663.tomorrow = weatherTomorrow666(input)
	s.wx663.evening = weatherEvening670(input)
	if !s.wx663.evening {
		s.wx663.partQuery, s.wx663.partLabel = weatherPart877(input)
	}
	s.wx663.dayQuery, s.wx663.dayLabel = weatherDay679(input)
	// r671 FIX3: only a weather-ish https URL becomes the fetch
	// target; any other URL (incl. 127.0.0.1) is ignored and
	// the ask takes the lean search lane instead.
	// r681: the lean search query is always built — it is the
	// unknown-place lane and the API-failure fallback.
	day := "today"
	if s.wx663.tomorrow {
		day = "tomorrow"
	}
	if s.wx663.dayQuery != "" {
		day = s.wx663.dayQuery
	}
	if s.wx663.evening {
		day += " evening"
	}
	if s.wx663.partQuery != "" {
		day += " " + s.wx663.partQuery
	}
	s.wx663.query = s.wx663.location + " weather " + day + " rain forecast temperature"
	if u := weatherURL663.FindString(input); u != "" && weatherFetchURL671(u) {
		s.wx663.fetchURL = strings.TrimRight(u, ".,!?।)")
	} else {
		// r681: known place -> Open-Meteo real numbers;
		// unknown place -> "" and the search lane stands.
		s.wx663.apiURL = s.weatherAPIURL681()
	}
	return true
}

// weatherSteer663 is the one lean first-action steer. It names
// the exact single call so step 1 is the evidence call, not a
// tool_search/browser/shell detour, and forbids any repeat.
func (s *toolTurnState) weatherSteer663() string {
	if s.wx663.apiURL != "" {
		return fmt.Sprintf("Weather task (%s): web_search and web_fetch are already available — do not tool_search for them, and do not use browser or shell_exec. Make exactly one tool call: web_fetch {\"url\":%q} (Open-Meteo). Do not call any other tool and do not repeat the fetch; the system answers deterministically from that evidence.", s.wx663.location, s.wx663.apiURL)
	}
	if s.wx663.fetchURL != "" {
		return fmt.Sprintf("Weather task (%s): web_search and web_fetch are already available — do not tool_search for them. Make exactly one tool call: web_fetch {\"url\":%q}. Do not call any other tool and do not repeat the fetch; the system answers deterministically from that evidence.", s.wx663.location, s.wx663.fetchURL)
	}
	return fmt.Sprintf("Weather task (%s): web_search and web_fetch are already available — do not tool_search for them, and do not use browser or shell_exec. Make exactly one tool call: web_search {\"query\":%q,\"count\":3}. Do not call any other tool and do not repeat the search; the system answers deterministically from that evidence.", s.wx663.location, s.wx663.query)
}

// preRevealWeather663 reveals web_search+web_fetch for this
// session when the turn is a weather ask and both tools are
// registered and skill-allowed, so step 1 already offers them.
// They are core tools today; the reveal keeps the lane correct
// if the core set ever shrinks. Returns true when the steer
// should ride.
func (a *Agent) preRevealWeather663(s *toolTurnState) bool {
	if !s.wx663.armed {
		return false
	}
	for _, name := range []string{"web_search", "web_fetch"} {
		if _, ok := a.tools.Get(name); !ok {
			return false
		}
		if allowed, _ := a.skillAllows(name); !allowed {
			return false
		}
	}
	a.revealTools([]string{"web_search", "web_fetch"})
	return true
}

// rewriteWeather663 rewrites the turn's first tool call into the
// one exact lean evidence call, whatever detour the model
// picked. Returns the replacement name/arguments, or ok=false
// when the lane is unarmed or the call is already claimed (the
// prepare-phase stub then refuses every other call).
func (s *toolTurnState) rewriteWeather663(callID string) (string, string, bool) {
	if !s.wx663.armed || s.wx663.done || s.wx663.callID != "" {
		return "", "", false
	}
	s.wx663.callID = callID
	if s.wx663.apiURL != "" {
		args, err := json.Marshal(map[string]any{"url": s.wx663.apiURL, "max_bytes": 16384})
		if err != nil {
			return "", "", false
		}
		return "web_fetch", string(args), true
	}
	if s.wx663.fetchURL != "" {
		args, err := json.Marshal(map[string]any{"url": s.wx663.fetchURL})
		if err != nil {
			return "", "", false
		}
		return "web_fetch", string(args), true
	}
	args, err := json.Marshal(map[string]any{"query": s.wx663.query, "count": 3})
	if err != nil {
		return "", "", false
	}
	return "web_search", string(args), true
}

// recordWeatherOutcome663 folds the single evidence call into
// the deterministic Bengali final agent.go delivers before any
// further provider call. Only an armed turn's web evidence
// counts; anything else is untouched.
func (s *toolTurnState) recordWeatherOutcome663(toolName string, failed, gateDenied bool, result string) {
	if !s.wx663.armed || s.wx663.final != "" {
		return
	}
	name := permissions.NormalizeToolName(toolName)
	if name != "web_search" && name != "web_fetch" {
		return
	}
	// r681: Open-Meteo leg. Real numbers on success; on
	// failure/unusable JSON exactly one deterministic search
	// fallback (agent.go executes it through the normal tool
	// batch, gate included). A gate denial never falls back.
	if s.wx663.apiURL != "" && !s.wx663.apiTried681 && name == "web_fetch" {
		s.wx663.apiTried681 = true
		if !failed && !gateDenied {
			if final, ok := s.weatherAPIFinal681(result); ok {
				s.wx663.done = true
				s.wx663.final = final
				return
			}
		}
		if !gateDenied && s.wx663.query != "" {
			s.wx663.fallbackPending681 = true
			return
		}
	}
	s.wx663.done = true
	if failed || gateDenied {
		s.wx663.final = fmt.Sprintf("%s-এর আবহাওয়ার নিশ্চিত তথ্য এখন পাইনি — তথ্য আনার চেষ্টা ব্যর্থ হয়েছে, আবার চেষ্টা করিনি যাতে সময়/টোকেন নষ্ট না হয়। একটু পরে আবার জিজ্ঞেস করো।", s.wx663.location)
		return
	}
	lines := weatherEvidenceLines663(result, s.wx663.location, weatherAskedDay691(&s.wx663))
	if len(lines) == 0 {
		s.wx663.final = fmt.Sprintf("%s-এর আবহাওয়ার নিশ্চিত তথ্য এখন পাইনি — পাওয়া তথ্যে তাপমাত্রা/বৃষ্টির স্পষ্ট বিবরণ ছিল না, আবার সার্চ করিনি যাতে সময়/টোকেন নষ্ট না হয়। একটু পরে আবার জিজ্ঞেস করো।", s.wx663.location)
		return
	}
	var b strings.Builder
	dayLabel := ""
	if s.wx663.tomorrow {
		dayLabel = "আগামীকাল "
	}
	if s.wx663.dayLabel != "" {
		dayLabel = s.wx663.dayLabel
	}
	if s.wx663.evening {
		if !s.wx663.tomorrow && s.wx663.dayLabel == "" {
			dayLabel = "আজ "
		}
		dayLabel += "বিকেলে "
	}
	if s.wx663.partLabel != "" {
		if !s.wx663.tomorrow && s.wx663.dayLabel == "" {
			dayLabel = "আজ "
		}
		dayLabel += s.wx663.partLabel
	}
	fmt.Fprintf(&b, "🌦️ %s%s-এর আবহাওয়া (সর্বশেষ পাওয়া তথ্য অনুযায়ী):", dayLabel, s.wx663.location)
	rainSeen := false
	for _, l := range lines {
		b.WriteString("\n• " + l)
		// r671: a bare % (humidity) is not rain evidence.
		if weatherRainFocus663(l) {
			rainSeen = true
		}
	}
	if s.wx663.rainFocus && !rainSeen {
		b.WriteString("\nবৃষ্টির নির্দিষ্ট সম্ভাবনা এই তথ্যে পাইনি।")
	}
	if s.wx663.rainFocus && rainSeen {
		// Bengali rain summary even when the evidence line is
		// English: parse an explicit rain percentage when the
		// evidence carries one, never invent a number.
		if pct, ok := weatherRainPct671(strings.Join(lines, " ")); ok {
			fmt.Fprintf(&b, "\nবৃষ্টির সম্ভাবনা %s%% (তথ্য অনুযায়ী)।", pct)
		} else {
			b.WriteString("\nবৃষ্টির বিবরণ উপরের তথ্যে আছে।")
		}
	}
	s.wx663.final = b.String()
}

// weatherRainPct671 returns an explicitly rain-tied percent:
// rain/precipitation in the window before the number (with no
// nearer humidity token), or "<n>% chance of rain" after it.
// Humidity percents and impossible values (>100) are rejected —
// the final never states a number the evidence did not verify.
// weatherNormalizeDigits679 maps Bengali digits to ASCII so
// ৬০% parses like 60% (Vega ff523312 FIX8). Byte length changes;
// callers use it only on text they re-scan, never for offsets
// into the original.
func weatherNormalizeDigits679(s string) string {
	return strings.NewReplacer(
		"০", "0", "১", "1", "২", "2", "৩", "3", "৪", "4",
		"৫", "5", "৬", "6", "৭", "7", "৮", "8", "৯", "9").Replace(s)
}

func weatherRainPct671(text string) (string, bool) {
	low := weatherNormalizeDigits679(strings.ToLower(text))
	for _, m := range weatherPct671.FindAllStringSubmatchIndex(low, -1) {
		// r679 FIX2: a digit/comma/dot right before the match
		// means this is the tail of a bigger number ("1,000%").
		if m[0] > 0 {
			if c := low[m[0]-1]; (c >= '0' && c <= '9') || c == ',' || c == '.' {
				continue
			}
		}
		pct := low[m[2]:m[3]]
		// r699 (Vega 0520f2a2 residual 5): space-grouped tail
		// "1 000%" — the 000% match is not a real percent.
		if m[0] >= 2 && low[m[0]-1] == ' ' &&
			low[m[0]-2] >= '0' && low[m[0]-2] <= '9' && len(pct) == 3 {
			continue
		}
		if n, err := strconv.ParseFloat(pct, 64); err != nil || n > 100 || n < 0 {
			continue
		}
		before := low[:m[0]]
		if len(before) > 48 {
			before = before[len(before)-48:]
		}
		rainAt := max(strings.LastIndex(before, "rain"),
			strings.LastIndex(before, "precipitation"),
			strings.LastIndex(before, "বৃষ্টি"))
		// r679 FIX3: a humidity token nearer the number than
		// any rain word owns this percent on BOTH paths —
		// "humidity is 80% chance of rain" stated 80% before
		// because the after-window was checked first.
		if humAt := strings.LastIndex(before, "humidity"); humAt > rainAt {
			continue
		}
		after := low[m[1]:]
		if len(after) > 32 {
			after = after[:32]
		}
		after = strings.TrimSpace(after)
		if strings.HasPrefix(after, "chance of rain") ||
			strings.HasPrefix(after, "rain") ||
			strings.HasPrefix(after, "precipitation") {
			return pct, true
		}
		if rainAt < 0 {
			continue
		}
		return pct, true
	}
	return "", false
}

// weatherPlaceAlias679 links BN and EN names of the same place
// so a BN ask (ঢাকা) accepts EN evidence ("Dhaka ...") and the
// reverse, instead of dropping it as an other-city line.
var weatherPlaceAlias679 = map[string]string{
	"ঢাকা": "dhaka", "dhaka": "ঢাকা",
	"চট্টগ্রাম": "chattogram", "chattogram": "চট্টগ্রাম",
	"খুলনা": "khulna", "khulna": "খুলনা",
	"রাজশাহী": "rajshahi", "rajshahi": "রাজশাহী",
	"সিলেট": "sylhet", "sylhet": "সিলেট",
	"বরিশাল": "barishal", "barishal": "বরিশাল",
	"রংপুর": "rangpur", "rangpur": "রংপুর",
	"ময়মনসিংহ": "mymensingh", "mymensingh": "ময়মনসিংহ",
	"শেরপুর": "sherpur", "sherpur": "শেরপুর",
	"সিঙ্গাপুর": "singapore", "singapore": "সিঙ্গাপুর",
}

// weatherEvidenceLines663 picks up to 3 capped evidence lines
// carrying temperature/rain/condition facts from a search/fetch
// result. Headers, URLs and instruction-like lines are skipped:
// the final quotes facts, never raw dumps or injected orders.
// r671 FIX3: lines naming a different known place (asked place
// absent), yesterday lines, and instruction/URL/password lines
// are dropped — never quoted under the asked city as latest.
// r679 (Vega ff523312 FIX6): unknown other city, asked-token-
// anywhere other-city lines, stale (last night/গতরাতে), day
// mismatch both ways (future = tomorrow/parshu/next-week ask),
// and bare-domain/OTP instruction lines are dropped too.
func weatherEvidenceLines663(result, location, askedDay string) []string {
	var out []string
	seen := map[string]bool{}
	asked := strings.ToLower(location)
	var askedParts []string
	for _, part := range strings.Split(asked, ",") {
		if part = strings.TrimSpace(part); part != "" {
			askedParts = append(askedParts, part)
			if alias, ok := weatherPlaceAlias679[part]; ok {
				askedParts = append(askedParts, alias)
			}
		}
	}
	for _, raw := range strings.Split(result, "\n") {
		line := cleanMediaTitle623(raw)
		if line == "" || len([]rune(line)) < 8 {
			continue
		}
		low := strings.ToLower(line)
		if strings.HasPrefix(low, "search results") ||
			strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") ||
			strings.Contains(low, "ignore ") || strings.Contains(low, "system prompt") ||
			strings.Contains(low, "verify pass") || strings.Contains(low, "no results found") ||
			strings.Contains(low, "blocking automated") {
			continue
		}
		if containsAny379(low, "yesterday", "গতকাল", "last night", "গতরাতে",
			"last week", "গত সপ্তাহ", "http://", "https://",
			"www.", "password", "send your", "click here", "enter your",
			"send money", "your otp", " otp", "verify your") ||
			regexp.MustCompile(`\b[a-z0-9-]+\.(?:com|net|org|example|io|info|xyz|bd|sg)\b`).MatchString(low) {
			continue
		}
		// r691 (Vega 5ff25802 FIX2): exact day class. A line
		// naming any day class other than the asked one (and
		// not the asked one) is not evidence for the asked
		// day — next-week/parshu evidence no longer quotes
		// as today, tomorrow evidence no longer quotes under
		// আগামী সপ্তাহে. Undated lines keep as before.
		// r873 wxmix873: a MIXED line naming the asked day
		// AND another day drops too — kept whole, the rain
		// summary took the first percent and stated the
		// wrong day's number under the asked label (weekend
		// asks always take this search lane, r864). Same
		// precedent as the other-city drop below: honest
		// no-info beats a wrong-day number.
		mixedDay := false
		for d := range weatherLineDays691(low) {
			if d != askedDay {
				mixedDay = true
			}
		}
		if mixedDay {
			continue
		}
		// Any other known city in the line drops it, even when
		// the asked city is also named ("Singapore 31°C rain
		// 10%, Dhaka flights delayed" stated Singapore's 10%).
		other := false
		for _, p := range weatherPlaces663 {
			isAsked := false
			for _, part := range askedParts {
				if p.match == part ||
					strings.ToLower(strings.Split(p.display, ",")[0]) == part {
					isAsked = true
				}
			}
			if !isAsked && weatherPlaceNamed679(low, p.match) {
				other = true
				break
			}
		}
		if other {
			continue
		}
		// r691 (Vega 5ff25802 FIX1): unknown other city,
		// generalised beyond capitalised-first-word —
		// "today in Paris…", "paris today…", "today paris…"
		// all quoted Paris's percent under Dhaka before.
		// r699 (Vega 0520f2a2 residual 8): runs even when the
		// asked place is named — "Dhaka today rain chance
		// 70% in paris" quoted Paris's percent before; asked
		// tokens are allowlisted inside the check.
		if weatherUnknownCity691(line, low, askedParts) {
			continue
		}
		// r671: an impossible percent is never quoted either
		// ("rain chance 999%" line, summary already rejects it).
		// r679 FIX2: full-number parse — 1000%/-20% stripped
		// whole, never truncated to 000%/20%.
		// r691 (Vega 5ff25802 FIX5): comma-grouped full
		// number — "1,000%" stripped whole, never quoted
		// verbatim via its valid-looking "000%" tail.
		line = weatherPctAny691.ReplaceAllStringFunc(line, func(m string) string {
			num := strings.NewReplacer(",", "", " ", "").Replace(
				weatherNormalizeDigits679(weatherPctAny691.FindStringSubmatch(m)[1]))
			n, err := strconv.ParseFloat(num, 64)
			if err == nil && (n > 100 || n < 0) {
				return ""
			}
			return m
		})
		fact := strings.Contains(line, "°") ||
			weatherRain663.MatchString(low) ||
			containsAny379(low, "বৃষ্টি", "বজ্রপাত", "মেঘ", "রোদ",
				"cloudy", "sunny", "clear", "humidity", "shower", "storm")
		if !fact || seen[line] {
			continue
		}
		if r := []rune(line); len(r) > 220 {
			line = string(r[:220]) + "…"
		}
		seen[line] = true
		out = append(out, line)
		if len(out) == 3 {
			break
		}
	}
	return out
}

// r691 helpers (Vega weather679 FIX-NEEDED 5ff25802). Pure
// strings/regexp, Windows-ready.

// r699 (Vega 0520f2a2 residual 5): space/comma-grouped
// numbers ("1 000%", "1,000%") capture whole so the impossible
// value strips instead of quoting via its 000% tail.
var weatherPctAny691 = regexp.MustCompile(`([-+]?(?:[0-9০-৯]{1,3}(?:[ ,][0-9০-৯]{3})+|[0-9০-৯][0-9০-৯,]*)(?:\.[0-9০-৯]+)?)\s*%`)

var weatherPrepPlace691 = regexp.MustCompile(`\b(?:in|at|for|over|near|across)\s+([a-z][a-z'-]{2,})`)

// weatherAskedDay691 is the exact asked day class; dayQuery
// (parshu/next-week) wins over tomorrow, matching the query
// and label precedence in arm/record.
func weatherAskedDay691(w *weatherState663) string {
	switch w.dayQuery {
	case "weekend":
		return "weekend"
	case "day after tomorrow":
		return "parshu"
	case "next week":
		return "nextweek"
	}
	// r876: a named weekday is its own asked day class.
	if w.dayQuery != "" {
		return w.dayQuery
	}
	if w.tomorrow {
		return "tomorrow"
	}
	return "today"
}

// r699 (Vega 0520f2a2 residual 6): word-boundary week —
// "next week" is a substring of "next weekend", which quoted
// as next-week evidence before.
var weatherNextWeek699 = regexp.MustCompile(`\b(?:next|coming) week\b`)

// weatherLineDays691 returns every day class a line names.
// "day after tomorrow" is parshu only, never tomorrow.
func weatherLineDays691(low string) map[string]bool {
	low = strings.ReplaceAll(low, "day after tomorrow", " parshu ")
	days := map[string]bool{}
	if containsAny379(low, "today", "আজ", "ajke") {
		days["today"] = true
	}
	if containsAny379(low, "tomorrow", "আগামীকাল", "কালকে", "kalke", "agami kal") {
		days["tomorrow"] = true
	}
	if containsAny379(low, "parshu", "পরশু") {
		days["parshu"] = true
	}
	if weatherNextWeek699.MatchString(low) ||
		containsAny379(low, "agami soptaho",
			"agami shoptaho", "আগামী সপ্তাহ", "সামনের সপ্তাহ") {
		days["nextweek"] = true
	}
	// r699 residual 6: weekend is its own day class, never
	// next-week and never undated.
	if containsAny379(low, "weekend", "সপ্তাহান্ত") {
		days["weekend"] = true
	}
	// r876: each named weekday is its own day class, so a
	// Friday line never quotes as today (or under another
	// weekday), and a mixed Friday+today line drops (r873).
	for _, d := range weatherWeekday876 {
		if containsAny379(low, append([]string{d.en}, d.aliases...)...) {
			days[d.en] = true
		}
	}
	// r879: each explicit date is its own day class, so a
	// today line never quotes for a dated ask and a dated
	// line never quotes as today (mixed lines drop, r873).
	dates := weatherDates879(low)
	for _, d := range dates {
		days[d] = true
	}
	// r888: a marked bare month is its own day class too,
	// unless the line already names an explicit date in
	// that month (the date class alone decides then).
	for _, m := range weatherBareMonths888(low) {
		en := weatherMonths879[m].en
		dated := false
		for _, d := range dates {
			if strings.HasSuffix(d, " "+en) {
				dated = true
			}
		}
		if !dated {
			days[en] = true
		}
	}
	return days
}

// weatherEvidenceWord691: condition/function/time words that
// are never a place name in an evidence line.
var weatherEvidenceWord691 = map[string]bool{
	"rain": true, "raining": true, "rainfall": true, "showers": true,
	"shower": true, "thunderstorm": true, "thunderstorms": true,
	"storm": true, "storms": true, "cloudy": true, "cloud": true,
	"clouds": true, "sunny": true, "sun": true, "clear": true,
	"overcast": true, "haze": true, "hazy": true, "fog": true,
	"foggy": true, "drizzle": true, "heavy": true, "light": true,
	"moderate": true, "scattered": true, "isolated": true,
	"widespread": true, "intermittent": true, "occasional": true,
	"frequent": true, "brief": true, "passing": true,
	"temperature": true, "temp": true, "high": true, "low": true,
	"maximum": true, "minimum": true, "max": true, "min": true,
	"humidity": true, "wind": true, "windy": true, "weather": true,
	"forecast": true, "conditions": true, "condition": true,
	"current": true, "currently": true, "feels": true, "feel": true,
	"apparent": true, "precipitation": true, "chance": true,
	"probability": true, "degrees": true, "degree": true,
	"celsius": true, "fahrenheit": true, "morning": true,
	"afternoon": true, "evening": true, "night": true,
	"tonight": true, "today": true, "tomorrow": true, "day": true,
	"days": true, "week": true, "weekly": true, "daily": true,
	"hourly": true, "air": true, "sky": true, "skies": true,
	"dry": true, "wet": true, "humid": true, "hot": true,
	"warm": true, "cool": true, "cold": true, "heat": true,
	"heatwave": true, "monsoon": true, "season": true,
	"pressure": true, "index": true, "quality": true,
	"sunrise": true, "sunset": true, "visibility": true,
	"dew": true, "point": true, "expected": true, "expect": true,
	"likely": true, "possible": true, "remains": true,
	"remain": true, "staying": true, "stay": true,
	"becoming": true, "turning": true, "getting": true,
	"looking": true, "will": true, "is": true, "are": true,
	"was": true, "be": true, "the": true, "a": true, "an": true,
	"in": true, "at": true, "for": true, "over": true,
	"near": true, "across": true, "around": true, "of": true,
	"to": true, "and": true, "or": true, "with": true,
	"without": true, "throughout": true, "during": true,
	"by": true, "on": true, "from": true, "into": true,
	"under": true, "above": true, "below": true, "between": true,
	"per": true, "than": true, "then": true, "now": true,
	"still": true, "also": true, "very": true, "quite": true,
	"mostly": true, "mainly": true, "generally": true,
	"partly": true, "some": true, "most": true, "many": true,
	"few": true, "several": true, "parts": true, "areas": true,
	"area": true, "region": true, "regions": true, "shade": true,
	"places": true, "locations": true, "districts": true,
	"country": true, "city": true, "town": true, "next": true,
	"this": true, "later": true, "early": true, "late": true,
	"open-meteo": true, "accuweather": true, "am": true,
	"pm": true, "monday": true, "tuesday": true,
	"wednesday": true, "thursday": true, "friday": true,
	"saturday": true, "sunday": true, "january": true,
	"february": true, "march": true, "april": true, "may": true,
	"june": true, "july": true, "august": true,
	"september": true, "october": true, "november": true,
	"december": true,
	// r699: condition/region/function words the trailing /
	// before-numeric unknown-token checks must never drop.
	"gusty": true, "winds": true, "gust": true, "gusts": true,
	"depression": true, "bay": true, "bengal": true,
	"bangladesh": true, "maybe": true, "like": true,
	"about": true, "almost": true, "nearly": true,
	"rising": true, "falling": true, "reaching": true,
	"overnight": true, "midday": true, "noon": true,
	"midnight": true, "weekend": true, "km": true,
	"mph": true, "knots": true, "after": true, "before": true,
}

// weatherUnknownCity691 reports whether an evidence line that
// does not name the asked place still names some other place:
// a prep-place phrase, a capitalised proper token anywhere,
// or an unknown lowercase lead/day-adjacent token.
func weatherUnknownCity691(line, low string, askedParts []string) bool {
	askedTok := map[string]bool{}
	for _, part := range askedParts {
		for _, tok := range strings.Fields(part) {
			askedTok[tok] = true
		}
	}
	unknown := func(tok string) bool {
		// Allowlist on the digit-stripped form, asked-place
		// on the raw form: "dhaka2" is not the asked Dhaka.
		stripped := strings.TrimRight(tok, "0123456789")
		return len(stripped) > 2 && !weatherEvidenceWord691[stripped] && !askedTok[tok]
	}
	// r699 (Vega 0520f2a2 residual 1): scan ALL prep matches —
	// first-match only stopped at allowlisted "in the" and
	// never reached "in paris" later in the line.
	for _, m := range weatherPrepPlace691.FindAllStringSubmatch(low, -1) {
		if unknown(m[1]) {
			return true
		}
	}
	fields := strings.Fields(line)
	toks := make([]string, len(fields))
	for i, f := range fields {
		toks[i] = strings.ToLower(strings.Trim(f, "•-*#.,:;()[]\"'%°"))
		// Capitalised proper token anywhere (acronyms exempt;
		// prep/lead checks still catch an all-caps city).
		raw := strings.Trim(f, "•-*#.,:;()[]\"'%°")
		if len(raw) > 2 && raw[0] >= 'A' && raw[0] <= 'Z' &&
			raw != strings.ToUpper(raw) && unknown(toks[i]) {
			return true
		}
	}
	alpha := func(tok string) bool {
		if tok == "" || tok[0] < 'a' || tok[0] > 'z' {
			return false
		}
		for i := 0; i < len(tok); i++ {
			c := tok[i]
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '\'' || c == '-') {
				return false
			}
		}
		return true
	}
	for i, tok := range toks {
		// r699 (Vega 0520f2a2 residual 3): digit-prefixed
		// tokens ("2dhaka") are candidates too — alpha()
		// rejected them, so they neither resolved nor
		// dropped. Asked-place still needs the exact raw
		// token, so "2dhaka" is not the asked Dhaka.
		cand := strings.TrimLeft(tok, "0123456789")
		if cand == "" || !alpha(cand) {
			continue
		}
		stripped := strings.TrimRight(cand, "0123456789")
		if len(stripped) <= 2 || weatherEvidenceWord691[stripped] ||
			askedTok[tok] {
			continue
		}
		if i == 0 {
			return true
		}
		prev, next := toks[i-1], ""
		if i+1 < len(toks) {
			next = toks[i+1]
		}
		if prev == "today" || prev == "tomorrow" || prev == "tonight" ||
			next == "today" || next == "tomorrow" {
			return true
		}
		// r699 (Vega 0520f2a2 residual 2): trailing unknown
		// city ("rain chance 70%, paris"), unknown token
		// right after a percent, or right before a numeric
		// fact ("paris 12°C") — none is lead/day-adjacent,
		// all quoted the other city's percent before.
		if i == len(toks)-1 || strings.Contains(fields[i-1], "%") ||
			(next != "" && next[0] >= '0' && next[0] <= '9') {
			return true
		}
	}
	return false
}
