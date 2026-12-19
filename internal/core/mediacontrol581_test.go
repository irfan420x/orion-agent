package core

import (
	"context"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
)

// r581 mediacontrol581: after the acceptance song plays, the
// control follow-ups (bondho/pause/volume) fell through
// browserIntent379, computerUseIntent561 and mediaPlayIntent580
// verb lists, so step 1 offered neither browser nor
// input/ground/launch.
func TestMediaControl581IntentTable(t *testing.T) {
	yes := []string{
		"gan ta bondho koro",
		"গানটা থামাও",
		"pause the song",
		"youtube e gan ta pause koro",
		"video ta thamau",
		"stop the music",
		"volume barhao",
		"gan er sound komao",
		"mute the video",
		"next song",
		"porer gan ta dao",
	}
	no := []string{
		"ekta bangla gan chalao",
		"play a Bengali song on youtube",
		"stop",
		"bondho koro",
		"who sang this song?",
		"gan er lyrics dao",
		"download this song",
		"what is 17*23+5?",
		"explain how music streaming works",
	}
	for _, s := range yes {
		if !mediaControlIntent581(s) {
			t.Errorf("want media-control intent: %q", s)
		}
		// The gap this slice closes: no earlier intent arms.
		if browserIntent379(s) || computerUseIntent561(s) || mediaPlayIntent580(s) {
			t.Errorf("control phrase already armed an earlier intent: %q", s)
		}
	}
	for _, s := range no {
		if mediaControlIntent581(s) {
			t.Errorf("want no media-control intent: %q", s)
		}
	}
}

func TestMediaControl581FirstStep(t *testing.T) {
	var firstReq model.ChatRequest
	fp := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call == 1 {
			firstReq = req
		}
		return &model.ChatResponse{Message: model.Message{Role: "assistant", Content: "done"}, FinishReason: "stop"}, nil
	}}
	a := deferralTestAgentWithProvider(t, fp)
	if _, err := a.Run(context.Background(), "gan ta bondho koro"); err != nil {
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

func TestMediaControl581NonControlTurnUnchanged(t *testing.T) {
	a := deferralTestAgent(t)
	if _, err := a.Run(context.Background(), "who sang this song?"); err != nil {
		t.Fatal(err)
	}
	defs := defNameSet(a.toolDefinitions())
	for _, name := range []string{"browser", "input", "ground", "launch"} {
		if defs[name] {
			t.Fatalf("non-control turn must not pre-reveal %s", name)
		}
	}
}
