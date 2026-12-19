package core

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
)

// r681 weather681 (Atlas c0dcbd0c): side=17,003 twice on live
// weather turns + snippet-only answers. Deterministic weather
// turns must make zero side calls (selector/compaction/
// extraction) and evidence must be Open-Meteo real numbers,
// with one deterministic search fallback when the API fetch
// fails — provider step 1 + fetch (+ fallback search) only.

const weather681APIJSON = `{"latitude":23.81,"longitude":90.41,"timezone":"Asia/Dhaka","current":{"time":"2026-12-19T18:00","temperature_2m":27.4,"relative_humidity_2m":68,"apparent_temperature":29.1,"weather_code":2,"wind_speed_10m":11.2},"daily":{"time":["2026-12-19","2026-12-20"],"weather_code":[61,2],"temperature_2m_max":[29.0,28.5],"temperature_2m_min":[21.0,20.5],"precipitation_probability_max":[70,20],"precipitation_sum":[3.2,0.0]}}`

func TestWeather681OpenMeteoRewriteAndFinal(t *testing.T) {
	// Default place (Kaki Bukit) arms the API lane, not search.
	s := &toolTurnState{}
	if !s.armWeather663("ajker abhawa kemon?") {
		t.Fatal("default weather ask not armed")
	}
	name, args, ok := s.rewriteWeather663("c1")
	if !ok || name != "web_fetch" || !strings.Contains(args, "api.open-meteo.com/v1/forecast") ||
		!strings.Contains(args, "latitude=1.334") || !strings.Contains(args, "longitude=103.909") {
		t.Errorf("rewrite = %q %q ok=%v, want Open-Meteo fetch for Kaki Bukit coords", name, args, ok)
	}
	if steer := s.weatherSteer663(); !strings.Contains(steer, "web_fetch") || !strings.Contains(steer, "open-meteo") {
		t.Errorf("steer %q must name the one Open-Meteo fetch", steer)
	}
	// Today final: real current + daily numbers, Bengali.
	s.recordWeatherOutcome663("web_fetch", false, false, weather681APIJSON)
	for _, want := range []string{"Kaki Bukit", "27.4°C", "আর্দ্রতা 68%", "বৃষ্টির সম্ভাবনা", "70%", "3.2 mm", "Open-Meteo"} {
		if !strings.Contains(s.wx663.final, want) {
			t.Errorf("today final %q missing %q", s.wx663.final, want)
		}
	}
	// Tomorrow final uses daily[1], not current/today numbers.
	st := &toolTurnState{}
	if !st.armWeather663("kalke Dhaka te brishti hobe ki") {
		t.Fatal("tomorrow Dhaka ask not armed")
	}
	_, args, _ = st.rewriteWeather663("c1")
	if !strings.Contains(args, "latitude=23.81") {
		t.Errorf("Dhaka rewrite args %q want Dhaka coords", args)
	}
	st.recordWeatherOutcome663("web_fetch", false, false, weather681APIJSON)
	for _, want := range []string{"আগামীকাল", "Dhaka", "28.5°C", "20%"} {
		if !strings.Contains(st.wx663.final, want) {
			t.Errorf("tomorrow final %q missing %q", st.wx663.final, want)
		}
	}
	if strings.Contains(st.wx663.final, "27.4") || strings.Contains(st.wx663.final, "70%") {
		t.Errorf("tomorrow final %q leaked today/current numbers", st.wx663.final)
	}
	// Unknown named place keeps the search lane (no invented coords).
	su := &toolTurnState{}
	if !su.armWeather663("weather in zzzville today") {
		t.Fatal("unknown-place ask not armed")
	}
	name, args, ok = su.rewriteWeather663("c1")
	if !ok || name != "web_search" || !strings.Contains(args, "zzzville") {
		t.Errorf("unknown-place rewrite = %q %q, want lean search fallback", name, args)
	}
}

func TestWeather681NoSideCallsAndSearchFallback(t *testing.T) {
	// Run-level: typed memories exist (selector would fire on a
	// normal turn), provider detours, API fetch returns
	// non-JSON (parse fail) — exactly one deterministic search
	// fallback, zero selector calls, one provider call.
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call == 1 {
			return toolCallResponse("c1", "web_search", `{"query":"weather","count":20}`), nil
		}
		return nil, errors.New("provider down")
	}}
	a, search, fetch, _ := fetchBudgetAgent(t, prov, fakeSearchResults)
	a.SetTypedMemorySource(&fakeTypedSource{memories: selector250Memories()})
	selectorCalls := 0
	a.SetMemorySelector(func(ctx context.Context, manifest []TypedMemory, input string, recentTools []string, surfaced []string) ([]string, error) {
		selectorCalls++
		return []string{"deploy-notes"}, nil
	})
	out, err := a.Run(context.Background(), "dhaka te aj brishti hobe ki")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if selectorCalls != 0 {
		t.Errorf("selector side calls = %d, want 0 on deterministic weather turn", selectorCalls)
	}
	if prov.calls() != 1 {
		t.Errorf("provider calls = %d, want 1", prov.calls())
	}
	if fetch.callCount() != 1 || search.callCount() != 1 {
		t.Errorf("fetch/search = %d/%d, want 1 API fetch + 1 fallback search", fetch.callCount(), search.callCount())
	}
	for _, want := range []string{"Dhaka", "24.7°C", "বৃষ্টি"} {
		if !strings.Contains(out, want) {
			t.Errorf("fallback final %q missing %q", out, want)
		}
	}
	// Gate denial on the API fetch: no search fallback (the
	// owner's no is not routed around), honest final.
	sg := &toolTurnState{}
	sg.armWeather663("aj brishti hobe ki")
	sg.recordWeatherOutcome663("web_fetch", true, true, "denied")
	if !strings.Contains(sg.wx663.final, "পাইনি") {
		t.Errorf("gate-denied final = %q, want honest final, no fallback", sg.wx663.final)
	}
}
