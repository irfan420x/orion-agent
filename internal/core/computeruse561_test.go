package core

import (
	"context"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
)

// r561: Atlas pivot 4b193ee7 priority 2 — a desktop/app task must
// start with input/ground/launch already offered and a steer
// against tool_search/skill/shell-probe detours (Irfan 22:54:
// tool_search x3, skill x2, which firefox/chromium, launch
// chromium via shell failed, /stop).
func TestComputerUse561DesktopIntentFirstStep(t *testing.T) {
	var firstReq model.ChatRequest
	fp := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call == 1 {
			firstReq = req
		}
		return &model.ChatResponse{Message: model.Message{Role: "assistant", Content: "done"}, FinishReason: "stop"}, nil
	}}
	a := deferralTestAgentWithProvider(t, fp)
	if _, err := a.Run(context.Background(), "laptop e calculator app ta kholo, tarpor screen e click kore type koro"); err != nil {
		t.Fatal(err)
	}
	defs := defNameSet(firstReq.Tools)
	for _, name := range []string{"input", "ground", "launch"} {
		if !defs[name] {
			t.Fatalf("step 1 must offer %s pre-revealed, got %v", name, defs)
		}
	}
	steer := false
	for _, m := range firstReq.Messages {
		if strings.Contains(m.Content, "do not tool_search") && strings.Contains(m.Content, "which") {
			steer = true
		}
	}
	if !steer {
		t.Fatal("step 1 request must carry the computer-use first-action steer")
	}
}

func TestComputerUse561IntentTable(t *testing.T) {
	yes := []string{
		"desktop e calculator app kholo",
		"open the settings app and click wifi",
		"window ta te scroll koro",
		"ডেস্কটপে অ্যাপ খুলে ক্লিক করো",
		"screen e click kore type koro",
		"launch chromium and type dhaka weather",
	}
	no := []string{
		"what is 17*23+5?",
		"open the file report.txt and type a summary",
		"click sounds in this song?",
		"type a poem about rain",
		"explain how a mouse works",
		"search the web for news",
	}
	for _, s := range yes {
		if !computerUseIntent561(s) {
			t.Errorf("want computer-use intent: %q", s)
		}
	}
	for _, s := range no {
		if computerUseIntent561(s) {
			t.Errorf("want no computer-use intent: %q", s)
		}
	}
}

func TestComputerUse561NonDesktopTurnUnchanged(t *testing.T) {
	a := deferralTestAgent(t)
	if _, err := a.Run(context.Background(), "what is 17*23+5?"); err != nil {
		t.Fatal(err)
	}
	defs := defNameSet(a.toolDefinitions())
	for _, name := range []string{"input", "ground", "launch"} {
		if defs[name] {
			t.Fatalf("non-desktop turn must not pre-reveal %s", name)
		}
	}
}
