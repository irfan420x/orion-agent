package core

import (
	"context"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
)

// r895 volspell895: volume baraw/komaw spellings armed
// nothing at main e79afaaf (bright894 residual) —
// mediaControlVerb581 carries only barhao/komao, so
// "volume baraw" matched no verb class and step 1 offered
// neither browser/input/ground/launch. Brightness stays
// bright894-owned (media noun still required here);
// negations/how-to/bare baraw keep today's path.
func TestMediaVol895IntentTable(t *testing.T) {
	yes := []string{
		"volume baraw",
		"volume ta komaw",
		"sound baraw",
		"gan er sound komaw",
		"video er volume komaw",
		"volume barhao",
		"volume baraw na",
	}
	no := []string{
		"volume baraw koro na",
		"sound komaw koro na",
		"volume barhao koro na",
		"how do i baraw the volume?",
		"brightness baraw",
		"screen er alo komaw",
		"alo baraw",
		"baraw",
	}
	for _, s := range yes {
		if !mediaControlIntent581(s) {
			t.Errorf("want media-control intent: %q", s)
		}
		if browserIntent379(s) || computerUseIntent561(s) ||
			mediaPlayIntent580(s) || appLaunchIntent582(s) ||
			appInputIntent588(s) || winCloseIntent585(s) ||
			winStateIntent587(s) || screenshotIntent549(s) {
			t.Errorf("volume phrase %q must fall through neighbours", s)
		}
	}
	for _, s := range no {
		if mediaControlIntent581(s) {
			t.Errorf("want no media-control intent: %q", s)
		}
	}
}

func TestMediaVol895FirstStep(t *testing.T) {
	var firstReq model.ChatRequest
	fp := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call == 1 {
			firstReq = req
		}
		return &model.ChatResponse{Message: model.Message{Role: "assistant", Content: "done"}, FinishReason: "stop"}, nil
	}}
	a := deferralTestAgentWithProvider(t, fp)
	if _, err := a.Run(context.Background(), "volume baraw"); err != nil {
		t.Fatal(err)
	}
	defs := defNameSet(firstReq.Tools)
	for _, name := range []string{"browser", "input", "ground", "launch"} {
		if !defs[name] {
			t.Fatalf("step 1 must offer %s pre-revealed, got %v", name, defs)
		}
	}
	steer := false
	for _, m := range firstReq.Messages {
		if strings.Contains(m.Content, "Media control task") && strings.Contains(m.Content, "do not tool_search") {
			steer = true
		}
	}
	if !steer {
		t.Fatal("step 1 request must carry the media-control first-action steer")
	}
}
