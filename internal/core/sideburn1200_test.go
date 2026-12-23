package core

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/tools"
)

// sideburn1200: count-leg-only history pressure (store pinned at the
// 200-message FIFO cap, token leg far below budget) must not pay a
// compaction summariser call every fresh task. Live evidence:
// song1198 side=12931 pre-burn, sidepreburn1192 root cause.

func TestSideburn1200CountOnlyPressureSkipsCompaction(t *testing.T) {
	cfg := testConfig(5)
	cfg.MaxHistoryTokens = 65536
	store := newFakeStore()
	for i := 0; i < 200; i++ {
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		if err := store.AddMessage(model.Message{Role: role, Content: fmt.Sprintf("hi %d", i)}); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	agent := newTestAgent(t, cfg, &fakeProvider{}, tools.NewRegistry(), store)
	summarised := 0
	agent.SetCompactionSummariser(func(_ context.Context, _ []model.Message) (string, error) {
		summarised++
		return "summary of hi turns", nil
	})
	if _, err := agent.Run(context.Background(), "hello again"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if summarised != 0 {
		t.Errorf("summariser called %d times on count-only pressure, want 0", summarised)
	}
	if _, found, _ := store.GetFact("conversation-summary"); found {
		t.Error("count-only skip wrote a summary fact")
	}
	st := agent.CompactionStatus()
	if st.Pressure < AutoCompactThreshold {
		t.Errorf("Pressure = %.2f, want >= %.2f (count leg still reported)", st.Pressure, AutoCompactThreshold)
	}
	if st.NeedsCompact {
		t.Errorf("NeedsCompact = true on count-only pressure, want false: %+v", st)
	}
	if st.ConsecutiveFailures != 0 || st.Tripped {
		t.Errorf("skip counted as failure: %+v", st)
	}
	if n := len(store.allMessages()); n < 200 {
		t.Errorf("history = %d messages, want >= 200 (no compaction drop)", n)
	}
}

func TestSideburn1200TokenPressureStillCompacts(t *testing.T) {
	cfg := testConfig(5)
	cfg.MaxHistoryTokens = 1024
	store := newFakeStore()
	seedHistory(t, store, 200, 50) // count 100% AND token leg >> budget
	agent := newTestAgent(t, cfg, &fakeProvider{}, tools.NewRegistry(), store)
	summarised := 0
	agent.SetCompactionSummariser(func(_ context.Context, old []model.Message) (string, error) {
		summarised++
		for _, m := range old {
			if strings.Contains(m.Content, "favourite number is 17") {
				return "The user's favourite number is 17.", nil
			}
		}
		return "word word word summary", nil
	})
	if _, err := agent.Run(context.Background(), "what is my favourite number?"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if summarised != 1 {
		t.Errorf("summariser called %d times under token pressure, want 1", summarised)
	}
}

func sideburn1200Agent(t *testing.T, prov *fakeProvider) *Agent {
	t.Helper()
	agent := newTestAgent(t, testConfig(5), prov, tools.NewRegistry(), newFakeStore())
	agent.SetTypedMemorySource(&fakeTypedSource{memories: []TypedMemory{
		{Name: "deploy-notes", Description: "How to deploy the web service", Type: "project", Body: "Deploy with the deploy script.", UpdatedAt: time.Now()},
	}})
	return agent
}

func TestSideburn1200SelectorSkippedWithoutCandidate(t *testing.T) {
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		return &model.ChatResponse{Message: model.Message{Role: "assistant", Content: `["deploy-notes"]`}, FinishReason: "stop"}, nil
	}}
	agent := sideburn1200Agent(t, prov)
	got := agent.recallTypedFor(context.Background(), "play a song please", nil)
	if prov.chatCalls != 0 {
		t.Errorf("selector provider called %d times with no candidate overlap, want 0", prov.chatCalls)
	}
	if len(got) != 0 {
		t.Errorf("recallTypedFor = %v, want none", got)
	}
}

func TestSideburn1200SelectorRunsWithCandidate(t *testing.T) {
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		return &model.ChatResponse{Message: model.Message{Role: "assistant", Content: `["deploy-notes"]`}, FinishReason: "stop"}, nil
	}}
	agent := sideburn1200Agent(t, prov)
	got := agent.recallTypedFor(context.Background(), "how do I deploy the web service", nil)
	if prov.chatCalls == 0 {
		t.Error("selector provider not called despite candidate overlap")
	}
	if len(got) != 1 || got[0].Name != "deploy-notes" {
		t.Errorf("recallTypedFor = %v, want [deploy-notes]", got)
	}
}
