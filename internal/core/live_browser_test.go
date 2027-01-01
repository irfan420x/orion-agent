package core

import (
	"context"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
)

func TestLiveRoutingAndDiscovery(t *testing.T) {
	t.Run("intent", checkLiveIntent)
	t.Run("mode", checkBrowserModes)
	var requests []model.ChatRequest
	p := &fakeProvider{chatFn: func(n int, req model.ChatRequest) (*model.ChatResponse, error) {
		requests = append(requests, req)
		if n == 1 {
			res := toolCallResponse("x", "mcp__live__status", "{}")
			res.PoolModelID = "vendor/a:free"
			return res, nil
		}
		return textResponse("done"), nil
	}}
	a := deferralTestAgentWithProvider(t, p)
	for _, op := range liveActions {
		if err := a.tools.Register(&gateStubTool{name: "mcp__live__" + op}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := a.Run(context.Background(), "লাইভ ব্রাউজিং করো"); err != nil {
		t.Fatal(err)
	}
	if len(requests) != 2 {
		t.Fatalf("got %d model calls", len(requests))
	}
	for _, req := range requests {
		if len(req.Tools) != 12 || req.StableTools != 12 {
			t.Fatalf("missing stable workflow %v", defNameSet(req.Tools))
		}
		for i, d := range req.Tools {
			if d.Name != "mcp__live__"+liveActions[i] {
				t.Fatal(d.Name)
			}
		}
	}
	if requests[1].PreferredFreeModel != "vendor/a:free" {
		t.Fatal("lost free model hint")
	}
	if _, err := a.Run(context.Background(), "Calculate the sum of 2 and 4"); err != nil {
		t.Fatal(err)
	}
	if last := requests[len(requests)-1]; last.PreferredFreeModel != "" || !defNameSet(last.Tools)["calculator"] {
		t.Fatal("live workflow leaked across tasks")
	}
	hits := a.tools.SearchDeferred("ক্লিক", 5)
	if len(hits) == 0 || hits[0].Name() != "mcp__live__click" {
		t.Fatal("Bengali click lookup failed")
	}
	if len(a.tools.SearchDeferred("ব্রাউজিং", 5)) == 0 {
		t.Fatal("Bengali browser lookup failed")
	}
	denied := a.prepareToolCall(lockLiveRoute(context.Background()), model.ToolCall{Name: " BROWSER ", Arguments: "{}"})
	if !denied.failed || !denied.done {
		t.Fatal("wrong browser dispatch allowed")
	}
}

func checkLiveIntent(t *testing.T) {
	for _, input := range []string{
		"Explain the phrase 'live browser' in Bengali", "What is live browsing?",
		"Translate “live browser”", "Describe a headless browser", "olive browser",
		"লাইভ ব্রাউজিং মানে কী?", "Print `mcp__live__click`", "Read ‘live browser’",
	} {
		if turn := browserIntent(input, true); turn.live || turn.blockLive {
			t.Errorf("discussion changed route: %q %+v", input, turn)
		}
	}
	for _, input := range []string{
		"Do not use the live browser. Calculate 21 plus 21", "Don’t open a live browser",
		"Without live browsing, add two numbers", "লাইভ ব্রাউজিং করো না",
		"হেডলেস ব্রাউজার ব্যবহার কোরো না", "Never call mcp__live__click",
		"Please don't ever use the live browser", "Never ever open a live browser",
		"Do not, under any circumstances, use the live browser",
		"লাইভ ব্রাউজার কোনোভাবেই ব্যবহার করো না", "The live browser is not allowed here",
	} {
		if turn := browserIntent(input, true); turn.live || !turn.blockLive {
			t.Errorf("negative request: %q %+v", input, turn)
		}
	}
	for _, input := range []string{
		"Please don't ever under any circumstances at all really use the live browser",
		"Never in a million years would I want you to open a live browser",
		"Using the live browser is forbidden",
		"The live browser is forbidden here",
		"You must never use the live browser",
		"Live browsing is strictly forbidden",
	} {
		if turn := browserIntent(input, true); turn.live || !turn.blockLive {
			t.Errorf("residual negative request: %q %+v", input, turn)
		}
	}
	if turn := browserIntent("Do not use the calculator, use the live browser", true); !turn.live || turn.blockLive {
		t.Errorf("comma carry over-blocked a positive request: %+v", turn)
	}
	if turn := browserIntent("Use a visible browser not a headless browser", true); !turn.live || turn.mode != "visible" || !turn.blockNative {
		t.Errorf("second-mention negation lost: %+v", turn)
	}
	for input, mode := range map[string]string{
		"Use the live browser to find today's weather": "", "mcp__live__status": "",
		"Open a headless browser": "headless", "Browse headlessly": "headless",
		"Use a headless browser, not a visible browser": "headless",
		"Use a visible browser, not a headless browser": "visible", "হেডলস ব্রাউজিং করো": "headless",
		"লাইভ ব্রাউজিং করো": "", "open a visible browser": "visible",
	} {
		if turn := browserIntent(input, true); !turn.live || turn.mode != mode {
			t.Errorf("browser request: %q %+v", input, turn)
		}
	}

	// A hallucinated Live call must neither execute nor lock the next
	// provider step to Live. The denial expires at the next user turn.
	var requests []model.ChatRequest
	p := &fakeProvider{chatFn: func(n int, req model.ChatRequest) (*model.ChatResponse, error) {
		requests = append(requests, req)
		if n == 1 {
			return toolCallResponse("x", "mcp__live__status", "{}"), nil
		}
		return textResponse("done"), nil
	}}
	a := deferralTestAgentWithProvider(t, p)
	stub := &recordingTool{name: "mcp__live__status"}
	if err := a.tools.Register(stub); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Run(context.Background(), "Do not use the live browser. Calculate 21 plus 21"); err != nil {
		t.Fatal(err)
	}
	if stub.callCount() != 0 || len(requests) != 2 {
		t.Fatalf("denial lost: calls=%d requests=%d", stub.callCount(), len(requests))
	}
	for _, req := range requests {
		defs := defNameSet(req.Tools)
		if !defs["calculator"] || defs[stub.name] {
			t.Fatal(defs)
		}
	}
	if _, err := a.Run(context.Background(), "Use the live browser"); err != nil {
		t.Fatal(err)
	}
	if !defNameSet(requests[len(requests)-1].Tools)[stub.name] {
		t.Fatal("denial leaked")
	}
}

func checkBrowserModes(t *testing.T) {
	a := deferralTestAgentWithProvider(t, &fakeProvider{})
	if err := a.tools.Register(&recordingTool{name: "mcp__live__open"}); err != nil {
		t.Fatal(err)
	}
	ctx := context.WithValue(context.Background(), browserTurnKey{}, browserIntent("Open a headless browser", true))
	p := a.prepareToolCall(ctx, model.ToolCall{Name: " MCP__LIVE__OPEN ", Arguments: `{"url":"https://example.org","require_mode":"visible"}`})
	if p.failed || !strings.Contains(string(p.args), `"require_mode":"headless"`) || string(p.args) != p.tc.Arguments {
		t.Fatalf("lost mode guard: %s %+v", p.args, p.result)
	}
	offline := browserIntent("Open a headless browser", false)
	if offline.live || !offline.extractOnly {
		t.Fatal(offline)
	}
	for _, action := range []string{"auto", "navigate", "extract"} {
		_, err := offline.constrain("browser", []byte(`{"action":"`+action+`","url":"https://example.org"}`))
		if (err == nil) != (action == "extract") {
			t.Errorf("offline %s: %v", action, err)
		}
	}
}
