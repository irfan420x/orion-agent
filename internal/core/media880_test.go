package core

import (
	"context"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
)

// r880 mediaseek880: seek/skip follow-ups after a song plays
// ("gan ta 30 second agao", "gan ta skip koro") armed no
// pre-reveal intent at main 66ffc788 — mediaControlVerb581
// had no seek/skip class — so step 1 offered neither browser
// nor input/ground/launch.
func TestMedia880SeekSkipArms(t *testing.T) {
	yes := []string{
		"gan ta 30 second agao",
		"video ta 10 second pichao",
		"gan ta skip koro",
		"rewind the song",
		"seek forward 30 seconds in the video",
		"fast forward the video",
		"গানটা ৩০ সেকেন্ড এগাও",
		"ভিডিওটা পিছাও",
		"spotify e gan ta skip koro",
	}
	for _, s := range yes {
		if !mediaControlIntent581(s) {
			t.Errorf("want media-control intent: %q", s)
		}
		if browserIntent379(s) || computerUseIntent561(s) || mediaPlayIntent580(s) {
			t.Errorf("seek/skip phrase already armed an earlier intent: %q", s)
		}
	}
	no := []string{
		"skip koro",
		"gan ta skip koro na",
		"don't skip the song",
		"how to skip a song on youtube",
		"gan ta agao na",
		"ekta bangla gan chalao",
		"gan ta bondho koro",
	}
	// The last phrase is a plain r581 control ask: it must
	// still arm, byte-identical path.
	for _, s := range no[:len(no)-1] {
		if mediaControlIntent581(s) {
			t.Errorf("want no media-control intent: %q", s)
		}
	}
	if !mediaControlIntent581(no[len(no)-1]) {
		t.Errorf("plain control ask must still arm: %q", no[len(no)-1])
	}
}

func TestMedia880SeekFirstStep(t *testing.T) {
	var firstReq model.ChatRequest
	fp := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call == 1 {
			firstReq = req
		}
		return &model.ChatResponse{Message: model.Message{Role: "assistant", Content: "done"}, FinishReason: "stop"}, nil
	}}
	a := deferralTestAgentWithProvider(t, fp)
	if _, err := a.Run(context.Background(), "gan ta 30 second agao"); err != nil {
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
		if strings.Contains(m.Content, "Media control task") &&
			strings.Contains(m.Content, "seek") &&
			strings.Contains(m.Content, "do not tool_search") {
			steer = true
		}
	}
	if !steer {
		t.Fatal("step 1 request must carry the media-control steer naming seek")
	}
}
