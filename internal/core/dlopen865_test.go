package core

import (
	"context"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
)

// r865 dlopen865: "Downloads folder kholo" fell through
// applaunch582 ("download" exclusion, no downloads noun),
// winstate587 (download+kholo excluded) and computeruse561
// (no app/window/screen ctx), so launch/ground/input stayed
// deferred and the Downloads proof task started with
// tool_search/shell detours and no window/path evidence.
func TestDlOpen865IntentTable(t *testing.T) {
	yes := []string{
		"downloads folder kholo",
		"open downloads",
		"show downloads",
		"show the downloads folder",
		"open the downloads folder",
		"download folder ta kholo",
		"ডাউনলোডস ফোল্ডার খোলো",
		"ডাউনলোড ফোল্ডারটা খুলে দাও",
	}
	no := []string{
		"gan ta download koro",
		"download this song",
		"downloads folder e gan kholo",
		"how do i open downloads?",
		"how to show downloads?",
		"how to download a file?",
		"downloads kivabe khulbo?",
		"downloads folder bondho koro",
		"open youtube",
		"calculator kholo",
		"what is in my downloads folder?",
	}
	for _, s := range yes {
		if !dlOpenIntent865(s) {
			t.Errorf("want downloads-open intent: %q", s)
		}
	}
	for _, s := range no {
		if dlOpenIntent865(s) {
			t.Errorf("want no downloads-open intent: %q", s)
		}
	}
	// Gap pin: the pre-existing intents really do miss it.
	if appLaunchIntent582("downloads folder kholo") ||
		winStateIntent587("downloads folder kholo") ||
		computerUseIntent561("downloads folder kholo") {
		t.Error("pre-existing intent unexpectedly owns downloads-open")
	}
}

func TestDlOpen865FirstStep(t *testing.T) {
	var firstReq model.ChatRequest
	fp := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call == 1 {
			firstReq = req
		}
		return &model.ChatResponse{Message: model.Message{Role: "assistant", Content: "done"}, FinishReason: "stop"}, nil
	}}
	a := deferralTestAgentWithProvider(t, fp)
	if _, err := a.Run(context.Background(), "downloads folder kholo"); err != nil {
		t.Fatal(err)
	}
	defs := defNameSet(firstReq.Tools)
	for _, name := range []string{"launch", "ground", "input"} {
		if !defs[name] {
			t.Fatalf("step 1 must offer %s pre-revealed, got %v", name, defs)
		}
	}
	steer := false
	for _, m := range firstReq.Messages {
		if strings.Contains(m.Content, "Downloads folder task") &&
			strings.Contains(m.Content, "ground") &&
			strings.Contains(m.Content, "do not tool_search") {
			steer = true
		}
	}
	if !steer {
		t.Fatal("step 1 must carry the downloads-open steer")
	}
}
