package core

import (
	"context"
	"testing"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/tools"
)

// r1187: the toolcall-only route also answers side calls with
// success + empty/unusable content (song1185: compaction empty
// summary, selector no-JSON "", side=12720, no suppression).
// That shape must trip the same per-task breaker as the
// tools-shape 400, or every turn re-burns the full side prompt.
// Extraction empty is valid ("nothing durable") and never trips.

func sideReq1187() model.ChatRequest {
	return model.ChatRequest{Messages: []model.Message{{Role: "user", Content: "x"}}}
}

func TestSideCallUnusableContentBreaker1187(t *testing.T) {
	cases := []struct {
		name    string
		task    string
		content string
		trips   bool
	}{
		{"selector empty trips", SideTaskSelector, "", true},
		{"selector no-json trips", SideTaskSelector, "no array here", true},
		{"selector usable json does not trip", SideTaskSelector, `["prefer-brevity"]`, false},
		{"selector hallucinated names do not trip", SideTaskSelector, `["unknown-name"]`, false},
		{"compaction empty trips", SideTaskCompaction, "", true},
		{"compaction whitespace trips", SideTaskCompaction, "  \n ", true},
		{"compaction non-empty does not trip", SideTaskCompaction, "a summary", false},
		{"extraction empty never trips", SideTaskExtraction, "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			main := &fakeProvider{chatFn: func(int, model.ChatRequest) (*model.ChatResponse, error) {
				return sideReply(tc.content, 10), nil
			}}
			a := newTestAgent(t, testConfig(5), main, tools.NewRegistry(), newFakeStore())
			// First call behaviour unchanged: response returned.
			if _, err := a.runSideCall(context.Background(), tc.task, sideReq1187(), nil); err != nil {
				t.Fatalf("first call: want response, got err %v", err)
			}
			_, err := a.runSideCall(context.Background(), tc.task, sideReq1187(), nil)
			if tc.trips {
				if err == nil {
					t.Fatal("second call: want suppressed error so caller degrades")
				}
				if main.calls() != 1 {
					t.Fatalf("provider calls = %d, want 1 (second suppressed, no burn)", main.calls())
				}
			} else {
				if err != nil {
					t.Fatalf("second call: want success, got %v", err)
				}
				if main.calls() != 2 {
					t.Fatalf("provider calls = %d, want 2 (must not suppress)", main.calls())
				}
			}
		})
	}
}
