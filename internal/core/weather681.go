package core

// r681 weather681 (Atlas c0dcbd0c): live weather turns cost
// 24,823 / 26,330 tokens with side=17,003 IDENTICAL twice;
// main turn was 2 steps, tools=1, ~7-8k prompt.
//
// Root cause (traced, red-reproduced): the deterministic
// weather lane armed only AFTER the side-call legs in run() —
// maybeAutoCompact (compaction side call) and recallTypedFor
// (memory-selector side call, every turn with typed memories)
// ran before armWeather663, and noteTurnCompleted could launch
// background extraction whose usage folds into the next turn.
// Of the three side tasks, only the selector fires every turn
// with an identical prompt for an identical ask+manifest
// (extraction is threshold-gated, compaction episodic), which
// matches side=17,003 twice. The deterministic final never
// needed any of them: step 1's call is rewritten anyway and
// the final is built in code.
//
// Fix: weatherIntent663 is evaluated once early in run();
// on a deterministic weather turn compaction, typed recall
// (selector) and extraction counting are skipped/deferred to
// the next non-weather turn, so side=0 by construction for
// work this turn initiates. (Side usage already accumulated
// from a PREVIOUS turn's late extraction still folds in
// honestly — accounting is never dropped.)
//
// Evidence: known places carry coordinates, so the one
// evidence call is a web_fetch of the Open-Meteo forecast API
// (no key) and the deterministic Bengali final states real
// °C / rain % / mm. Unknown named places keep the lean
// web_search lane (no invented coordinates; a geocoding leg
// would cost a second provider step). An API fetch that
// fails or returns unusable JSON falls back to exactly one
// deterministic web_search executed through the normal tool
// batch (gate included) at the step boundary — no extra
// provider call, ≤3 calls total. A gate denial never falls
// back: the owner's no is not routed around.
//
// Pure core (strings/json/fmt only, Windows-ready).

import (
	"encoding/json"
	"fmt"
	"strings"
)

// weatherCoords681 maps weatherPlaces663 display names (EN and
// BN) to coordinates for the Open-Meteo lane.
var weatherCoords681 = map[string][2]float64{
	"Kaki Bukit, Singapore": {1.334, 103.909},
	"Singapore":             {1.3521, 103.8198},
	"Kuala Lumpur":          {3.139, 101.687},
	"Cox's Bazar":           {21.427, 92.005},
	"Chattogram":            {22.357, 91.783},
	"Mymensingh":            {24.747, 90.420},
	"Narayanganj":           {23.623, 90.500},
	"Rajshahi":              {24.374, 88.604},
	"Barishal":              {22.701, 90.354},
	"Rangpur":               {25.744, 89.275},
	"Sherpur":               {25.020, 90.015},
	"Gazipur":               {23.999, 90.420},
	"Khulna":                {22.845, 89.540},
	"Sylhet":                {24.904, 91.869},
	"Cumilla":               {23.461, 91.185},
	"Dhaka":                 {23.810, 90.412},
	"Bedok, Singapore":      {1.324, 103.930},
	"Tampines, Singapore":   {1.349, 103.957},
	"Jurong, Singapore":     {1.332, 103.743},
	"Woodlands, Singapore":  {1.438, 103.789},
	"Yishun, Singapore":     {1.430, 103.835},
	"Sengkang, Singapore":   {1.386, 103.892},
	"Punggol, Singapore":    {1.405, 103.902},
	"Clementi, Singapore":   {1.316, 103.765},
	"Geylang, Singapore":    {1.320, 103.892},
	"Kallang, Singapore":    {1.310, 103.865},
	"Queenstown, Singapore": {1.294, 103.806},
	"Hougang, Singapore":    {1.371, 103.893},
	"Serangoon, Singapore":  {1.355, 103.868},
	"Bishan, Singapore":     {1.352, 103.836},
	"Sentosa, Singapore":    {1.249, 103.830},
	"Orchard, Singapore":    {1.304, 103.832},
	"ঢাকা":                  {23.810, 90.412},
	"চট্টগ্রাম":             {22.357, 91.783},
	"খুলনা":                 {22.845, 89.540},
	"রাজশাহী":               {24.374, 88.604},
	"সিলেট":                 {24.904, 91.869},
	"বরিশাল":                {22.701, 90.354},
	"রংপুর":                 {25.744, 89.275},
	"ময়মনসিংহ":             {24.747, 90.420},
	"শেরপুর":                {25.020, 90.015},
	"সিঙ্গাপুর":             {1.3521, 103.8198},
}

// weatherDayIndex681 is the daily-array index for the asked
// day: today 0, tomorrow 1, parshu 2, next week 7.
func (s *toolTurnState) weatherDayIndex681() int {
	switch {
	case s.wx663.dayQuery == "next week":
		return 7
	case s.wx663.dayQuery == "day after tomorrow":
		return 2
	case s.wx663.tomorrow:
		return 1
	}
	return 0
}

// weatherAPIURL681 builds the lean Open-Meteo forecast URL for
// a known place, or "" when the place has no coordinates
// (search lane). forecast_days covers exactly the asked day.
func (s *toolTurnState) weatherAPIURL681() string {
	// r864 wxwknd864: no single daily index is "the weekend";
	// dayIndex fell through to 0, quoting today's numbers
	// under the সপ্তাহান্তে label. Weekend asks take the one
	// lean web_search instead (query carries "weekend",
	// evidence day-class weekend enforced by weather691/699).
	// r876 wxweekday876: same for a named weekday — no daily
	// index is "Friday" without date math, so weekday asks
	// take the lean search lane too.
	if s.wx663.dayQuery != "" && s.wx663.dayQuery != "day after tomorrow" &&
		s.wx663.dayQuery != "next week" {
		return ""
	}
	c, ok := weatherCoords681[s.wx663.location]
	if !ok {
		return ""
	}
	return fmt.Sprintf("https://api.open-meteo.com/v1/forecast?latitude=%g&longitude=%g"+
		"&current=temperature_2m,relative_humidity_2m,apparent_temperature,weather_code,wind_speed_10m"+
		"&daily=weather_code,temperature_2m_max,temperature_2m_min,precipitation_probability_max,precipitation_sum"+
		"&timezone=auto&forecast_days=%d", c[0], c[1], s.weatherDayIndex681()+1)
}

type weatherAPI681 struct {
	Current *struct {
		Temperature *float64 `json:"temperature_2m"`
		Humidity    *float64 `json:"relative_humidity_2m"`
		Apparent    *float64 `json:"apparent_temperature"`
		Code        *int     `json:"weather_code"`
		Wind        *float64 `json:"wind_speed_10m"`
	} `json:"current"`
	Daily *struct {
		Code    []*int     `json:"weather_code"`
		TempMax []*float64 `json:"temperature_2m_max"`
		TempMin []*float64 `json:"temperature_2m_min"`
		RainPct []*float64 `json:"precipitation_probability_max"`
		RainSum []*float64 `json:"precipitation_sum"`
	} `json:"daily"`
}

// weatherConditionBN681 maps WMO weather codes to Bengali.
// Unknown codes state no condition rather than guessing.
func weatherConditionBN681(code int) string {
	switch {
	case code == 0:
		return "পরিষ্কার আকাশ"
	case code == 1 || code == 2:
		return "আংশিক মেঘলা"
	case code == 3:
		return "মেঘলা"
	case code == 45 || code == 48:
		return "কুয়াশা"
	case code == 51 || code == 53 || code == 55:
		return "হালকা গুঁড়ি বৃষ্টি"
	case code == 56 || code == 57 || code == 66 || code == 67:
		return "হিম বৃষ্টি"
	case code == 61:
		return "হালকা বৃষ্টি"
	case code == 63:
		return "বৃষ্টি"
	case code == 65:
		return "ভারী বৃষ্টি"
	case code == 71 || code == 73 || code == 75 || code == 77 || code == 85 || code == 86:
		return "তুষারপাত"
	case code == 80 || code == 81:
		return "বৃষ্টির ঝাপটা"
	case code == 82:
		return "ভারী বৃষ্টির ঝাপটা"
	case code == 95:
		return "বজ্রপাতসহ বৃষ্টি"
	case code == 96 || code == 99:
		return "শিলাবৃষ্টিসহ বজ্রপাত"
	}
	return ""
}

func weatherNumOK681(v *float64, lo, hi float64) bool {
	return v != nil && *v >= lo && *v <= hi
}

// weatherAPIFinal681 parses an Open-Meteo result (web_fetch
// may prefix headers; the JSON object is located, not assumed
// at offset 0) into the deterministic Bengali final with real
// numbers. ok=false on any unusable payload — the caller
// falls back to search evidence, never invents a number.
func (s *toolTurnState) weatherAPIFinal681(result string) (string, bool) {
	at := strings.Index(result, "{")
	if at < 0 {
		return "", false
	}
	var api weatherAPI681
	if err := json.NewDecoder(strings.NewReader(result[at:])).Decode(&api); err != nil {
		return "", false
	}
	idx := s.weatherDayIndex681()
	if api.Daily == nil || idx >= len(api.Daily.TempMax) || idx >= len(api.Daily.TempMin) ||
		!weatherNumOK681(api.Daily.TempMax[idx], -60, 60) ||
		!weatherNumOK681(api.Daily.TempMin[idx], -60, 60) {
		return "", false
	}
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
	var b strings.Builder
	fmt.Fprintf(&b, "🌦️ %s%s-এর আবহাওয়া (Open-Meteo, সর্বশেষ তথ্য):", dayLabel, s.wx663.location)
	if idx == 0 && api.Current != nil && weatherNumOK681(api.Current.Temperature, -60, 60) {
		fmt.Fprintf(&b, "\n• এখন %.1f°C", *api.Current.Temperature)
		if weatherNumOK681(api.Current.Apparent, -60, 60) {
			fmt.Fprintf(&b, " (অনুভূত %.1f°C)", *api.Current.Apparent)
		}
		if weatherNumOK681(api.Current.Humidity, 0, 100) {
			fmt.Fprintf(&b, ", আর্দ্রতা %.0f%%", *api.Current.Humidity)
		}
		if weatherNumOK681(api.Current.Wind, 0, 400) {
			fmt.Fprintf(&b, ", বাতাস %.0f km/h", *api.Current.Wind)
		}
		if api.Current.Code != nil {
			if cond := weatherConditionBN681(*api.Current.Code); cond != "" {
				b.WriteString(" — " + cond)
			}
		}
	}
	dayWord := "আজ"
	if idx > 0 {
		dayWord = "সেদিন"
	}
	fmt.Fprintf(&b, "\n• %s সর্বোচ্চ %.1f°C, সর্বনিম্ন %.1f°C",
		dayWord, *api.Daily.TempMax[idx], *api.Daily.TempMin[idx])
	if idx < len(api.Daily.Code) && api.Daily.Code[idx] != nil && idx != 0 {
		if cond := weatherConditionBN681(*api.Daily.Code[idx]); cond != "" {
			b.WriteString(" — " + cond)
		}
	}
	rainLine := ""
	if idx < len(api.Daily.RainPct) && weatherNumOK681(api.Daily.RainPct[idx], 0, 100) {
		rainLine = fmt.Sprintf("বৃষ্টির সম্ভাবনা সর্বোচ্চ %.0f%%", *api.Daily.RainPct[idx])
	}
	if idx < len(api.Daily.RainSum) && weatherNumOK681(api.Daily.RainSum[idx], 0, 500) {
		if rainLine != "" {
			rainLine += ", "
		}
		rainLine += fmt.Sprintf("বৃষ্টিপাত ~%.1f mm", *api.Daily.RainSum[idx])
	}
	if rainLine != "" {
		b.WriteString("\n• " + rainLine)
	} else if s.wx663.rainFocus {
		b.WriteString("\nবৃষ্টির নির্দিষ্ট সম্ভাবনা এই তথ্যে পাইনি।")
	}
	return b.String(), true
}

// weatherFallbackArgs681 is the one lean fallback search call.
func (s *toolTurnState) weatherFallbackArgs681() string {
	args, err := json.Marshal(map[string]any{"query": s.wx663.query, "count": 3})
	if err != nil {
		return `{"query":"weather today","count":3}`
	}
	return string(args)
}
