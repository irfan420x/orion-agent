package app

import (
	"context"
	"testing"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/subagent"
)

// Irfan 2027-01-01: subagent budget must not stop work — advisory only.
func TestRoleBudgetAdvisoryNeverStopsChild(t *testing.T) {
	cfg := roleTestConfig(t)
	prov := &scriptedProvider{name: "child", chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		return &model.ChatResponse{
			Message:      model.Message{Role: "assistant", Content: "spending"},
			FinishReason: "stop",
			Usage:        model.Usage{PromptTokens: 150, CompletionTokens: 50, TotalTokens: 200},
		}, nil
	}}
	a := &App{Config: cfg, Provider: prov}
	role := &subagent.RoleSpec{Role: "research", Prompt: "p", Tools: []string{"file_read"}, WriteScopes: []string{t.TempDir()}, BudgetTokens: 50, MaxSteps: 5}
	out, usage, err := a.newRoleExecutor()(context.Background(), "spend", role)
	if err != nil {
		t.Fatalf("role executor err = %v, want nil (budget is advisory, never a stop)", err)
	}
	if out != "spending" || usage.Tokens != 200 {
		t.Errorf("out=%q usage=%d, want spending/200", out, usage.Tokens)
	}
}
