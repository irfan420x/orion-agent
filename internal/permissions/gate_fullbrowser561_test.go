package permissions

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/irfan/orion/internal/accessmode"
)

// r561: Atlas pivot 4b193ee7 priority 3 — full access must not
// block ordinary browser work with a fresh prompt every call,
// while mutating session actions (click/type/chained navigate)
// still prompt every time.
func TestFullBrowser561OrdinaryAutoAllowsInFullOnly(t *testing.T) {
	ordinary := []string{
		`{"action":"extract","url":"https://example.com/"}`,
		`{"action":"auto","url":"https://example.com/"}`,
		`{"action":"navigate","url":"https://example.com/"}`,
		`{"action":"snapshot"}`,
		`{"action":"scroll","direction":"down","expect_origin":"https://example.com"}`,
	}
	for _, mode := range []accessmode.Mode{accessmode.Full, accessmode.Default} {
		var prompts atomic.Int64
		g := NewGate(nil, nil)
		g.SetAccessMode(mode)
		base := approvingPrompter(g, nil)
		g.prompter = func(ctx context.Context, req ApprovalRequest) error {
			prompts.Add(1)
			return base(ctx, req)
		}
		for _, args := range ordinary {
			before := prompts.Load()
			ok, reason, _ := g.Check(context.Background(), "browser", args)
			if !ok {
				t.Errorf("mode %q args %s: denied %q", mode, args, reason)
			}
			want := int64(1)
			if mode.Full() {
				want = 0
			}
			if got := prompts.Load() - before; got != want {
				t.Errorf("mode %q args %s: %d prompts, want %d", mode, args, got, want)
			}
		}
	}
}

func TestFullBrowser561MutatingStillPromptsInFull(t *testing.T) {
	mutating := []string{
		`{"action":"click","text":"Search","expect_origin":"https://example.com"}`,
		`{"action":"type","selector":"input[name=q]","value":"dhaka","expect_origin":"https://example.com"}`,
		`{"action":"navigate","url":"https://example.com/","selector":"input[name=q]","value":"dhaka","text":"Search"}`,
		`{"action":"navigate","url":"https://example.com/","text":"Search"}`,
		`{"action":"bogus"}`,
		`not json`,
	}
	var prompts atomic.Int64
	g := NewGate(nil, nil)
	g.SetAccessMode(accessmode.Full)
	base := approvingPrompter(g, nil)
	g.prompter = func(ctx context.Context, req ApprovalRequest) error {
		prompts.Add(1)
		return base(ctx, req)
	}
	for _, args := range mutating {
		before := prompts.Load()
		if ok, reason, _ := g.Check(context.Background(), "browser", args); !ok {
			t.Errorf("args %s: denied %q", args, reason)
		}
		if got := prompts.Load() - before; got != 1 {
			t.Errorf("args %s: %d prompts, want exactly 1 in full mode", args, got)
		}
	}
}

func TestFullBrowser561DenyRuleAndUnattendedWin(t *testing.T) {
	rules := NewRuleStore("")
	if err := rules.Set("browser", ActionDeny); err != nil {
		t.Fatal(err)
	}
	var prompts atomic.Int64
	g := NewGate(rules, func(ctx context.Context, req ApprovalRequest) error {
		prompts.Add(1)
		return nil
	})
	g.SetAccessMode(accessmode.Full)
	if ok, _, _ := g.Check(ctxWithChat(t), "browser", `{"action":"navigate","url":"https://example.com/"}`); ok {
		t.Error("deny rule must win over full-access ordinary-browser auto-allow")
	}
	if prompts.Load() != 0 {
		t.Error("deny rule must not prompt")
	}

	g2 := NewGate(nil, func(ctx context.Context, req ApprovalRequest) error {
		prompts.Add(1)
		return nil
	})
	g2.SetAccessMode(accessmode.Full)
	if ok, _, _ := g2.Check(unattendedCtx(t), "browser", `{"action":"navigate","url":"https://example.com/"}`); ok {
		t.Error("unattended turn must never auto-allow ordinary browser")
	}
	if prompts.Load() != 0 {
		t.Error("unattended turn must not prompt")
	}
}
