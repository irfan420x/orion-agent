package core

import (
	"context"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/skills"
	"github.com/irfan/orion/internal/tools"
)

// r379 Lane A: a browser-intent turn must reach its first browser
// action at step 1 — browser pre-revealed, first-action steer in
// the request — not burn steps on tool_search/detours (Atlas
// d1fb99ee: 7 steps, 68,019 tokens, no browser action).
func TestStepWaste379BrowserIntentFirstStep(t *testing.T) {
	reg, err := tools.DefaultRegistry()
	if err != nil {
		t.Fatal(err)
	}
	skillTool, _ := tools.NewSkillTool(skills.NewRegistry())
	reg.Register(skillTool)
	searchTool, _ := tools.NewToolSearchTool(reg)
	reg.Register(searchTool)

	var firstReq model.ChatRequest
	fp := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call == 1 {
			firstReq = req
		}
		return &model.ChatResponse{Message: model.Message{Role: "assistant", Content: "done"}, FinishReason: "stop"}, nil
	}}
	a := newTestAgent(t, testConfig(5), fp, reg, newFakeStore())
	if _, err := a.Run(context.Background(), "open duckduckgo.com in the browser, type dhaka weather in the search box and click search"); err != nil {
		t.Fatal(err)
	}
	if !defNameSet(firstReq.Tools)["browser"] {
		t.Fatalf("step 1 must offer browser pre-revealed, got %v", defNameSet(firstReq.Tools))
	}
	steer := false
	for _, m := range firstReq.Messages {
		if strings.Contains(m.Content, "already available") && strings.Contains(m.Content, "first tool call") {
			steer = true
		}
	}
	if !steer {
		t.Fatal("step 1 request must carry the browser first-action steer")
	}
}

func TestStepWaste379NonBrowserTurnUnchanged(t *testing.T) {
	a := deferralTestAgent(t)
	if _, err := a.Run(context.Background(), "what is 17*23+5?"); err != nil {
		t.Fatal(err)
	}
	if defNameSet(a.toolDefinitions())["browser"] {
		t.Fatal("non-browser turn must not pre-reveal browser")
	}
}

func TestStepWaste379IntentTable(t *testing.T) {
	yes := []string{
		"open duckduckgo and type dhaka, click search",
		"navigate to https://example.com and snapshot",
		"browser e youtube kholo, search box e type koro",
		"ব্রাউজারে ওয়েবসাইট খুলে ক্লিক করো",
		"click the submit button on the website",
		"type hello into the search box on google.com",
	}
	no := []string{
		"what is the weather in dhaka today?",
		"search the web for news",
		"open the file report.txt",
		"type a poem about rain",
		"click sounds in this song?",
	}
	for _, s := range yes {
		if !browserIntent379(s) {
			t.Errorf("want browser intent: %q", s)
		}
	}
	for _, s := range no {
		if browserIntent379(s) {
			t.Errorf("want no browser intent: %q", s)
		}
	}
}
