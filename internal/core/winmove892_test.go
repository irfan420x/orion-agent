package core

import (
	"context"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
)

// r892 winmove892: window move/snap/resize-smaller follow-ups
// for a named app/window armed nothing at main 7808bc0e —
// winstate587 verbs were maximize/restore/fullscreen/focus/
// samne/boro only, winclose585 bondho/close/minimize,
// applaunch582 launch verbs, appinput588 click/type/scroll,
// computerUse561 needs a click/type/open verb or generic
// "window ta" ctx, browser379 a browser/site word. Step 1
// offered neither ground nor input, so first steps were
// tool_search/shell-wmctrl detours (wrong-window risk).
func TestWinMove892IntentTable(t *testing.T) {
	yes := []string{
		"terminal ta bam dike nao",
		"calculator ta dan pase nao",
		"settings ta choto koro",
		"move the terminal window to the left",
		"snap the calculator window to the right",
		"resize the settings window",
		"make the terminal window smaller",
		"firefox window ta bam dike soriye dao",
		"window ta dan dike nao",
		"টার্মিনালটা বাম দিকে নাও",
		"ক্যালকুলেটরটা ছোট করো",
		// earlier winstate587 legs stay armed
		"calculator ta maximize koro",
		"terminal ta fullscreen koro",
		"calculator ta samne ano",
	}
	no := []string{
		"move the file to downloads",
		"move files to the other folder",
		"move the terminal",
		"resize the photo",
		"font ta choto koro",
		"don't move the terminal window to the left",
		"terminal ta bam dike nio na",
		"window ta choto koro na",
		"ক্যালকুলেটরটা ছোট করো না",
		"how do i move the window to the left?",
		"window kivabe bam dike nebo?",
		"gan ta bam dike nao",
		"youtube video ta choto koro",
		"calculator bondho koro",
		"terminal kholo",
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

func TestWinMove892FirstStep(t *testing.T) {
	var firstReq model.ChatRequest
	fp := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call == 1 {
			firstReq = req
		}
		return &model.ChatResponse{Message: model.Message{Role: "assistant", Content: "done"}, FinishReason: "stop"}, nil
	}}
	a := deferralTestAgentWithProvider(t, fp)
	if _, err := a.Run(context.Background(), "terminal ta bam dike nao"); err != nil {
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
