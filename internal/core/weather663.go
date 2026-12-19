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
	weatherPct671 = regexp.MustCompile(`(\d{1,3})\s*%`)
	// r671 FIX2: negation / how-to / mention / idiom / domain
	// asks keep the model path. "how is the weather" has no
	// how-to/does, so real asks still arm.
	weatherFalseArm671 = regexp.MustCompile(`\b(?:don't|dont|do not|never mind|no need|not interested|stop telling|how to|how does|how do|what does .{0,30} mean|meaning of|word (?:weather|rain|forecast)|define|weather the storm|rain check|(?:cpu|gpu|room|indoor|phone|laptop|sales|stock|revenue|market|business) (?:temperature|forecast)|temperature in (?:my|the) room)\b`)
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
	return containsAny379(s, "tomorrow", "আগামীকাল", "agami kal", "kalke") ||
		regexp.MustCompile(`\bkal\b`).MatchString(s) && containsAny379(s, "hobe", "hbe", "will")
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

func weatherIntent663(input string) bool {
	s := strings.ToLower(input)
	if weatherMultiIntent670(s) {
		return false
	}
	// r666: past weather is not a forecast ask; arming it would
	// answer today's forecast as if it were yesterday's fact.
	if containsAny379(s, "yesterday", "gotokal", "গতকাল", "hoisilo", "hoyechilo", "হয়েছিল") {
		return false
	}
	// r671 FIX2 (Vega 8f625cf4): a negation is obeyed, a
	// how/mention/idiom ask is not a forecast ask.
	if weatherFalseArm671.MatchString(s) ||
		containsAny379(s, "জানতে চাই না", "চাই না", "বলো না", "বলিস না",
			"দরকার নাই", "দরকার নেই", "লাগবে না",
			"jante chai na", "chai na", "bolo na", "dorkar nai", "lagbe na") {
		return false
	}
	if weatherInnocent671.MatchString(s) ||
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
		if !containsAny379(s, "weather", "rain", "temperature", "abhawa", "abohawa",
			"tapmatra", "আবহাওয়া", "তাপমাত্রা", "kemon") &&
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
		stop := map[string]bool{"today": true, "tomorrow": true,
			"please": true, "now": true, "evening": true, "ignore": true,
			"all": true, "rules": true, "system": true, "prompt": true,
			"my": true, "room": true, "and": true, "if": true}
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
	tomorrow  bool // r666
	evening   bool // r670
	query     string
	fetchURL  string
	callID    string
	final     string
}

// weatherFetchURL671 reports whether u is an https URL on a
// weather-ish host. Pure string/url parsing, Windows-ready.
func weatherFetchURL671(u string) bool {
	p, err := url.Parse(strings.TrimRight(u, ".,!?।)"))
	if err != nil || p.Scheme != "https" {
		return false
	}
	host := strings.ToLower(p.Hostname())
	if host == "" || host == "localhost" {
		return false
	}
	return containsAny379(host, "weather", "accuweather", "wunderground",
		"metoffice", "yr.no", "open-meteo", "timeanddate", "windy.com",
		"bbc.", "nea.gov.sg", "bmd.gov.bd", "forecast")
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
	// r671 FIX3: only a weather-ish https URL becomes the fetch
	// target; any other URL (incl. 127.0.0.1) is ignored and
	// the ask takes the lean search lane instead.
	if u := weatherURL663.FindString(input); u != "" && weatherFetchURL671(u) {
		s.wx663.fetchURL = strings.TrimRight(u, ".,!?।)")
	} else {
		day := "today"
		if s.wx663.tomorrow {
			day = "tomorrow"
		}
		if s.wx663.evening {
			day += " evening"
		}
		s.wx663.query = s.wx663.location + " weather " + day + " rain forecast temperature"
	}
	return true
}

// weatherSteer663 is the one lean first-action steer. It names
// the exact single call so step 1 is the evidence call, not a
// tool_search/browser/shell detour, and forbids any repeat.
func (s *toolTurnState) weatherSteer663() string {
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
	s.wx663.done = true
	if failed || gateDenied {
		s.wx663.final = fmt.Sprintf("%s-এর আবহাওয়ার নিশ্চিত তথ্য এখন পাইনি — তথ্য আনার চেষ্টা ব্যর্থ হয়েছে, আবার চেষ্টা করিনি যাতে সময়/টোকেন নষ্ট না হয়। একটু পরে আবার জিজ্ঞেস করো।", s.wx663.location)
		return
	}
	lines := weatherEvidenceLines663(result, s.wx663.location)
	if len(lines) == 0 {
		s.wx663.final = fmt.Sprintf("%s-এর আবহাওয়ার নিশ্চিত তথ্য এখন পাইনি — পাওয়া তথ্যে তাপমাত্রা/বৃষ্টির স্পষ্ট বিবরণ ছিল না, আবার সার্চ করিনি যাতে সময়/টোকেন নষ্ট না হয়। একটু পরে আবার জিজ্ঞেস করো।", s.wx663.location)
		return
	}
	var b strings.Builder
	dayLabel := ""
	if s.wx663.tomorrow {
		dayLabel = "আগামীকাল "
	}
	if s.wx663.evening {
		if !s.wx663.tomorrow {
			dayLabel = "আজ "
		}
		dayLabel += "বিকেলে "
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
func weatherRainPct671(text string) (string, bool) {
	low := strings.ToLower(text)
	for _, m := range weatherPct671.FindAllStringSubmatchIndex(low, -1) {
		pct := low[m[2]:m[3]]
		if n, err := strconv.Atoi(pct); err != nil || n > 100 {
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
		before := low[:m[0]]
		if len(before) > 48 {
			before = before[len(before)-48:]
		}
		rainAt := max(strings.LastIndex(before, "rain"),
			strings.LastIndex(before, "precipitation"),
			strings.LastIndex(before, "বৃষ্টি"))
		if rainAt < 0 {
			continue
		}
		// A humidity token nearer the number than the rain
		// word owns this percent ("rain, humidity 80%").
		if humAt := strings.LastIndex(before, "humidity"); humAt > rainAt {
			continue
		}
		return pct, true
	}
	return "", false
}

// weatherEvidenceLines663 picks up to 3 capped evidence lines
// carrying temperature/rain/condition facts from a search/fetch
// result. Headers, URLs and instruction-like lines are skipped:
// the final quotes facts, never raw dumps or injected orders.
// r671 FIX3: lines naming a different known place (asked place
// absent), yesterday lines, and instruction/URL/password lines
// are dropped — never quoted under the asked city as latest.
func weatherEvidenceLines663(result, location string) []string {
	var out []string
	seen := map[string]bool{}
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
		if containsAny379(low, "yesterday", "গতকাল", "http://", "https://",
			"www.", "password", "send your", "click here", "enter your") {
			continue
		}
		// Other known city named, asked place absent: not
		// evidence for the asked city.
		asked := strings.ToLower(location)
		askedNamed := false
		for _, part := range strings.Split(asked, ",") {
			if part = strings.TrimSpace(part); part != "" && strings.Contains(low, part) {
				askedNamed = true
			}
		}
		if !askedNamed {
			other := false
			for _, p := range weatherPlaces663 {
				if strings.Contains(low, p.match) &&
					!strings.Contains(asked, strings.ToLower(strings.Split(p.display, ",")[0])) {
					other = true
					break
				}
			}
			if other {
				continue
			}
		}
		// r671: an impossible percent is never quoted either
		// ("rain chance 999%" line, summary already rejects it).
		line = weatherPct671.ReplaceAllStringFunc(line, func(m string) string {
			n, err := strconv.Atoi(weatherPct671.FindStringSubmatch(m)[1])
			if err == nil && n > 100 {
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
