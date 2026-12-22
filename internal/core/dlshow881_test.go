package core

import (
	"context"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
)

// r881 dlshow881: English "show downloads" armed dlopen865,
// but Banglish/Bengali show forms ("downloads folder ta
// dekhao", "ডাউনলোডস ফোল্ডারটা দেখাও") armed nothing, so the
// Bengali-first Downloads ask started with launch/ground/
// input deferred and no ground proof steer.
func TestDlShow881IntentTable(t *testing.T) {
	yes := []string{
		"downloads folder ta dekhao",
		"downloads ta dekhiye dao",
		"download folder dekha dao",
		"ডাউনলোডস ফোল্ডারটা দেখাও",
		"ডাউনলোড ফোল্ডার দেখিয়ে দাও",
		"show downloads",
		"downloads folder kholo",
	}
	no := []string{
		"screen ta dekhao",
		"gan ta dekhao",
		"downloads folder ta dekhao na",
		"downloads kivabe dekhbo?",
		"how do i show downloads?",
		"downloads folder bondho koro",
		"gan ta download koro",
		"what is in my downloads folder?",
	}
	for _, s := range yes {
		if !dlOpenIntent865(s) {
			t.Errorf("want downloads-show intent: %q", s)
		}
	}
	for _, s := range no {
		if dlOpenIntent865(s) {
			t.Errorf("want no downloads-show intent: %q", s)
		}
	}
	// Gap pin: pre-existing intents miss the dekhao form.
	if appLaunchIntent582("downloads folder ta dekhao") ||
		winStateIntent587("downloads folder ta dekhao") ||
		computerUseIntent561("downloads folder ta dekhao") {
		t.Error("pre-existing intent unexpectedly owns downloads-dekhao")
	}
}

func TestDlShow881FirstStep(t *testing.T) {
	var firstReq model.ChatRequest
	fp := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call == 1 {
			firstReq = req
		}
		return &model.ChatResponse{Message: model.Message{Role: "assistant", Content: "done"}, FinishReason: "stop"}, nil
	}}
	a := deferralTestAgentWithProvider(t, fp)
	if _, err := a.Run(context.Background(), "downloads folder ta dekhao"); err != nil {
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
