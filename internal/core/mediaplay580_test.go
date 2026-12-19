package core

import (
	"context"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
)

// r580 mediaplay580: the Bengali-song acceptance shape fell
// through browserIntent379 (no play/chalao verb) and
// computerUseIntent561 (no desktop ctx), so step 1 offered
// neither browser nor input/ground/launch and the first steps
// were tool_search/skill/shell detours.
func TestMediaPlay580IntentTable(t *testing.T) {
	yes := []string{
		"ekta bangla gan chalao",
		"একটা বাংলা গান চালাও",
		"youtube e ekta bangla gan chalao",
		"play a Bengali song on youtube",
		"play some music",
		"gan bajao",
		"গান বাজাও",
		"youtube e gan play koro",
	}
	no := []string{
		"click sounds in this song?",
		"who sang this song?",
		"write a song about rain",
		"gan er lyrics dao",
		"download this song",
		"what is 17*23+5?",
		"play chess with me",
		"explain how music streaming works",
	}
	for _, s := range yes {
		if !mediaPlayIntent580(s) {
			t.Errorf("want media-play intent: %q", s)
		}
	}
	for _, s := range no {
		if mediaPlayIntent580(s) {
			t.Errorf("want no media-play intent: %q", s)
		}
	}
}

func TestMediaPlay580FirstStep(t *testing.T) {
	var firstReq model.ChatRequest
	fp := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call == 1 {
			firstReq = req
		}
		return &model.ChatResponse{Message: model.Message{Role: "assistant", Content: "done"}, FinishReason: "stop"}, nil
	}}
	a := deferralTestAgentWithProvider(t, fp)
	if _, err := a.Run(context.Background(), "ekta bangla gan chalao"); err != nil {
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
		if strings.Contains(m.Content, "Media task") && strings.Contains(m.Content, "do not tool_search") {
			steer = true
		}
	}
	if !steer {
		t.Fatal("step 1 request must carry the media first-action steer")
	}
}

func TestMediaPlay580NonMediaTurnUnchanged(t *testing.T) {
	a := deferralTestAgent(t)
	if _, err := a.Run(context.Background(), "who sang this song?"); err != nil {
		t.Fatal(err)
	}
	defs := defNameSet(a.toolDefinitions())
	for _, name := range []string{"browser", "input", "ground", "launch"} {
		if defs[name] {
			t.Fatalf("non-media turn must not pre-reveal %s", name)
		}
	}
}
