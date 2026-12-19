package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/irfan/orion/internal/browserargs"
)

// r648: owner-armed one-shot confirm accept. Default dismiss
// (r319) is unchanged; accept only for the first confirm whose
// message contains the exact text the owner card approved, on
// the armed origin/chat, inside the TTL.

func TestDialogAccept648HandlerAcceptsArmedConfirmOnce(t *testing.T) {
	now := time.Now()
	arm := newDialogAcceptArm648(7, "https://www.spotify.com", "Cancel your subscription?", now)
	var accepts []any
	call := func(_ context.Context, _ string, p map[string]any) error {
		accepts = append(accepts, p["accept"])
		return nil
	}
	ev := handleUserPrompt648(context.Background(), "ctx-1",
		json.RawMessage(`{"context":"ctx-1","type":"confirm","message":"Cancel your subscription?"}`), call, arm, now)
	if len(accepts) != 1 || accepts[0] != true {
		t.Fatalf("armed confirm must accept once: %v", accepts)
	}
	if !strings.Contains(ev, "accepted") || !strings.Contains(ev, "Cancel your subscription?") {
		t.Fatalf("evidence = %q", ev)
	}
	// One-shot: the identical second confirm dismisses.
	ev = handleUserPrompt648(context.Background(), "ctx-1",
		json.RawMessage(`{"context":"ctx-1","type":"confirm","message":"Cancel your subscription?"}`), call, arm, now)
	if accepts[1] != false || !strings.Contains(ev, "dismissed") {
		t.Fatalf("second confirm must dismiss: %v %q", accepts, ev)
	}
}

func TestDialogAccept648InnocentsDismiss(t *testing.T) {
	now := time.Now()
	cases := []struct{ name, params string }{
		{"alert", `{"context":"c","type":"alert","message":"Cancel your subscription?"}`},
		{"prompt", `{"context":"c","type":"prompt","message":"Cancel your subscription?","defaultValue":"SECRET"}`},
		{"beforeunload", `{"context":"c","type":"beforeunload","message":"Cancel your subscription?"}`},
		{"mismatch", `{"context":"c","type":"confirm","message":"Delete your account forever?"}`},
		{"malformed", `{bad`},
	}
	for _, tc := range cases {
		arm := newDialogAcceptArm648(7, "https://example.com", "Cancel your subscription?", now)
		var got any
		call := func(_ context.Context, _ string, p map[string]any) error { got = p["accept"]; return nil }
		ev := handleUserPrompt648(context.Background(), "c", json.RawMessage(tc.params), call, arm, now)
		if got != false {
			t.Fatalf("%s must dismiss, accept=%v ev=%q", tc.name, got, ev)
		}
		if strings.Contains(ev, "SECRET") {
			t.Fatalf("%s leaked defaultValue: %q", tc.name, ev)
		}
	}
	// Nil arm = r319 behaviour exactly.
	var got any
	call := func(_ context.Context, _ string, p map[string]any) error { got = p["accept"]; return nil }
	handleUserPrompt648(context.Background(), "c",
		json.RawMessage(`{"context":"c","type":"confirm","message":"Cancel your subscription?"}`), call, nil, now)
	if got != false {
		t.Fatalf("nil arm must dismiss: %v", got)
	}
	// Alert does not burn the arm; the later matching confirm accepts.
	arm := newDialogAcceptArm648(7, "https://example.com", "Cancel?", now)
	handleUserPrompt648(context.Background(), "c",
		json.RawMessage(`{"context":"c","type":"alert","message":"hi"}`), call, arm, now)
	handleUserPrompt648(context.Background(), "c",
		json.RawMessage(`{"context":"c","type":"confirm","message":"Cancel?"}`), call, arm, now)
	if got != true {
		t.Fatalf("confirm after alert must still accept: %v", got)
	}
	// Mismatched confirm burns the arm (fail closed, no fishing).
	arm = newDialogAcceptArm648(7, "https://example.com", "Cancel?", now)
	handleUserPrompt648(context.Background(), "c",
		json.RawMessage(`{"context":"c","type":"confirm","message":"Other?"}`), call, arm, now)
	handleUserPrompt648(context.Background(), "c",
		json.RawMessage(`{"context":"c","type":"confirm","message":"Cancel?"}`), call, arm, now)
	if got != false {
		t.Fatalf("arm must be spent by first confirm: %v", got)
	}
	// Expired arm never accepts.
	arm = newDialogAcceptArm648(7, "https://example.com", "Cancel?", now)
	handleUserPrompt648(context.Background(), "c",
		json.RawMessage(`{"context":"c","type":"confirm","message":"Cancel?"}`), call, arm,
		now.Add(dialogAccept648TTL+time.Second))
	if got != false {
		t.Fatalf("expired arm must dismiss: %v", got)
	}
}

func TestDialogAccept648ArmStoreBinding(t *testing.T) {
	now := time.Now()
	tool := &browserTool{deps: BrowserDeps{SessionEnabled: true}, now: func() time.Time { return now }}
	// Arming through executeSession needs no dial.
	a, err := browserargs.Parse([]byte(
		`{"action":"accept_dialog","expect_origin":"https://www.spotify.com","text":"Cancel your subscription?"}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	res, err := tool.executeSession(context.Background(), a)
	if err != nil {
		t.Fatalf("arm: %v", err)
	}
	if !strings.Contains(res.Text, "armed") || !strings.Contains(res.Text, "https://www.spotify.com") {
		t.Fatalf("arm result = %q", res.Text)
	}
	// Wrong origin / wrong chat do not consume.
	if tool.consumeDialogAccept648(0, "https://evil.example", now) != nil {
		t.Fatal("wrong origin consumed arm")
	}
	if tool.consumeDialogAccept648(99, "https://www.spotify.com", now) != nil {
		t.Fatal("wrong chat consumed arm")
	}
	arm := tool.consumeDialogAccept648(0, "https://www.spotify.com", now)
	if arm == nil {
		t.Fatal("matching consume returned nil")
	}
	if tool.consumeDialogAccept648(0, "https://www.spotify.com", now) != nil {
		t.Fatal("arm consumed twice")
	}
	// Expired arm is cleared, not handed out.
	tool.armDialogAccept648(0, "https://www.spotify.com", "Cancel?", now)
	if tool.consumeDialogAccept648(0, "https://www.spotify.com", now.Add(dialogAccept648TTL+time.Second)) != nil {
		t.Fatal("expired arm handed out")
	}
}
