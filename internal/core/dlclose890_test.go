package core

import (
	"context"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
)

// r890 dlclose890: open/show/go Downloads arm dlopen865, but
// close/minimize forms ("downloads folder ta bondho koro",
// "close the downloads folder") armed nothing — winclose585
// excludes any "download" substring, dlopen865 excludes
// close/bondho — so step 1 offered neither ground nor input.
func TestDlClose890IntentTable(t *testing.T) {
	yes := []string{
		"downloads folder ta bondho koro",
		"close the downloads folder",
		"downloads window ta close koro",
		"minimize the downloads folder",
		"download folder ta bondho koro",
		"file manager e downloads folder ta bondho koro",
		"ডাউনলোডস ফোল্ডারটা বন্ধ করো",
		"ডাউনলোডস উইন্ডোটা বন্ধ করো",
	}
	no := []string{
		"download ta bondho koro",
		"close the download",
		"downloading bondho koro",
		"downloads folder bondho koro na",
		"don't close the downloads folder",
		"ডাউনলোডস ফোল্ডারটা বন্ধ করো না",
		"how do i close the downloads folder?",
		"downloads folder kholo",
		"downloads folder er gan bondho koro",
		"what is in my downloads folder?",
	}
	for _, s := range yes {
		if !winCloseIntent585(s) {
			t.Errorf("want downloads-close intent: %q", s)
		}
	}
	for _, s := range no {
		if winCloseIntent585(s) {
			t.Errorf("want no downloads-close intent: %q", s)
		}
	}
	// Gap pin: neighbouring intents miss the close form.
	if dlOpenIntent865("downloads folder ta bondho koro") ||
		computerUseIntent561("downloads folder ta bondho koro") ||
		appLaunchIntent582("downloads folder ta bondho koro") {
		t.Error("neighbouring intent unexpectedly owns downloads-close")
	}
}

func TestDlClose890FirstStep(t *testing.T) {
	var firstReq model.ChatRequest
	fp := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call == 1 {
			firstReq = req
		}
		return &model.ChatResponse{Message: model.Message{Role: "assistant", Content: "done"}, FinishReason: "stop"}, nil
	}}
	a := deferralTestAgentWithProvider(t, fp)
	if _, err := a.Run(context.Background(), "downloads folder ta bondho koro"); err != nil {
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
		if strings.Contains(m.Content, "Window close task") &&
			strings.Contains(m.Content, "do not tool_search") {
			steer = true
		}
	}
	if !steer {
		t.Fatal("step 1 must carry the win-close first-action steer")
	}
}
