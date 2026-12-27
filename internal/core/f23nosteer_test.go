package core

import (
	"context"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
)

// F23 part 1: the agent.go cascade no longer phrase-matches
// media/window/download-open/app/dark/brightness/network/
// computer/browser/direct intent to pre-reveal tools or inject
// an imposed first-action steer. The provider interprets
// BN/EN/Banglish, negation, quotation and multi-task requests;
// tool discovery stays available (optional) via the tool_search
// catalog hint in its schema. Weather (F21) and screenshot
// (F18) lanes are out of this slice and keep their steers.

// f23Steers are the imposed steer texts that must never ride a
// first provider request for the domains above.
func f23Steers(input string) []string {
	return []string{
		mediaPlaySteer878(input),
		mediaControlFirstActionSteer581,
		winStateFirstActionSteer587,
		browserFirstActionSteer379,
		dlOpenSteer896(input),
		appLaunchFirstActionSteer582,
		winCloseFirstActionSteer585,
		appInputFirstActionSteer588,
		darkFirstActionSteer900,
		brightnessFirstActionSteer894,
		netToggleFirstActionSteer899,
		computerUseFirstActionSteer561,
		directSteer1341,
	}
}

func TestF23NoSteerFirstStep(t *testing.T) {
	inputs := []string{
		"একটা বাংলা গান চালাও",                  // BN media play
		"play a Bengali song on youtube",        // EN media play
		"gan bondho koro",                       // Banglish media control
		"gan bondho koro na, cholte dao",        // Banglish negation
		"do not pause the music",                // EN negation
		"গান বন্ধ করো না",                       // BN negation
		"calculator ta maximize koro",           // window state
		"window ta bondho koro",                 // window close
		"Downloads folder kholo",                // download/open
		"calculator kholo",                      // app launch
		"notepad e hello lekho",                 // app input
		"dark mode on koro",                     // dark
		"brightness baraw",                      // brightness
		"wifi bondho koro",                      // network
		"spotify te login kore code ta dao",     // browser/account
		"desktop e settings khule wifi on koro", // computer use
		"\"calculator kholo\" mane ki?",         // quotation / how
		"dark mode on koro, brightness-o baraw", // two tasks
		"gan chalao ar calculator kholo",        // two tasks
		"hi",                                    // direct/greeting shape
		"হাই",                                   // direct BN shape
	}
	for _, input := range inputs {
		var firstReq model.ChatRequest
		fp := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
			if call == 1 {
				firstReq = req
			}
			return &model.ChatResponse{Message: model.Message{Role: "assistant", Content: "ok"}, FinishReason: "stop"}, nil
		}}
		a := deferralTestAgentWithProvider(t, fp)
		if _, err := a.Run(context.Background(), input); err != nil {
			t.Fatalf("%q: %v", input, err)
		}
		for _, m := range firstReq.Messages {
			for _, steer := range f23Steers(input) {
				if steer != "" && strings.Contains(m.Content, steer) {
					t.Errorf("%q: first request carries imposed steer %.60q", input, steer)
				}
			}
		}
		defs := defNameSet(firstReq.Tools)
		for _, name := range []string{"browser", "input", "ground", "launch"} {
			if defs[name] {
				t.Errorf("%q: deferred tool %s pre-revealed on step 1, want tool_search discovery", input, name)
			}
		}
		if !defs["tool_search"] {
			t.Errorf("%q: tool_search must stay offered (optional hint capability)", input)
		}
		// The tool_search schema catalog is the capability hint:
		// it names the deferred desktop/browser tools.
		for _, d := range firstReq.Tools {
			if d.Name == "tool_search" {
				for _, hint := range []string{"browser:", "ground:", "input:", "launch:"} {
					if !strings.Contains(d.Description, hint) {
						t.Errorf("%q: tool_search catalog missing hint %q", input, hint)
					}
				}
			}
		}
		// User message reaches the provider verbatim.
		found := false
		for _, m := range firstReq.Messages {
			if m.Role == "user" && m.Content == input {
				found = true
			}
		}
		if !found {
			t.Errorf("%q: user message not verbatim in first request", input)
		}
	}
}

// Two-task request: both legs run in the provider-chosen order
// via tool_search reveals; no cascade priority imposes one.
func TestF23MultiTaskProviderOrder(t *testing.T) {
	var reqs []model.ChatRequest
	fp := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		reqs = append(reqs, req)
		switch call {
		case 1:
			return &model.ChatResponse{Message: model.Message{Role: "assistant", ToolCalls: []model.ToolCall{
				{ID: "c1", Name: "tool_search", Arguments: `{"query":"launch"}`},
			}}, FinishReason: "tool_calls"}, nil
		case 2:
			return &model.ChatResponse{Message: model.Message{Role: "assistant", ToolCalls: []model.ToolCall{
				{ID: "c2", Name: "tool_search", Arguments: `{"query":"browser"}`},
			}}, FinishReason: "tool_calls"}, nil
		default:
			return &model.ChatResponse{Message: model.Message{Role: "assistant", Content: "both ready"}, FinishReason: "stop"}, nil
		}
	}}
	a := deferralTestAgentWithProvider(t, fp)
	answer, err := a.Run(context.Background(), "gan chalao ar calculator kholo")
	if err != nil {
		t.Fatal(err)
	}
	if answer != "both ready" {
		t.Fatalf("answer = %q, want provider final", answer)
	}
	if len(reqs) != 3 {
		t.Fatalf("provider calls = %d, want 3", len(reqs))
	}
	if !defNameSet(reqs[1].Tools)["launch"] {
		t.Error("step 2 must offer launch after provider tool_search")
	}
	if !defNameSet(reqs[2].Tools)["browser"] || !defNameSet(reqs[2].Tools)["launch"] {
		t.Error("step 3 must offer both revealed tools (second leg not dropped)")
	}
}

// Negation / quotation: provider decides no action; the loop
// executes nothing and delivers the provider answer in one call.
func TestF23NegationQuoteNoAction(t *testing.T) {
	for _, input := range []string{
		"gan bondho koro na",
		"গান বন্ধ করো না",
		"do not turn wifi off",
		"\"dark mode on koro\" — ei kotha tar mane ki?",
	} {
		fp := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
			return &model.ChatResponse{Message: model.Message{Role: "assistant", Content: "thik ache, kichu korlam na"}, FinishReason: "stop"}, nil
		}}
		a := deferralTestAgentWithProvider(t, fp)
		answer, err := a.Run(context.Background(), input)
		if err != nil {
			t.Fatalf("%q: %v", input, err)
		}
		if answer != "thik ache, kichu korlam na" {
			t.Errorf("%q: answer = %q, want provider answer verbatim", input, answer)
		}
		if fp.chatCalls != 1 {
			t.Errorf("%q: provider calls = %d, want 1 (no imposed action leg)", input, fp.chatCalls)
		}
	}
}
