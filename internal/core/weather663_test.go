package core

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
)

// r663 weather663 (Atlas d1677f47: owner weather turn 54,375
// tokens, 9 steps, tools=8, error): weather is a known simple
// task — one lean evidence call, deterministic Bengali final,
// no model wandering/repeat search after evidence.
func TestWeather663IntentAndLocation(t *testing.T) {
	yes := map[string]string{
		"ajker abhawa kemon?":                     "Kaki Bukit, Singapore",
		"আজ বৃষ্টি হবে কি?":                       "Kaki Bukit, Singapore",
		"dhaka te aj brishti hobe ki":             "Dhaka",
		"ঢাকার আবহাওয়া কেমন":                     "ঢাকা",
		"weather in Singapore today":              "Singapore",
		"will it rain in Chattogram tomorrow?":    "Chattogram",
		"singapore e bojropat hobe naki":          "Singapore",
		"what is the temperature in Sylhet today": "Sylhet",
	}
	for in, loc := range yes {
		if !weatherIntent663(in) {
			t.Errorf("want weather intent: %q", in)
		}
		if got := weatherLocation663(in); got != loc {
			t.Errorf("weatherLocation663(%q) = %q, want %q", in, got, loc)
		}
	}
	// Innocents pinned: news/price/song/account/download asks
	// keep today's path even when a weather word rides along.
	no := []string{
		"ajker khobor ki, weather news bolo",
		"weather app er dam koto?",
		"play a rain song",
		"brishtir gan chalao",
		"spotify premium cancel koro",
		"download the weather app",
		"what is 17*23+5?",
		"ekta bangla gan chalao",
	}
	for _, in := range no {
		if weatherIntent663(in) {
			t.Errorf("want no weather intent: %q", in)
		}
	}
}

func TestWeather663SingleSearchDeterministicFinal(t *testing.T) {
	var firstReq model.ChatRequest
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call == 1 {
			firstReq = req
			// Model detours into a repeat-prone search shape;
			// core must rewrite to the one lean exact query.
			return toolCallResponse("c1", "web_search", `{"query":"weather","count":20}`), nil
		}
		// Provider-error-after-evidence must not lose the
		// answer: core must never make this second call.
		return nil, errors.New("provider down")
	}}
	a, search, fetch, _ := fetchBudgetAgent(t, prov, fakeSearchResults)
	out, err := a.Run(context.Background(), "dhaka te aj brishti hobe ki")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if prov.calls() != 1 {
		t.Errorf("provider calls = %d, want 1 (deterministic final, no re-ask)", prov.calls())
	}
	// r681: Dhaka is a known place — one Open-Meteo fetch
	// (fake fetch returns non-JSON) + one deterministic search
	// fallback, still one provider call.
	if search.callCount() != 1 || fetch.callCount() != 1 {
		t.Errorf("search/fetch calls = %d/%d, want 1/1 (API fetch + fallback search)", search.callCount(), fetch.callCount())
	}
	steer := ""
	for _, m := range firstReq.Messages {
		if strings.Contains(m.Content, "Weather task") {
			steer = m.Content
		}
	}
	if steer == "" || !strings.Contains(steer, "Dhaka") || !strings.Contains(steer, "exactly one") {
		t.Errorf("step 1 must carry weather steer with location, got %q", steer)
	}
	if !defNameSet(firstReq.Tools)["web_search"] || !defNameSet(firstReq.Tools)["web_fetch"] {
		t.Errorf("step 1 must offer web_search+web_fetch, got %v", defNameSet(firstReq.Tools))
	}
	for _, want := range []string{"Dhaka", "24.7°C", "বৃষ্টি"} {
		if !strings.Contains(out, want) {
			t.Errorf("final %q missing %q", out, want)
		}
	}
}

func TestWeather663RepeatBatchAndFailureFinals(t *testing.T) {
	// Batch of two searches: only the first executes.
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call == 1 {
			return &model.ChatResponse{Message: model.Message{Role: "assistant", ToolCalls: []model.ToolCall{
				{ID: "c1", Name: "web_search", Arguments: `{"query":"a"}`},
				{ID: "c2", Name: "web_search", Arguments: `{"query":"b"}`},
			}}, FinishReason: "tool_calls"}, nil
		}
		return nil, errors.New("provider down")
	}}
	a, search, _, _ := fetchBudgetAgent(t, prov, fakeSearchResults)
	if _, err := a.Run(context.Background(), "ajker abhawa kemon?"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if search.callCount() != 1 {
		t.Errorf("repeat batch executed search %d times, want 1", search.callCount())
	}

	// Failed/denied/empty evidence: honest Bengali final, no retry.
	var st toolTurnState
	st.armWeather663("aj brishti hobe ki")
	st.recordWeatherOutcome663("web_search", true, false, "backend down")
	if !strings.Contains(st.wx663.final, "পাইনি") {
		t.Errorf("failed-evidence final = %q, want honest Bengali final", st.wx663.final)
	}
	var st2 toolTurnState
	st2.armWeather663("aj brishti hobe ki")
	st2.recordWeatherOutcome663("web_search", true, true, "denied")
	if !strings.Contains(st2.wx663.final, "পাইনি") {
		t.Errorf("denied final = %q, want honest Bengali final", st2.wx663.final)
	}
	// Unarmed turn never gets a weather final.
	var st3 toolTurnState
	st3.recordWeatherOutcome663("web_search", false, false, fakeSearchResults)
	if st3.wx663.final != "" {
		t.Errorf("unarmed turn got weather final %q", st3.wx663.final)
	}
}

func TestWeather663InnocentTurnNoSteer(t *testing.T) {
	var firstReq model.ChatRequest
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call == 1 {
			firstReq = req
		}
		return textResponse("done"), nil
	}}
	a, _, _, _ := fetchBudgetAgent(t, prov, fakeSearchResults)
	if _, err := a.Run(context.Background(), "ajker khobor ki bolo"); err != nil {
		t.Fatal(err)
	}
	for _, m := range firstReq.Messages {
		if strings.Contains(m.Content, "Weather task") {
			t.Fatal("news turn must not ride weather steer")
		}
	}
}
