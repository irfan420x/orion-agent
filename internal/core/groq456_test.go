package core

// r456 lane A groq456 (Atlas 83f1a24 groq login FAIL 39166 tok,
// repeat navigate dedup, title NOT verified; DDG 3x PASS same
// deploy): an open-only/login-verify turn extracts no chain legs
// (secret/login by design), so cf.chainDone never sets and
// detfinal454 never fires. The model repeats the plain navigate
// with the verified Title already in hand, the r400
// navdedup-recovery grant (built for undone click/type legs)
// burns another prompt, and the turn dies on the ceiling/loop
// guard with no clean title answer. Fix: recovery grant only
// when armed legs are undone or no Title evidence yet, and the
// detfinal gate also covers simple-flow turns with no legs
// pending. No credential typing is involved anywhere here.

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
)

type groqStub456 struct {
	mu    sync.Mutex
	calls int
	title bool
}

func (*groqStub456) Name() string        { return "browser" }
func (*groqStub456) Description() string { return "browser stub" }
func (*groqStub456) RiskClass() permissions.Class {
	return permissions.ClassDestructive
}
func (*groqStub456) Definition() model.ToolDefinition {
	return model.ToolDefinition{Name: "browser", Description: "browser stub", Parameters: map[string]any{"type": "object"}}
}
func (b *groqStub456) Execute(_ context.Context, _ json.RawMessage) (string, error) {
	b.mu.Lock()
	b.calls++
	b.mu.Unlock()
	if !b.title {
		return "Browser session (firefox): navigated.\nPage: https://console.groq.com/login\n[withheld: page text]", nil
	}
	return "Browser session (firefox): navigated to https://console.groq.com/login\n" +
		"Page: https://console.groq.com/login\n" +
		"Title: GroqCloud\n\n[withheld: page text]", nil
}

const groqInput456 = "open https://console.groq.com/login in the browser and verify the login page loaded"
const groqNav456 = `{"action":"navigate","url":"https://console.groq.com/login"}`

// Live shape: plain navigate succeeds (Title in hand), model
// repeats the identical plain navigate (dedup stub), repeats
// again. Want: deterministic verified-Title final, zero
// tool-free provider call, no third provider prompt burned.
func TestGroq456RepeatNavigateTitleDelivered(t *testing.T) {
	tool := &groqStub456{title: true}
	toolFreeCalls := 0
	providerCalls := 0
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		providerCalls = call
		if len(req.Tools) == 0 {
			toolFreeCalls++
			return nil, fmt.Errorf("or-free: request failed with status 400: The toolcall model requires a non-empty 'tools' array; it can only respond with a tool choice")
		}
		return step432(fmt.Sprintf("c%d", call), groqNav456, 8000), nil
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.RestoreRevealedTools([]string{"browser"})
	out, err := a.Run(context.Background(), groqInput456)
	if err != nil {
		t.Fatalf("groq task err = %v, want deterministic clean answer", err)
	}
	if !strings.Contains(out, "Title: GroqCloud") {
		t.Fatalf("groq out = %q, want verified Title in answer", out)
	}
	if toolFreeCalls != 0 {
		t.Fatalf("tool-free provider calls = %d, want 0 (no coin flip)", toolFreeCalls)
	}
	if providerCalls > 2 {
		t.Fatalf("provider calls = %d, want <=2 (no recovery prompt burned with Title in hand)", providerCalls)
	}
}

// Innocent: no verified Title in evidence — the recovery grant
// still runs and the model's own final answer stands.
func TestGroq456NoTitleKeepsRecoveryAndModelFinal(t *testing.T) {
	tool := &groqStub456{title: false}
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call <= 2 {
			return step432(fmt.Sprintf("c%d", call), groqNav456, 8000), nil
		}
		return final432("login page loaded, title unknown", 8000), nil
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.RestoreRevealedTools([]string{"browser"})
	out, err := a.Run(context.Background(), groqInput456)
	if err != nil || out != "login page loaded, title unknown" {
		t.Fatalf("no-title groq task = %q, %v; want model final unchanged", out, err)
	}
}
