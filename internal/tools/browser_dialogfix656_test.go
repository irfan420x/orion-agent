package tools

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

// r656: Vega dialogaccept648 FIX-NEEDED 1+2+4. Accept only a
// confirm from the session's own browsing context whose whole
// sanitized message exactly equals the card-approved text;
// other-context/trivial-text dialogs dismiss fail-closed.

func dialogFix656Call(accepts *[]any) func(context.Context, string, map[string]any) error {
	return func(_ context.Context, _ string, p map[string]any) error {
		*accepts = append(*accepts, p["accept"])
		return nil
	}
}

func TestDialogFix656OtherContextDismissesAndKeepsArm(t *testing.T) {
	now := time.Now()
	arm := newDialogAcceptArm648(7, "https://www.spotify.com", "Cancel your subscription?", now)
	var accepts []any
	call := dialogFix656Call(&accepts)
	// Other tab / child context: matching confirm must dismiss.
	ev := handleUserPrompt648(context.Background(), "ctx-own",
		json.RawMessage(`{"context":"ctx-other-tab","type":"confirm","message":"Cancel your subscription?"}`), call, arm, now)
	if len(accepts) != 1 || accepts[0] != false || !strings.Contains(ev, "dismissed") {
		t.Fatalf("other-context confirm must dismiss: %v %q", accepts, ev)
	}
	// Empty event context and empty own context also fail closed.
	handleUserPrompt648(context.Background(), "ctx-own",
		json.RawMessage(`{"type":"confirm","message":"Cancel your subscription?"}`), call, arm, now)
	handleUserPrompt648(context.Background(), "",
		json.RawMessage(`{"context":"ctx-own","type":"confirm","message":"Cancel your subscription?"}`), call, arm, now)
	if accepts[1] != false || accepts[2] != false {
		t.Fatalf("unbound-context confirm must dismiss: %v", accepts)
	}
	// Arm not spent by any of those: own-context exact confirm accepts.
	handleUserPrompt648(context.Background(), "ctx-own",
		json.RawMessage(`{"context":"ctx-own","type":"confirm","message":"Cancel your subscription?"}`), call, arm, now)
	if accepts[3] != true {
		t.Fatalf("own-context confirm after other-context dismissals must accept: %v", accepts)
	}
}

func TestDialogFix656ExactMatchOnly(t *testing.T) {
	now := time.Now()
	cases := []struct{ armText, msg string }{
		{"?", "Delete everything?"},
		{"Cancel", "Cancel and DELETE your account forever?"},
		{" ", "Cancel your subscription?"},
		{"Cancel?", "Cancel? Really?"},
		{"Cancel?", "Really cancel?"},
	}
	for _, tc := range cases {
		arm := newDialogAcceptArm648(7, "https://example.com", tc.armText, now)
		var accepts []any
		params, _ := json.Marshal(map[string]string{
			"context": "c", "type": "confirm", "message": tc.msg})
		handleUserPrompt648(context.Background(), "c", params,
			dialogFix656Call(&accepts), arm, now)
		if len(accepts) != 1 || accepts[0] != false {
			t.Fatalf("arm %q must not accept %q: %v", tc.armText, tc.msg, accepts)
		}
	}
	// Exact whole message (modulo evidence sanitization) accepts.
	arm := newDialogAcceptArm648(7, "https://example.com", "  Cancel?  ", now)
	var accepts []any
	handleUserPrompt648(context.Background(), "c",
		json.RawMessage(`{"context":"c","type":"confirm","message":"Cancel?"}`),
		dialogFix656Call(&accepts), arm, now)
	if accepts[0] != true {
		t.Fatalf("exact sanitized message must accept: %v", accepts)
	}
}

// Wiring pin (fix 4): the arm is installed only after the origin
// re-check (click/chain) and after the landed-origin check
// (navigate chain) — never at connect time.
func TestDialogFix656InstallAfterOriginCheckPin(t *testing.T) {
	sess, err := os.ReadFile("browser_session.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(sess)
	install := strings.Index(s, "installDialogAccept656(")
	originRefusal := strings.Index(s, "no longer on the approved origin")
	if install < 0 || originRefusal < 0 || install < originRefusal {
		t.Fatalf("click/chain install must follow origin re-check: install=%d refusal=%d", install, originRefusal)
	}
	if strings.Contains(s, "bc.dialogAccept648 = t.consumeDialogAccept648(") {
		t.Fatal("connect-time arm install must be gone")
	}
	chain, err := os.ReadFile("browser_oneturn379b.go")
	if err != nil {
		t.Fatal(err)
	}
	c := string(chain)
	ci := strings.Index(c, "installDialogAccept656(")
	landed := strings.Index(c, "landed on a different origin")
	if ci < 0 || landed < 0 || ci < landed {
		t.Fatalf("navigate-chain install must follow landed-origin check: install=%d landed=%d", ci, landed)
	}
}
