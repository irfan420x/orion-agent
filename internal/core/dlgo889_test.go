package core

import (
	"context"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
)

// r889 dlgo889: open/show Downloads armed dlopen865, but
// go-to forms ("downloads folder e jao", "go to
// downloads", "ডাউনলোডস ফোল্ডারে যাও") armed nothing, so
// the Bengali-first Downloads ask started with launch/
// ground/input deferred and no ground proof steer.
func TestDlGo889IntentTable(t *testing.T) {
	yes := []string{
		"downloads folder e jao",
		"downloads e niye jao",
		"download folder e jao",
		"go to downloads",
		"go to the downloads folder",
		"take me to downloads",
		"ডাউনলোডস ফোল্ডারে যাও",
		"ডাউনলোড ফোল্ডারে নিয়ে যাও",
		"downloads folder kholo",
	}
	no := []string{
		"downloads folder e jao na",
		"ডাউনলোডস ফোল্ডারে যাও না",
		"don't go to downloads",
		"do not go to downloads",
		"go to the download page",
		"downloads page e jao",
		"downloads kivabe jabo?",
		"how do i go to downloads?",
		"downloads folder bondho koro",
		"gan ta download koro",
		"what is in my downloads folder?",
		"screen e jao",
	}
	for _, s := range yes {
		if !dlOpenIntent865(s) {
			t.Errorf("want downloads-go intent: %q", s)
		}
	}
	for _, s := range no {
		if dlOpenIntent865(s) {
			t.Errorf("want no downloads-go intent: %q", s)
		}
	}
	// Gap pin: pre-existing intents miss the go-to form.
	if appLaunchIntent582("downloads folder e jao") ||
		winStateIntent587("downloads folder e jao") ||
		computerUseIntent561("downloads folder e jao") {
		t.Error("pre-existing intent unexpectedly owns downloads-go")
	}
}

func TestDlGo889FirstStep(t *testing.T) {
	var firstReq model.ChatRequest
	fp := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call == 1 {
			firstReq = req
		}
		return &model.ChatResponse{Message: model.Message{Role: "assistant", Content: "done"}, FinishReason: "stop"}, nil
	}}
	a := deferralTestAgentWithProvider(t, fp)
	if _, err := a.Run(context.Background(), "downloads folder e jao"); err != nil {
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
