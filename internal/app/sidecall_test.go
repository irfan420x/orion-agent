// M-H5: manual /compress is a mechanical side call — with a
// side tier configured on the agent it summarises there first
// and escalates once to the main provider on a degenerate
// summary; both attempts are metered to the budget sink.
package app

import (
	"context"
	"testing"

	"github.com/irfan/orion/internal/budget"
	"github.com/irfan/orion/internal/config"
	"github.com/irfan/orion/internal/model"
)

type sideCompressFake struct {
	reply string
	usage model.Usage
	calls int
	name  string // provider name; "" = "fake"
	model string // ModelName for same-route tests
}

func (f *sideCompressFake) Name() string {
	if f.name != "" {
		return f.name
	}
	return "fake"
}
func (f *sideCompressFake) ModelName() string { return f.model }
func (f *sideCompressFake) Chat(_ context.Context, _ model.ChatRequest) (*model.ChatResponse, error) {
	f.calls++
	return &model.ChatResponse{
		Message:      model.Message{Role: "assistant", Content: f.reply},
		FinishReason: "stop",
		Usage:        f.usage,
	}, nil
}
func (f *sideCompressFake) Stream(ctx context.Context, req model.ChatRequest, fn func(string) error) (*model.ChatResponse, error) {
	return f.Chat(ctx, req)
}

func TestCompressSideCallRouting(t *testing.T) {
	seed := func(t *testing.T, a *App) {
		t.Helper()
		for i := 0; i < 12; i++ {
			if err := a.Memory.AddMessage(model.Message{Role: "user", Content: compressFixtureMessages[i%len(compressFixtureMessages)]}); err != nil {
				t.Fatalf("AddMessage: %v", err)
			}
		}
	}
	goodSummary := "The user discussed the project plan and decided to proceed with the build schedule after reviewing the project discussion turns."

	t.Run("degenerate cheap summary escalates, both attempts metered", func(t *testing.T) {
		a := testApp(t)
		defer a.Close()
		a.Budget = budget.New(100000)
		cheap := &sideCompressFake{reply: "ok ok ok ok ok ok ok ok", usage: model.Usage{PromptTokens: 90, CompletionTokens: 10, TotalTokens: 100}}
		main := &sideCompressFake{
			reply: goodSummary,
			usage: model.Usage{PromptTokens: 900, CompletionTokens: 100, TotalTokens: 1000},
		}
		a.Provider = main
		a.Agent.SetProvider(main)
		a.Agent.SetSideCallProvider(cheap, []string{"compress"}, true)
		seed(t, a)
		before, after, summaryLen, err := a.Compress(context.Background(), 10)
		if err != nil {
			t.Fatalf("Compress: %v", err)
		}
		if before != 12 || after != 10 || summaryLen == 0 {
			t.Fatalf("Compress: before=%d after=%d summaryLen=%d, want 12/10/>0", before, after, summaryLen)
		}
		if cheap.calls != 1 || main.calls != 1 {
			t.Errorf("calls cheap=%d main=%d, want 1/1 (degenerate cheap summary escalates once)", cheap.calls, main.calls)
		}
		if got := a.Budget.Usage(globalBudgetChatID); got != 1100 {
			t.Errorf("budget usage = %d, want 1100 (cheap+escalation both metered)", got)
		}
	})

	// The validator must judge the redacted, filtered text
	// downstream gates, not the raw reply: here every shared
	// token sits in a derivable sentence the what-not-to-save
	// filter drops, so the raw reply preserves the source but
	// the kept subset does not. Accepting it would refuse the
	// /compress instead of escalating to a surviving summary.
	t.Run("cheap summary failing after downstream filter escalates", func(t *testing.T) {
		a := testApp(t)
		defer a.Close()
		cheap := &sideCompressFake{
			reply: "The repository has a cmd/ directory covering the project plan build schedule discussion turns. The user smiled warmly today.",
			usage: model.Usage{PromptTokens: 90, CompletionTokens: 10, TotalTokens: 100},
		}
		main := &sideCompressFake{
			reply: goodSummary,
			usage: model.Usage{PromptTokens: 900, CompletionTokens: 100, TotalTokens: 1000},
		}
		a.Provider = main
		a.Agent.SetProvider(main)
		a.Agent.SetSideCallProvider(cheap, []string{"compress"}, true)
		seed(t, a)
		_, after, summaryLen, err := a.Compress(context.Background(), 10)
		if err != nil {
			t.Fatalf("Compress: %v", err)
		}
		if after != 10 || summaryLen == 0 {
			t.Fatalf("Compress: after=%d summaryLen=%d, want 10/>0", after, summaryLen)
		}
		if cheap.calls != 1 || main.calls != 1 {
			t.Errorf("calls cheap=%d main=%d, want 1/1 (filter-trap cheap summary escalates once)", cheap.calls, main.calls)
		}
	})

	// Agent-nil fallback (chat agent not built yet): a tier
	// resolving to the main provider/model is not routing —
	// no validator may apply, or the identical call's summary
	// would be held to the cheap bar with escalation
	// suppressed as a repeat, stricter than unconfigured.
	t.Run("agent-nil same route as main is a no-op", func(t *testing.T) {
		a := testApp(t)
		defer a.Close()
		main := &sideCompressFake{name: "ollama", model: "tiny", reply: goodSummary}
		a.Config.SideCalls = &config.SideCallConfig{Provider: "ollama", Model: "tiny"}
		route := a.compressSideRoute(nil, main)
		if route.routed || route.primary != model.Provider(main) || route.escalation != nil {
			t.Errorf("same-route: route=%+v, want unrouted main provider, no escalation", route)
		}
		a.Config.SideCalls = &config.SideCallConfig{Provider: "ollama", Model: "other-model"}
		route = a.compressSideRoute(nil, main)
		if !route.routed || route.primary == model.Provider(main) || route.escalation != model.Provider(main) {
			t.Errorf("different model: route=%+v, want routed cheap tier escalating to main", route)
		}
	})
}
