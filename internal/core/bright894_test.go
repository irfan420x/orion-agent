package core

import (
	"context"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
)

// r894 bright894: display-brightness asks ("brightness
// baraw", "screen er alo komao") armed no pre-reveal intent
// at main e79afaaf — mediacontrol581 covers volume/sound +
// barhao/komao but has no brightness noun, computerUseIntent561
// has screen ctx but no baraw/komao/increase verb, applaunch582/
// appinput588/winclose585/winstate587 have no brightness shape,
// shot549 explicitly excludes brightness talk, browser379
// needs browser/web ctx — so step 1 offered neither ground,
// input nor launch and the turn started with tool_search/
// skill/shell detours (brightnessctl/xrandr guessing risk).
// How-to, negations, volume/media, settings-open, bare alo
// and statements keep today's path.
func TestBright894IntentTable(t *testing.T) {
	yes := []string{
		"brightness baraw",
		"brightness ta komao",
		"screen brightness increase koro",
		"display brightness komao",
		"increase the brightness",
		"brightness 50% koro",
		"brightness full koro",
		"screen er alo baraw",
		"laptop er brightness barhao",
		"ব্রাইটনেস বাড়াও",
		"স্ক্রিনের আলো কমাও",
	}
	no := []string{
		"how do i increase brightness?",
		"brightness kivabe barabo?",
		"don't increase the brightness",
		"brightness baraw na",
		"ব্রাইটনেস বাড়াও না",
		"volume baraw",
		"sound ta komao",
		"brightness beshi hoye geche",
		"brightness ki jinish",
		"brightness settings kholo",
		"alo baraw",
		"gan chalao",
		"screenshot nao",
		"calculator kholo",
	}
	for _, s := range yes {
		if !brightnessIntent894(s) {
			t.Errorf("want brightness intent: %q", s)
		}
	}
	for _, s := range no {
		if brightnessIntent894(s) {
			t.Errorf("want no brightness intent: %q", s)
		}
	}
}

// The yes shapes must fall through every neighbour intent, so
// exactly one steer rides; volume stays media-owned.
func TestBright894DisjointFromNeighbours(t *testing.T) {
	for _, s := range []string{
		"brightness baraw",
		"screen brightness increase koro",
		"screen er alo baraw",
		"ব্রাইটনেস বাড়াও",
	} {
		if !brightnessIntent894(s) {
			t.Errorf("want brightness intent: %q", s)
		}
		if appLaunchIntent582(s) || appInputIntent588(s) ||
			winCloseIntent585(s) || winStateIntent587(s) ||
			mediaPlayIntent580(s) || mediaControlIntent581(s) ||
			browserIntent379(s) || computerUseIntent561(s) ||
			screenshotIntent549(s) {
			t.Errorf("brightness phrase %q must fall through neighbours: launch=%v input=%v close=%v state=%v play=%v control=%v browser=%v computer=%v shot=%v",
				s, appLaunchIntent582(s), appInputIntent588(s),
				winCloseIntent585(s), winStateIntent587(s),
				mediaPlayIntent580(s), mediaControlIntent581(s),
				browserIntent379(s), computerUseIntent561(s),
				screenshotIntent549(s))
		}
	}
	// mediacontrol581 verb spellings are barhao/komao; the
	// baraw/komaw volume spellings arm nothing today (residual
	// gap in mediacontrol581, not this slice).
	if brightnessIntent894("volume barhao") || !mediaControlIntent581("volume barhao") {
		t.Error("volume must stay media-control owned")
	}
}

func TestBright894FirstStep(t *testing.T) {
	var firstReq model.ChatRequest
	fp := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call == 1 {
			firstReq = req
		}
		return &model.ChatResponse{Message: model.Message{Role: "assistant", Content: "done"}, FinishReason: "stop"}, nil
	}}
	a := deferralTestAgentWithProvider(t, fp)
	if _, err := a.Run(context.Background(), "brightness baraw"); err != nil {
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
		if strings.Contains(m.Content, "Brightness task") && strings.Contains(m.Content, "do not tool_search") {
			steer = true
		}
	}
	if !steer {
		t.Fatal("step 1 request must carry the brightness first-action steer")
	}
}

func TestBright894NonBrightnessTurnUnchanged(t *testing.T) {
	a := deferralTestAgent(t)
	if _, err := a.Run(context.Background(), "who sang this song?"); err != nil {
		t.Fatal(err)
	}
	defs := defNameSet(a.toolDefinitions())
	for _, name := range []string{"launch", "ground", "input"} {
		if defs[name] {
			t.Fatalf("non-brightness turn must not pre-reveal %s", name)
		}
	}
}
