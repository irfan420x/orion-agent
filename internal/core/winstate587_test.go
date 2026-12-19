package core

import (
	"context"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
)

// r587 winstate587: window-state turns (maximize / restore /
// fullscreen / bring-to-front) for a named window/app fell
// through winclose585 (bondho/close/minimize only),
// applaunch582 (launch verbs only) and computerUseIntent561
// (only generic "window ta ..." shapes), while "firefox ta
// maximize koro" mis-steered to the browser379 steer on the
// firefox word alone. Step 1 offered neither ground nor input,
// so first steps were tool_search/skill/shell detours (shell
// window control = wmctrl/xdotool wrong-window risk).
func TestWinState587IntentTable(t *testing.T) {
	yes := []string{
		"calculator ta maximize koro",
		"maximize the terminal window",
		"firefox ta maximize koro",
		"settings window ta restore koro",
		"terminal ta fullscreen koro",
		"full screen koro window ta",
		"calculator ta samne ano",
		"bring the settings window to front",
		"focus the terminal window",
		"উইন্ডোটা ম্যাক্সিমাইজ করো",
		"ক্যালকুলেটরটা সামনে আনো",
	}
	no := []string{
		"maximize koro",
		"fullscreen koro",
		"gan ta fullscreen koro",
		"youtube video ta fullscreen koro",
		"calculator bondho koro",
		"app ta minimize koro",
		"calculator kholo",
		"how do i maximize the window?",
		"window kivabe maximize korbo?",
		"download calculator app",
		"what is 17*23+5?",
		"ekta bangla gan chalao",
		"who sang this song?",
	}
	for _, s := range yes {
		if !winStateIntent587(s) {
			t.Errorf("want win-state intent: %q", s)
		}
	}
	for _, s := range no {
		if winStateIntent587(s) {
			t.Errorf("want no win-state intent: %q", s)
		}
	}
}

func TestWinState587FirstStep(t *testing.T) {
	var firstReq model.ChatRequest
	fp := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call == 1 {
			firstReq = req
		}
		return &model.ChatResponse{Message: model.Message{Role: "assistant", Content: "done"}, FinishReason: "stop"}, nil
	}}
	a := deferralTestAgentWithProvider(t, fp)
	if _, err := a.Run(context.Background(), "calculator ta maximize koro"); err != nil {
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
		if strings.Contains(m.Content, "Window state task") && strings.Contains(m.Content, "do not tool_search") {
			steer = true
		}
		if strings.Contains(m.Content, "Browser task:") || strings.Contains(m.Content, "Desktop task:") ||
			strings.Contains(m.Content, "Window close task") || strings.Contains(m.Content, "App launch task") {
			t.Fatalf("exactly one steer must ride, found sibling steer: %q", m.Content)
		}
	}
	if !steer {
		t.Fatal("step 1 request must carry the win-state first-action steer")
	}
}

// Innocent pin: a browser-named maximize turn must ride the
// win-state steer, not the browser379 steer it mis-armed on
// before (firefox word alone).
func TestWinState587FirefoxMaximizeNotBrowserSteer(t *testing.T) {
	var firstReq model.ChatRequest
	fp := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call == 1 {
			firstReq = req
		}
		return &model.ChatResponse{Message: model.Message{Role: "assistant", Content: "done"}, FinishReason: "stop"}, nil
	}}
	a := deferralTestAgentWithProvider(t, fp)
	if _, err := a.Run(context.Background(), "firefox ta maximize koro"); err != nil {
		t.Fatal(err)
	}
	winState, browser := false, false
	for _, m := range firstReq.Messages {
		if strings.Contains(m.Content, "Window state task") {
			winState = true
		}
		if strings.Contains(m.Content, "Browser task:") {
			browser = true
		}
	}
	if !winState || browser {
		t.Fatalf("firefox maximize: winState steer=%v browser steer=%v, want true/false", winState, browser)
	}
}

func TestWinState587NonStateTurnUnchanged(t *testing.T) {
	a := deferralTestAgent(t)
	if _, err := a.Run(context.Background(), "who sang this song?"); err != nil {
		t.Fatal(err)
	}
	defs := defNameSet(a.toolDefinitions())
	for _, name := range []string{"ground", "input"} {
		if defs[name] {
			t.Fatalf("non-state turn must not pre-reveal %s", name)
		}
	}
}
