package core

import (
	"context"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/skills"
	"github.com/irfan/orion/internal/tools"
)

// r549 Lane A shot549: Atlas 0dbd62b9 shot546 LIVE FAIL — ceiling
// 56200, steps7, tool_search+screenshot+code_exec x2+shell_exec x2.
// Screenshot intent must be deterministic like the browser chain:
// pre-revealed + steered at step 1, first detour refused once,
// shell/code own-capture attempts blocked (they bypass the
// screenshot gate + sensitive union and burn the ceiling).

func TestShot549IntentTable(t *testing.T) {
	yes := []string{
		"take a screenshot",
		"screenshot nao",
		"স্ক্রিনশট নাও",
		"screen shot dao",
		"desktop er screenshot dekhao",
		"what is on my screen?",
		"স্ক্রিনে কি আছে দেখাও",
		"show me my screen",
		"capture my screen",
		"screen ta dekhao",
		"take a screenshot of the browser page on the screen",
	}
	no := []string{
		"what is the weather in dhaka today?",
		"open duckduckgo.com and search orion",
		"write a poem about rain",
		"play a song",
		"screen brightness komao",
		// browser1222 live FAIL: explicit browser task whose
		// headless wording contains the weak phrase "on the
		// screen" must not arm the screenshot guard.
		"Use the browser tool (headless only, do not open any visible window on the screen) to navigate to https://duckduckgo.com, search for orion agent, and verify and report the resulting page title and the first result title.",
	}
	for _, s := range yes {
		if !screenshotIntent549(s) {
			t.Errorf("want screenshot intent: %q", s)
		}
	}
	for _, s := range no {
		if screenshotIntent549(s) {
			t.Errorf("want no screenshot intent: %q", s)
		}
	}
}

func TestShot549GuardDetourOnceThenEscape(t *testing.T) {
	s := &toolTurnState{}
	s.shot549.armed = true
	// Screenshot itself is never stubbed.
	if stub, err := s.checkShotForce549("screenshot", `{}`); stub || err != nil {
		t.Fatalf("screenshot call stubbed: stub=%v err=%v", stub, err)
	}
	// First detour (tool_search) refused once.
	stub, err := s.checkShotForce549("tool_search", `{"query":"screenshot"}`)
	if !stub || err != nil {
		t.Fatalf("first detour: stub=%v err=%v, want stub", stub, err)
	}
	// Second detour executes (escape hatch, r404 pattern).
	if stub, err := s.checkShotForce549("web_search", `{"query":"x"}`); stub || err != nil {
		t.Fatalf("second detour stubbed: stub=%v err=%v", stub, err)
	}
}

func TestShot549GuardCaptureBlockedAndTrips(t *testing.T) {
	s := &toolTurnState{}
	s.shot549.armed = true
	stub, err := s.checkShotForce549("shell_exec", `{"command":"gnome-screenshot -f /tmp/x.png"}`)
	if !stub || err != nil {
		t.Fatalf("first capture attempt: stub=%v err=%v, want stub", stub, err)
	}
	// A different capture route after the stub trips the turn.
	stub, err = s.checkShotForce549("code_exec", `{"code":"import pyautogui; pyautogui.screenshot()"}`)
	if stub || err == nil {
		t.Fatalf("second capture attempt: stub=%v err=%v, want loop trip", stub, err)
	}
	if !err.ShotCapture549 {
		t.Fatalf("trip must be the shot-capture leg: %+v", err)
	}
}

func TestShot549GuardCaptureBlockedAfterShotDone(t *testing.T) {
	s := &toolTurnState{}
	s.shot549.armed = true
	s.recordShotOutcome549("screenshot", false, false)
	// Non-capture tools are free after the capture.
	if stub, err := s.checkShotForce549("shell_exec", `{"command":"ls ~/Pictures"}`); stub || err != nil {
		t.Fatalf("plain shell after shot stubbed: stub=%v err=%v", stub, err)
	}
	// Own-capture stays blocked: the image is already delivered.
	stub, err := s.checkShotForce549("shell_exec", `{"command":"spectacle -b -o /tmp/x.png"}`)
	if !stub || err != nil {
		t.Fatalf("capture after shot done: stub=%v err=%v, want stub", stub, err)
	}
}

func TestShot549GuardDenialKeepsCaptureBlock(t *testing.T) {
	s := &toolTurnState{}
	s.shot549.armed = true
	s.recordShotOutcome549("screenshot", false, true) // gate denied
	// Forcing lifts: detours execute (owner refused the capture).
	if stub, err := s.checkShotForce549("web_search", `{"query":"x"}`); stub || err != nil {
		t.Fatalf("detour after denial stubbed: stub=%v err=%v", stub, err)
	}
	// Capture block stays: denial must not be bypassed via shell.
	stub, err := s.checkShotForce549("shell_exec", `{"command":"grim /tmp/x.png"}`)
	if !stub || err != nil {
		t.Fatalf("capture after denial: stub=%v err=%v, want stub", stub, err)
	}
}

func TestShot549GuardUnarmedUntouched(t *testing.T) {
	s := &toolTurnState{}
	if stub, err := s.checkShotForce549("shell_exec", `{"command":"gnome-screenshot"}`); stub || err != nil {
		t.Fatalf("unarmed capture stubbed: stub=%v err=%v", stub, err)
	}
	if stub, err := s.checkShotForce549("tool_search", `{"query":"x"}`); stub || err != nil {
		t.Fatalf("unarmed detour stubbed: stub=%v err=%v", stub, err)
	}
}

func TestShot549PreRevealFirstStep(t *testing.T) {
	reg, err := tools.DefaultRegistry()
	if err != nil {
		t.Fatal(err)
	}
	skillTool, _ := tools.NewSkillTool(skills.NewRegistry())
	reg.Register(skillTool)
	searchTool, _ := tools.NewToolSearchTool(reg)
	reg.Register(searchTool)

	var firstReq model.ChatRequest
	fp := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call == 1 {
			firstReq = req
		}
		return &model.ChatResponse{Message: model.Message{Role: "assistant", Content: "done"}, FinishReason: "stop"}, nil
	}}
	a := newTestAgent(t, testConfig(5), fp, reg, newFakeStore())
	if _, err := a.Run(context.Background(), "screenshot nao, screen e ki ache dekhao"); err != nil {
		t.Fatal(err)
	}
	if !defNameSet(firstReq.Tools)["screenshot"] {
		t.Fatalf("step 1 must offer screenshot pre-revealed, got %v", defNameSet(firstReq.Tools))
	}
	steer := false
	for _, m := range firstReq.Messages {
		if strings.Contains(m.Content, "screenshot tool is already available") {
			steer = true
		}
	}
	if !steer {
		t.Fatal("step 1 request must carry the screenshot first-action steer")
	}
}

// browser1222: browser is a sanctioned tool with its own gate/
// origin proof, not an own-capture bypass — even on an armed
// turn its first call must not be detour-stubbed (stubbing the
// navigate left no snapshot/origin for the next call live).
func TestShot549GuardBrowserNotDetourStubbed1222(t *testing.T) {
	s := &toolTurnState{}
	s.shot549.armed = true
	if stub, err := s.checkShotForce549("browser", `{"action":"navigate","url":"https://duckduckgo.com/"}`); stub || err != nil {
		t.Fatalf("browser navigate detour-stubbed: stub=%v err=%v", stub, err)
	}
	// Own-capture block is unchanged on the armed turn.
	stub, err := s.checkShotForce549("shell_exec", `{"command":"gnome-screenshot -f /tmp/x.png"}`)
	if !stub || err != nil {
		t.Fatalf("own-capture after browser: stub=%v err=%v, want stub", stub, err)
	}
}
