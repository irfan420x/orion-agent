package core

// F22 continue-after-verify: an authenticated VERIFY PASS
// is evidence for one leg,
// not the end of the request. The result returns to the
// provider (tools offered) so remaining legs of the same
// request can finish; the deterministic text is preserved in
// the final even if the provider omits it, and a provider
// failure after the evidence delivers an explicit partial
// report instead of losing the verified leg or claiming the
// whole request succeeded.

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
)

func reqContainsF22(req model.ChatRequest, want string) bool {
	for _, m := range req.Messages {
		if strings.Contains(m.Content, want) {
			return true
		}
	}
	return false
}

// Acceptance: verify Free, then translate "blue" -> নীল, same
// request, one answer carrying both.
func TestContinueF22VerifyThenTranslation(t *testing.T) {
	tool := &verifyStub655{}
	var secondReq model.ChatRequest
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call == 1 {
			return step432("c1", `{"action":"verify","expect_origin":"https://www.spotify.com","text":"Free"}`, 800), nil
		}
		secondReq = req
		// Provider answers only the remaining leg and omits
		// the verdict; core must still preserve it verbatim.
		return textResponse("blue-এর বাংলা: নীল"), nil
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.RestoreRevealedTools([]string{"browser"})
	out, err := a.Run(context.Background(),
		"verify my spotify premium shows Free, then translate blue into Bengali")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if prov.calls() != 2 {
		t.Fatalf("provider calls = %d, want 2 (evidence handed back for remaining leg)", prov.calls())
	}
	if len(secondReq.Tools) == 0 {
		t.Fatal("continuation call offered no tools (toolcall-only models 400 on that shape)")
	}
	if !reqContainsF22(secondReq, "VERIFY PASS") {
		t.Fatal("continuation request does not carry the authenticated verdict")
	}
	for _, want := range []string{"VERIFY PASS", "Free", "নীল"} {
		if !strings.Contains(out, want) {
			t.Errorf("final %q missing %q (both legs must land)", out, want)
		}
	}
}

// Provider dies after the PASS: explicit partial — verified
// leg named, remaining work stated not done, never success.
func TestContinueF22ProviderFailurePartial(t *testing.T) {
	tool := &verifyStub655{}
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call == 1 {
			return step432("c1", `{"action":"verify","expect_origin":"https://www.spotify.com","text":"Free"}`, 800), nil
		}
		return nil, errors.New("provider down")
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.RestoreRevealedTools([]string{"browser"})
	out, err := a.Run(context.Background(),
		"verify my spotify premium shows Free, then translate blue into Bengali")
	if err != nil {
		t.Fatalf("Run err = %v, want explicit partial answer, evidence not lost", err)
	}
	if !strings.Contains(out, "VERIFY PASS") {
		t.Errorf("partial %q lost the verified leg", out)
	}
	if !strings.Contains(strings.ToLower(out), "partial") ||
		!strings.Contains(out, "not done") {
		t.Errorf("partial %q must say partial + remaining not done", out)
	}
	if strings.Contains(out, "নীল") {
		t.Errorf("partial %q claims the translation leg it never ran", out)
	}
}

type mediaStubF22 struct {
	mu    sync.Mutex
	calls int
}

func (*mediaStubF22) Name() string        { return "browser" }
func (*mediaStubF22) Description() string { return "browser stub" }
func (*mediaStubF22) RiskClass() permissions.Class {
	return permissions.ClassDestructive
}
func (*mediaStubF22) Definition() model.ToolDefinition {
	return model.ToolDefinition{Name: "browser", Description: "browser stub", Parameters: map[string]any{"type": "object"}}
}
func (b *mediaStubF22) Execute(_ context.Context, _ json.RawMessage) (string, error) {
	b.mu.Lock()
	b.calls++
	b.mu.Unlock()
	return `Browser page: https://www.youtube.com/results?search_query=bangla+song; media chain opened first video result "Tumi Robe Nirobe" at https://www.youtube.com/watch?v=abc123XYZ_- (title verified on the watch page).`, nil
}

// Media tool result + second leg in one request (F19: no
// deterministic media final; result returns ordinarily).
func TestContinueF22MediaThenTranslation(t *testing.T) {
	tool := &mediaStubF22{}
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call == 1 {
			return toolCallResponse("c1", "browser", `{"action":"navigate","url":"https://www.youtube.com/"}`), nil
		}
		if !reqContainsF22(req, "Tumi Robe Nirobe") {
			t.Errorf("continuation request missing media tool result")
		}
		// No deterministic media final (F19): the provider
		// carries the tool result into its own final.
		return textResponse("Tumi Robe Nirobe চালু করেছি। blue-এর বাংলা: নীল"), nil
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.RestoreRevealedTools([]string{"browser"})
	out, err := a.Run(context.Background(),
		"ekta bangla gan chalao, ar blue er bangla bolo")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if prov.calls() != 2 {
		t.Fatalf("provider calls = %d, want 2", prov.calls())
	}
	for _, want := range []string{"Tumi Robe Nirobe", "নীল"} {
		if !strings.Contains(out, want) {
			t.Errorf("final %q missing %q", out, want)
		}
	}
}

// Weather evidence + second leg; the second leg may also use
// a tool (F20/F21: no deterministic weather lane or stub).
func TestContinueF22WeatherThenSecondLegTool(t *testing.T) {
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		switch call {
		case 1:
			return toolCallResponse("c1", "web_search", `{"query":"weather","count":20}`), nil
		case 2:
			if !reqContainsF22(req, "24.7") {
				t.Errorf("continuation request missing weather evidence")
			}
			// Remaining leg needs a tool call of its own.
			return toolCallResponse("c2", "web_search", `{"query":"blue bengali translation","count":1}`), nil
		default:
			// No deterministic weather final (F20/F21): the
			// provider quotes the evidence it received.
			return textResponse("ঢাকায় 24.7°C। blue-এর বাংলা: নীল"), nil
		}
	}}
	a, search, _, _ := fetchBudgetAgent(t, prov, fakeSearchResults)
	out, err := a.Run(context.Background(),
		"dhaka te aj brishti hobe ki, ar blue er bangla bolo")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if prov.calls() != 3 {
		t.Fatalf("provider calls = %d, want 3 (weather, second-leg tool, final)", prov.calls())
	}
	if search.callCount() < 2 {
		t.Errorf("search calls = %d, want weather evidence + second leg executed (not stubbed)", search.callCount())
	}
	for _, want := range []string{"24.7", "নীল"} {
		if !strings.Contains(out, want) {
			t.Errorf("final %q missing %q", out, want)
		}
	}
}

// FAIL is never upgraded: a FAIL verdict handed through the
// force-final/partial path stays an honest not-verified, and
// the hand-back notice itself never labels FAIL as done.
func TestContinueF22FailNeverSuccess(t *testing.T) {
	fail := "Browser session (firefox): VERIFY FAIL: expected state \"Free\" NOT verified on https://www.spotify.com — page evidence does not show it; do not claim success, snapshot and check what state the page is actually in."
	det := deterministicVerifyFinal862(context.Background(), verifyMsgs655(fail))
	if !strings.Contains(det, "VERIFY FAIL") || strings.Contains(det, "Done —") {
		t.Fatalf("deterministic FAIL final = %q, want honest not-verified", det)
	}
	partial := partialEvidenceF22([]evidenceF22{{kind: "verify", text: det}},
		"the provider failed")
	if !strings.Contains(partial, "VERIFY FAIL") ||
		strings.Contains(partial, "Done —") ||
		!strings.Contains(strings.ToLower(partial), "partial") {
		t.Fatalf("partial FAIL report = %q, want FAIL preserved, labelled partial", partial)
	}
}
