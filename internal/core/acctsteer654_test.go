package core

import (
	"context"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
)

// r654 acctsteer654: the benchmark account ask (Atlas 4df03ca7,
// Spotify Premium cancel class) fell through browserIntent379 —
// no browser word, spotify not webCtx, cancel not a verb — so
// step 1 offered no browser and no steer named the enter_code ->
// chain -> accept_dialog -> verify order the r647-r653 actions
// need. Account turns must pre-reveal browser and ride ONE
// sequence steer; innocents keep today's path.
func TestAcctSteer654IntentTable(t *testing.T) {
	yes := []string{
		"Spotify Premium cancel koro",
		"cancel my Spotify subscription",
		"amar spotify premium ta batil koro",
		"unsubscribe from Netflix premium",
		"downgrade my account plan to free",
		"delete my account",
		"change my subscription plan",
		"spotify account e login koro, code ashle diye dio",
		"log in to my account with the verification code",
		"সাবস্ক্রিপশন বাতিল করো",
	}
	no := []string{
		"spotify premium er dam koto?",
		"play a song on spotify",
		"ekta bangla gan chalao",
		"pause the music",
		"cancel the download",
		"delete the file report.txt",
		"close the window",
		"what is 17*23+5?",
		"open duckduckgo and type dhaka, click search",
		"how do I cancel a subscription in general?",
	}
	for _, s := range yes {
		if !accountTaskIntent654(s) {
			t.Errorf("want account-task intent: %q", s)
		}
	}
	for _, s := range no {
		if accountTaskIntent654(s) {
			t.Errorf("want no account-task intent: %q", s)
		}
	}
	// Disjoint from the media steers that outrank it: a play ask
	// must never arm the account steer.
	if mediaPlayIntent580("Spotify Premium cancel koro") {
		t.Error("account ask must not arm mediaPlay580")
	}
}

func TestAcctSteer654FirstStep(t *testing.T) {
	var firstReq model.ChatRequest
	fp := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call == 1 {
			firstReq = req
		}
		return &model.ChatResponse{Message: model.Message{Role: "assistant", Content: "done"}, FinishReason: "stop"}, nil
	}}
	a := deferralTestAgentWithProvider(t, fp)
	if _, err := a.Run(context.Background(), "Spotify Premium cancel koro"); err != nil {
		t.Fatal(err)
	}
	if !defNameSet(firstReq.Tools)["browser"] {
		t.Fatalf("step 1 must offer browser pre-revealed, got %v", defNameSet(firstReq.Tools))
	}
	steer := ""
	for _, m := range firstReq.Messages {
		if strings.Contains(m.Content, "Account task") {
			steer = m.Content
		}
		if strings.Contains(m.Content, "ONE first call: action=navigate with url+selector") {
			t.Fatal("account turn must not ride the search-flow browser379 steer")
		}
	}
	if steer == "" {
		t.Fatal("step 1 request must carry the account sequence steer")
	}
	// The steer must name the actions in benchmark order.
	order := []string{"navigate", "enter_code", "chain", "accept_dialog", "verify"}
	at := -1
	for _, w := range order {
		i := strings.Index(steer, w)
		if i < 0 {
			t.Fatalf("steer missing %q: %q", w, steer)
		}
		if i < at {
			t.Fatalf("steer names %q out of order: %q", w, steer)
		}
		at = i
	}
	if !strings.Contains(steer, "never claim success") {
		t.Fatalf("steer must forbid claiming success without verify PASS: %q", steer)
	}
}

func TestAcctSteer654NonAccountTurnUnchanged(t *testing.T) {
	a := deferralTestAgent(t)
	if _, err := a.Run(context.Background(), "spotify premium er dam koto?"); err != nil {
		t.Fatal(err)
	}
	if defNameSet(a.toolDefinitions())["browser"] {
		t.Fatal("price question must not pre-reveal browser")
	}
}
