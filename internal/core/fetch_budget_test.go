package core

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
	"github.com/irfan/orion/internal/tools"
)

// M-C8 (P2-9): fewer steps — answer from search when sufficient.
// The Dhaka weather turn took 6 steps (search + repeated fetches)
// because nothing told the model to stop once snippets answered,
// and nothing bounded follow-up fetches. These tests pin both
// levers: the core-prompt guidance and the per-turn fetch budget.

// countingWebTool is a fake web_search/web_fetch that records how
// many times it actually executed and returns a canned result.
type countingWebTool struct {
	name   string
	result string
	mu     sync.Mutex
	calls  int
}

func (t *countingWebTool) Name() string        { return t.name }
func (t *countingWebTool) Description() string { return "fake " + t.name }
func (t *countingWebTool) RiskClass() permissions.Class {
	return permissions.ClassNetwork
}
func (t *countingWebTool) Definition() model.ToolDefinition {
	return model.ToolDefinition{Name: t.name, Description: t.Description(), Parameters: map[string]any{"type": "object"}}
}
func (t *countingWebTool) Execute(_ context.Context, _ json.RawMessage) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.calls++
	return t.result, nil
}
func (t *countingWebTool) callCount() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.calls
}

const fakeSearchResults = "Search results for \"dhaka weather\":\n\n1. Dhaka Weather\n   https://example.com/weather\n   Dhaka 24.7°C, clear, rain 0%.\n"
const fakeFetchResult = "Dhaka weather page: 24.7°C, clear skies, rain chance 0%."

// scriptedCalls returns a provider that issues the given tool calls
// one per step, then answers.
func scriptedCalls(calls ...[2]string) *fakeProvider {
	return &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call <= len(calls) {
			c := calls[call-1]
			return toolCallResponse(fmt.Sprintf("call-%d", call), c[0], c[1]), nil
		}
		return textResponse("final answer"), nil
	}}
}

func fetchBudgetAgent(t *testing.T, prov *fakeProvider, searchResult string) (*Agent, *countingWebTool, *countingWebTool, *fakeStore) {
	t.Helper()
	search := &countingWebTool{name: "web_search", result: searchResult}
	fetch := &countingWebTool{name: "web_fetch", result: fakeFetchResult}
	reg := tools.NewRegistry()
	if err := reg.Register(search); err != nil {
		t.Fatalf("register web_search: %v", err)
	}
	if err := reg.Register(fetch); err != nil {
		t.Fatalf("register web_fetch: %v", err)
	}
	mem := newFakeStore()
	a := newTestAgent(t, testConfig(20), prov, reg, mem)
	return a, search, fetch, mem
}

func toolMessages(mem *fakeStore) []string {
	var out []string
	for _, m := range mem.allMessages() {
		if m.Role == "tool" {
			out = append(out, m.Content)
		}
	}
	return out
}

func fetchArgs(n int) string {
	return fmt.Sprintf(`{"url":"https://example.com/page-%d"}`, n)
}

func TestSystemPromptAnswerFromSearchGuidance(t *testing.T) {
	a := newTestAgent(t, testConfig(5), &fakeProvider{}, tools.NewRegistry(), newFakeStore())
	p := a.SystemPrompt()
	for _, want := range []string{
		"snippets often already answer",
		"answer directly without fetching",
		"only when the snippets are insufficient or contradict",
		"one good fetch over several speculative ones",
	} {
		if !strings.Contains(p, want) {
			t.Errorf("SystemPrompt missing answer-from-search guidance %q", want)
		}
	}
}

// After a search that returned usable results, at most 2 follow-up
// fetches execute per turn; further attempts get a graceful
// budget result (not an error) and the turn still completes.
func TestFetchBudgetCapsFollowUpFetchesAfterSearch(t *testing.T) {
	prov := scriptedCalls(
		[2]string{"web_search", `{"query":"dhaka weather"}`},
		[2]string{"web_fetch", fetchArgs(1)},
		[2]string{"web_fetch", fetchArgs(2)},
		[2]string{"web_fetch", fetchArgs(3)},
		[2]string{"web_fetch", fetchArgs(4)},
	)
	a, _, fetch, mem := fetchBudgetAgent(t, prov, fakeSearchResults)
	out, err := a.Run(context.Background(), "dhaka niye research kore page gula compare koro") // r663: non-weather vehicle (weather is single-call deterministic now)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out != "final answer" {
		t.Errorf("answer = %q, want final answer (turn must complete gracefully)", out)
	}
	if got := fetch.callCount(); got != 2 {
		t.Errorf("web_fetch executed %d times after a usable search, want cap of 2", got)
	}
	budgetMsgs := 0
	for _, m := range toolMessages(mem) {
		if strings.Contains(m, "fetch budget reached") {
			budgetMsgs++
			if strings.HasPrefix(m, "Error") {
				t.Errorf("budget result must not be an error (the prompt tells the model to retry failures another way): %q", m)
			}
			if !strings.Contains(m, "Answer now from") {
				t.Errorf("budget result must tell the model to answer from what it has: %q", m)
			}
		}
	}
	if budgetMsgs != 2 {
		t.Errorf("got %d fetch-budget results, want 2 (one per blocked attempt)", budgetMsgs)
	}
}

// Under the cap, behaviour is unchanged: search + one fetch both run.
func TestFetchBudgetUnderCapUnchanged(t *testing.T) {
	prov := scriptedCalls(
		[2]string{"web_search", `{"query":"dhaka weather"}`},
		[2]string{"web_fetch", fetchArgs(1)},
	)
	a, search, fetch, mem := fetchBudgetAgent(t, prov, fakeSearchResults)
	if _, err := a.Run(context.Background(), "research this topic"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if search.callCount() != 1 || fetch.callCount() != 1 {
		t.Errorf("search=%d fetch=%d, want 1/1", search.callCount(), fetch.callCount())
	}
	for _, m := range toolMessages(mem) {
		if strings.Contains(m, "fetch budget reached") {
			t.Errorf("unexpected budget result under cap: %q", m)
		}
	}
}

// Explicit multi-page reading (user gave the pages; no search this
// turn) keeps a wider budget: 6 fetches execute, the 7th is the
// graceful budget result, so a real research task is chunked across
// turns, never errored.
func TestFetchBudgetDirectMultiFetchAllowance(t *testing.T) {
	var calls [][2]string
	for i := 1; i <= 7; i++ {
		calls = append(calls, [2]string{"web_fetch", fetchArgs(i)})
	}
	prov := scriptedCalls(calls...)
	a, _, fetch, mem := fetchBudgetAgent(t, prov, fakeSearchResults)
	out, err := a.Run(context.Background(), "read these seven pages and compare them")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out != "final answer" {
		t.Errorf("answer = %q, want final answer", out)
	}
	if got := fetch.callCount(); got != 6 {
		t.Errorf("direct web_fetch executed %d times, want allowance of 6", got)
	}
	found := false
	for _, m := range toolMessages(mem) {
		if strings.Contains(m, "fetch budget reached") {
			found = true
			if !strings.Contains(m, "continue") {
				t.Errorf("budget result must offer continuation next turn: %q", m)
			}
		}
	}
	if !found {
		t.Error("7th direct fetch produced no fetch-budget result")
	}
}

// Paging a stored fetch (fetch_id + offset, no network) is exempt:
// reading the rest of a page already fetched is not a new fetch.
func TestFetchBudgetPagingExempt(t *testing.T) {
	prov := scriptedCalls(
		[2]string{"web_search", `{"query":"dhaka weather"}`},
		[2]string{"web_fetch", fetchArgs(1)},
		[2]string{"web_fetch", `{"fetch_id":"abc","offset":8000}`},
		[2]string{"web_fetch", `{"fetch_id":"abc","offset":16000}`},
		[2]string{"web_fetch", `{"fetch_id":"abc","offset":24000}`},
	)
	a, _, fetch, mem := fetchBudgetAgent(t, prov, fakeSearchResults)
	if _, err := a.Run(context.Background(), "research this topic in depth"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := fetch.callCount(); got != 4 {
		t.Errorf("web_fetch executed %d times, want 4 (1 url fetch + 3 paging calls exempt)", got)
	}
	for _, m := range toolMessages(mem) {
		if strings.Contains(m, "fetch budget reached") {
			t.Errorf("paging must not hit the fetch budget: %q", m)
		}
	}
}

// A search that returned nothing usable does not tighten the
// budget: the model may still fetch pages directly to find an answer.
func TestFetchBudgetEmptySearchDoesNotTighten(t *testing.T) {
	prov := scriptedCalls(
		[2]string{"web_search", `{"query":"obscure thing"}`},
		[2]string{"web_fetch", fetchArgs(1)},
		[2]string{"web_fetch", fetchArgs(2)},
		[2]string{"web_fetch", fetchArgs(3)},
	)
	a, _, fetch, _ := fetchBudgetAgent(t, prov, `No results found for "obscure thing".`)
	if _, err := a.Run(context.Background(), "obscure thing?"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := fetch.callCount(); got != 3 {
		t.Errorf("web_fetch executed %d times after an empty search, want 3 (direct allowance)", got)
	}
}
