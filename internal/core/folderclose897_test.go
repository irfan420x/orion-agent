package core

import (
	"context"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
)

// r897 folderclose897: folder896 residual — documents/
// pictures/home folder open arms (pending folder896), but
// close/minimize forms armed nothing on main e2e96d12:
// winclose585's noun set is window/app/named-apps and r890
// added only the downloads folder/window qualifier, so
// "documents folder ta bondho koro" matched the verb and
// missed the noun. ground+input stayed deferred.
func TestFolderClose897IntentTable(t *testing.T) {
	yes := []string{
		"documents folder ta bondho koro",
		"close the documents folder",
		"pictures folder ta bondho koro",
		"close the pictures window",
		"home folder ta bondho koro",
		"minimize the home folder",
		"document folder ta close koro",
		"picture folder ta minimize koro",
		"ডকুমেন্টস ফোল্ডারটা বন্ধ করো",
		"পিকচার্স উইন্ডোটা বন্ধ করো",
		"হোম ফোল্ডারটা বন্ধ করো",
	}
	no := []string{
		"documents bondho koro",
		"close documents",
		"documents page ta bondho koro",
		"home page bondho koro",
		"google documents folder bondho koro",
		"documents folder bondho koro na",
		"don't close the documents folder",
		"ডকুমেন্টস ফোল্ডারটা বন্ধ করো না",
		"how do i close the documents folder?",
		"documents folder kholo",
		"documents folder er gan bondho koro",
		"music folder ta bondho koro",
		"videos folder ta bondho koro",
		"what is in my documents folder?",
	}
	for _, s := range yes {
		if !winCloseIntent585(s) {
			t.Errorf("want standard-folder-close intent: %q", s)
		}
	}
	for _, s := range no {
		if winCloseIntent585(s) {
			t.Errorf("want no standard-folder-close intent: %q", s)
		}
	}
	// Gap pin: neighbouring intents miss the close form.
	if dlOpenIntent865("documents folder ta bondho koro") ||
		computerUseIntent561("documents folder ta bondho koro") ||
		appLaunchIntent582("documents folder ta bondho koro") ||
		browserIntent379("documents folder ta bondho koro") {
		t.Error("neighbouring intent unexpectedly owns documents-folder-close")
	}
	// Downloads-close (r890) and named-app close pins stay.
	if !winCloseIntent585("downloads folder ta bondho koro") ||
		!winCloseIntent585("calculator bondho koro") {
		t.Error("existing winclose585 legs must stay armed")
	}
}

func TestFolderClose897FirstStep(t *testing.T) {
	var firstReq model.ChatRequest
	fp := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call == 1 {
			firstReq = req
		}
		return &model.ChatResponse{Message: model.Message{Role: "assistant", Content: "done"}, FinishReason: "stop"}, nil
	}}
	a := deferralTestAgentWithProvider(t, fp)
	if _, err := a.Run(context.Background(), "documents folder ta bondho koro"); err != nil {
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
