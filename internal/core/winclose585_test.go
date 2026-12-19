package core

import (
	"context"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
)

// r585 winclose585: window/app close + minimize turns fell
// through applaunch582 (explicitly excludes bondho/close),
// computerUseIntent561 (no close/minimize verb), browser379,
// mediaplay580 and shot549, so step 1 offered neither ground
// nor input and the first steps were tool_search/skill/shell
// detours (shell close = kill/pkill risk).
func TestWinClose585IntentTable(t *testing.T) {
	yes := []string{
		"window ta bondho koro",
		"calculator bondho koro",
		"terminal ta close koro",
		"close the window",
		"app ta minimize koro",
		"minimize the settings window",
		"settings window ta bondho kore dao",
		"উইন্ডোটা বন্ধ করো",
		"ক্যালকুলেটর বন্ধ করো",
		"browser window ta bondho koro",
	}
	no := []string{
		"bondho koro",
		"close it",
		"gan bondho koro",
		"song ta bondho koro",
		"youtube video bondho koro",
		"music pause koro",
		"calculator kholo",
		"how do i close the window?",
		"window kivabe bondho korbo?",
		"download calculator app",
		"what is 17*23+5?",
		"ekta bangla gan chalao",
	}
	for _, s := range yes {
		if !winCloseIntent585(s) {
			t.Errorf("want win-close intent: %q", s)
		}
	}
	for _, s := range no {
		if winCloseIntent585(s) {
			t.Errorf("want no win-close intent: %q", s)
		}
	}
}

func TestWinClose585FirstStep(t *testing.T) {
	var firstReq model.ChatRequest
	fp := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call == 1 {
			firstReq = req
		}
		return &model.ChatResponse{Message: model.Message{Role: "assistant", Content: "done"}, FinishReason: "stop"}, nil
	}}
	a := deferralTestAgentWithProvider(t, fp)
	if _, err := a.Run(context.Background(), "calculator bondho koro"); err != nil {
		t.Fatal(err)
	}
	defs := defNameSet(firstReq.Tools)
	for _, name := range []string{"ground", "input"} {
		if !defs[name] {
			t.Fatalf("step 1 must offer %s pre-revealed, got %v", name, defs)
		}
	}
	steer := false
	for _, m := range firstReq.Messages {
		if strings.Contains(m.Content, "Window close task") && strings.Contains(m.Content, "do not tool_search") {
			steer = true
		}
	}
	if !steer {
		t.Fatal("step 1 request must carry the win-close first-action steer")
	}
}

func TestWinClose585NonCloseTurnUnchanged(t *testing.T) {
	a := deferralTestAgent(t)
	if _, err := a.Run(context.Background(), "who sang this song?"); err != nil {
		t.Fatal(err)
	}
	defs := defNameSet(a.toolDefinitions())
	for _, name := range []string{"ground", "input"} {
		if defs[name] {
			t.Fatalf("non-close turn must not pre-reveal %s", name)
		}
	}
}
