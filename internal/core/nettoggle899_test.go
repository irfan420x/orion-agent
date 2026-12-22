package core

import (
	"context"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
)

// r899 nettoggle899: wifi/bluetooth on/off asks ("wifi
// bondho koro", "bluetooth on koro", "ওয়াইফাই বন্ধ করো")
// armed no pre-reveal intent at main e2e96d12 — the words
// wifi/bluetooth/ওয়াইফাই/ব্লুটুথ appear in no production
// file under internal/core, applaunch582/appinput588 need
// a named-app noun, winclose585's noun set has no
// wifi/bluetooth, computeruse561 needs desktop ctx,
// mediacontrol581 needs a media noun, bright894 needs
// brightness/alo, browser379 needs browser/web ctx — so
// step 1 offered neither launch, ground nor input and the
// turn started with tool_search/skill/shell detours
// (nmcli/rfkill guessing risk, and wifi-off can cut the
// connection the task arrived on). How-to, negations,
// statements, password/settings-open and media shapes
// keep today's path.
func TestNetToggle899IntentTable(t *testing.T) {
	yes := []string{
		"wifi bondho koro",
		"wifi on koro",
		"wifi ta off koro",
		"bluetooth off koro",
		"bluetooth chalu koro",
		"turn off wifi",
		"turn on the bluetooth",
		"enable wifi",
		"disable bluetooth",
		"laptop er wifi bondho koro",
		"wifi off kore dao",
		"ওয়াইফাই বন্ধ করো",
		"ব্লুটুথ চালু করো",
	}
	no := []string{
		"how do i turn off wifi?",
		"wifi kivabe bondho korbo?",
		"don't turn off wifi",
		"wifi bondho koro na",
		"ওয়াইফাই বন্ধ করো না",
		"wifi kaj korche na",
		"wifi password ki?",
		"wifi settings kholo",
		"wifi on ache",
		"wifi slow hoye geche",
		"bluetooth speaker e gan chalao",
		"gan bondho koro",
		"calculator kholo",
	}
	for _, s := range yes {
		if !netToggleIntent899(s) {
			t.Errorf("want net-toggle intent: %q", s)
		}
	}
	for _, s := range no {
		if netToggleIntent899(s) {
			t.Errorf("want no net-toggle intent: %q", s)
		}
	}
}

// The yes shapes must fall through every neighbour intent,
// so exactly one steer rides.
func TestNetToggle899DisjointFromNeighbours(t *testing.T) {
	for _, s := range []string{
		"wifi bondho koro",
		"turn off wifi",
		"bluetooth chalu koro",
		"ওয়াইফাই বন্ধ করো",
	} {
		if !netToggleIntent899(s) {
			t.Errorf("want net-toggle intent: %q", s)
		}
		if appLaunchIntent582(s) || appInputIntent588(s) ||
			winCloseIntent585(s) || winStateIntent587(s) ||
			mediaPlayIntent580(s) || mediaControlIntent581(s) ||
			browserIntent379(s) || computerUseIntent561(s) ||
			screenshotIntent549(s) || brightnessIntent894(s) {
			t.Errorf("net-toggle phrase %q must fall through neighbours: launch=%v input=%v close=%v state=%v play=%v control=%v browser=%v computer=%v shot=%v bright=%v",
				s, appLaunchIntent582(s), appInputIntent588(s),
				winCloseIntent585(s), winStateIntent587(s),
				mediaPlayIntent580(s), mediaControlIntent581(s),
				browserIntent379(s), computerUseIntent561(s),
				screenshotIntent549(s), brightnessIntent894(s))
		}
	}
}

func TestNetToggle899FirstStep(t *testing.T) {
	var firstReq model.ChatRequest
	fp := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call == 1 {
			firstReq = req
		}
		return &model.ChatResponse{Message: model.Message{Role: "assistant", Content: "done"}, FinishReason: "stop"}, nil
	}}
	a := deferralTestAgentWithProvider(t, fp)
	if _, err := a.Run(context.Background(), "wifi bondho koro"); err != nil {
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
		if strings.Contains(m.Content, "Wi-Fi/Bluetooth task") && strings.Contains(m.Content, "do not tool_search") {
			steer = true
		}
	}
	if !steer {
		t.Fatal("step 1 request must carry the net-toggle first-action steer")
	}
}

func TestNetToggle899NonToggleTurnUnchanged(t *testing.T) {
	a := deferralTestAgent(t)
	if _, err := a.Run(context.Background(), "who sang this song?"); err != nil {
		t.Fatal(err)
	}
	defs := defNameSet(a.toolDefinitions())
	for _, name := range []string{"launch", "ground", "input"} {
		if defs[name] {
			t.Fatalf("non-toggle turn must not pre-reveal %s", name)
		}
	}
}
