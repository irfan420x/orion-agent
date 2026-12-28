package core

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
	"github.com/irfan/orion/internal/tools"
)

// F20: weather is an ordinary provider decision. Orion must not arm a
// deterministic weather lane from the user's words: no mandatory/default
// city, no first-call rewrite, no extra-call stub, and no discarding a
// provider clarification question. The provider proposes structured tool
// arguments; Orion executes exactly those (subject to gate/budget).

type f20RecordingTool struct {
	name   string
	result string
	err    error
	mu     sync.Mutex
	args   []string
}

func (t *f20RecordingTool) Name() string        { return t.name }
func (t *f20RecordingTool) Description() string { return "fake " + t.name }
func (t *f20RecordingTool) RiskClass() permissions.Class {
	return permissions.ClassNetwork
}
func (t *f20RecordingTool) Definition() model.ToolDefinition {
	return model.ToolDefinition{Name: t.name, Description: t.Description(), Parameters: map[string]any{"type": "object"}}
}
func (t *f20RecordingTool) Execute(_ context.Context, args json.RawMessage) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.args = append(t.args, string(args))
	if t.err != nil {
		return "", t.err
	}
	return t.result, nil
}
func (t *f20RecordingTool) executedArgs() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]string(nil), t.args...)
}

func f20Agent(t *testing.T, prov *fakeProvider, searchErr error) (*Agent, *f20RecordingTool, *f20RecordingTool) {
	t.Helper()
	search := &f20RecordingTool{name: "web_search", result: fakeSearchResults, err: searchErr}
	fetch := &f20RecordingTool{name: "web_fetch", result: fakeFetchResult}
	reg := tools.NewRegistry()
	if err := reg.Register(search); err != nil {
		t.Fatalf("register web_search: %v", err)
	}
	if err := reg.Register(fetch); err != nil {
		t.Fatalf("register web_fetch: %v", err)
	}
	return newTestAgent(t, testConfig(20), prov, reg, newFakeStore()), search, fetch
}

func f20AssertNoWeatherSteer(t *testing.T, req model.ChatRequest) {
	t.Helper()
	for _, m := range req.Messages {
		if strings.Contains(m.Content, "Weather task") {
			t.Errorf("Orion injected a weather steer: %q", m.Content)
		}
	}
}

func TestF20ClarifyCityOneCall(t *testing.T) {
	var firstReq model.ChatRequest
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call == 1 {
			firstReq = req
		}
		return textResponse("Which city should I check?"), nil
	}}
	a, search, fetch := f20Agent(t, prov, nil)
	out, err := a.Run(context.Background(), "ajker abhawa kemon?")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out != "Which city should I check?" {
		t.Errorf("clarification = %q, want provider question verbatim", out)
	}
	if prov.calls() != 1 {
		t.Errorf("provider calls = %d, want 1", prov.calls())
	}
	if len(search.executedArgs()) != 0 || len(fetch.executedArgs()) != 0 {
		t.Errorf("tools executed search=%v fetch=%v, want none", search.executedArgs(), fetch.executedArgs())
	}
	f20AssertNoWeatherSteer(t, firstReq)
	if len(firstReq.Messages) == 0 || !strings.Contains(firstReq.Messages[0].Content, "place-dependent with none named/no approved location: ask, don't assume") {
		t.Error("system prompt must tell the provider to ask for a missing place instead of assuming one")
	}
}

func TestF20TranslateWeatherNoSearch(t *testing.T) {
	var firstReq model.ChatRequest
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call == 1 {
			firstReq = req
		}
		return textResponse("How is today's weather?"), nil
	}}
	a, search, fetch := f20Agent(t, prov, nil)
	out, err := a.Run(context.Background(), "আজকের আবহাওয়া বাক্যটা ইংরেজিতে অনুবাদ করো")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out != "How is today's weather?" {
		t.Errorf("translation = %q, want provider translation verbatim", out)
	}
	if prov.calls() != 1 {
		t.Errorf("provider calls = %d, want 1", prov.calls())
	}
	if len(search.executedArgs()) != 0 || len(fetch.executedArgs()) != 0 {
		t.Errorf("translation executed tools search=%v fetch=%v, want none", search.executedArgs(), fetch.executedArgs())
	}
	f20AssertNoWeatherSteer(t, firstReq)
}

func TestF20CumillaNotSingapore(t *testing.T) {
	wantArgs := `{"query":"Cumilla weather today","count":3}`
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call == 1 {
			return toolCallResponse("c1", "web_search", wantArgs), nil
		}
		return textResponse("Cumilla weather summary"), nil
	}}
	a, search, fetch := f20Agent(t, prov, nil)
	out, err := a.Run(context.Background(), "কুমিল্লার আজকের আবহাওয়া কেমন?")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out != "Cumilla weather summary" {
		t.Errorf("final = %q, want provider final", out)
	}
	got := search.executedArgs()
	if len(got) != 1 || got[0] != wantArgs {
		t.Errorf("executed search args = %v, want exactly [%s] (explicit place, unrewritten)", got, wantArgs)
	}
	if len(fetch.executedArgs()) != 0 {
		t.Errorf("fetch executed %v, want none (no substituted evidence call)", fetch.executedArgs())
	}
	for _, args := range append(got, fetch.executedArgs()...) {
		if strings.Contains(args, "Singapore") || strings.Contains(args, "Kaki Bukit") {
			t.Errorf("explicit Cumilla ask was substituted: %s", args)
		}
	}
}

func TestF20DhakaAndSingaporeBothKept(t *testing.T) {
	dhaka := `{"query":"Dhaka weather today","count":3}`
	singapore := `{"query":"Singapore weather today","count":3}`
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call == 1 {
			return &model.ChatResponse{Message: model.Message{Role: "assistant", ToolCalls: []model.ToolCall{
				{ID: "c1", Name: "web_search", Arguments: dhaka},
				{ID: "c2", Name: "web_search", Arguments: singapore},
			}}, FinishReason: "tool_calls"}, nil
		}
		return textResponse("Dhaka and Singapore weather summary"), nil
	}}
	a, search, _ := f20Agent(t, prov, nil)
	out, err := a.Run(context.Background(), "ঢাকা আর সিঙ্গাপুরের আজকের আবহাওয়া কেমন?")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out != "Dhaka and Singapore weather summary" {
		t.Errorf("final = %q, want provider final covering both", out)
	}
	got := search.executedArgs()
	if len(got) != 2 {
		t.Fatalf("executed search args = %v, want both cities kept", got)
	}
	joined := strings.Join(got, "\n")
	if !strings.Contains(joined, dhaka) || !strings.Contains(joined, singapore) {
		t.Errorf("executed search args = %v, want unrewritten Dhaka and Singapore calls", got)
	}
}

func TestF20WeatherFailureHonest(t *testing.T) {
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call == 1 {
			return toolCallResponse("c1", "web_search", `{"query":"Zzzville weather today","count":3}`), nil
		}
		return textResponse("I could not get verified weather data for Zzzville."), nil
	}}
	a, search, _ := f20Agent(t, prov, errors.New("backend down"))
	out, err := a.Run(context.Background(), "weather in Zzzville today")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out != "I could not get verified weather data for Zzzville." {
		t.Errorf("final = %q, want provider honest answer from the tool error", out)
	}
	if prov.calls() != 2 {
		t.Errorf("provider calls = %d, want 2 (error returned to provider, no deterministic final)", prov.calls())
	}
	if len(search.executedArgs()) != 1 {
		t.Errorf("search executions = %v, want the one proposed call", search.executedArgs())
	}
}
