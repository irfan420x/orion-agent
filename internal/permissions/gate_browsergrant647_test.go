package permissions

import (
	"context"
	"github.com/irfan/orion/internal/taskid"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/irfan/orion/internal/accessmode"
)

// r647: benchmark 4df03ca7 multi-step browser task. In full
// access, one owner approval of a mutating browser call grants
// same-origin/same-chat click/type/chained-navigate for a short
// window, so login->account->cancel->verify is one card per
// origin, not one card per step.
func grant647Gate(t *testing.T, mode accessmode.Mode, approve bool) (*Gate, *atomic.Int64) {
	t.Helper()
	var prompts atomic.Int64
	g := NewGate(nil, nil)
	g.SetAccessMode(mode)
	g.prompter = func(ctx context.Context, req ApprovalRequest) error {
		prompts.Add(1)
		go g.Resolve(req.ID, approve, nil)
		return nil
	}
	return g, &prompts
}

func TestBrowserGrant647SameOriginRepeatsSkipPrompt(t *testing.T) {
	g, prompts := grant647Gate(t, accessmode.Full, true)
	steps := []string{
		`{"action":"type","selector":"input[name=email]","value":"a@b.c","expect_origin":"https://accounts.example.com"}`,
		`{"action":"click","text":"Continue","expect_origin":"https://accounts.example.com"}`,
		`{"action":"type","selector":"input[name=code]","value":"123456","expect_origin":"https://accounts.example.com"}`,
		`{"action":"navigate","url":"https://accounts.example.com/account","text":"Cancel plan"}`,
	}
	for _, args := range steps {
		if ok, reason, _ := g.Check(taskCtx861(42, 42, 1001), "browser", args); !ok {
			t.Fatalf("args %s denied: %s", args, reason)
		}
	}
	if got := prompts.Load(); got != 1 {
		t.Errorf("%d prompts for 4 same-origin steps, want 1", got)
	}
	// Cross-origin still prompts (and then grants that origin).
	if ok, reason, _ := g.Check(taskCtx861(42, 42, 1001), "browser", `{"action":"click","text":"Cancel","expect_origin":"https://www.example.com"}`); !ok {
		t.Fatalf("cross-origin denied: %s", reason)
	}
	if got := prompts.Load(); got != 2 {
		t.Errorf("%d prompts after cross-origin step, want 2", got)
	}
	// Other chat still prompts on a granted origin.
	other := taskCtx861(99, 99, 1001)
	if ok, _, _ := g.Check(other, "browser", steps[1]); !ok {
		t.Fatal("other-chat step denied")
	}
	if got := prompts.Load(); got != 3 {
		t.Errorf("%d prompts after other-chat step, want 3", got)
	}
}

func TestBrowserGrant647DefaultModeAndChatlessNeverGrant(t *testing.T) {
	click := `{"action":"click","text":"Continue","expect_origin":"https://accounts.example.com"}`
	g, prompts := grant647Gate(t, accessmode.Default, true)
	for i := 0; i < 2; i++ {
		if ok, reason, _ := g.Check(taskCtx861(42, 42, 1001), "browser", click); !ok {
			t.Fatalf("default-mode click denied: %s", reason)
		}
	}
	if got := prompts.Load(); got != 2 {
		t.Errorf("default mode: %d prompts for 2 clicks, want 2 (no grant)", got)
	}
	g2, prompts2 := grant647Gate(t, accessmode.Full, true)
	for i := 0; i < 2; i++ {
		if ok, reason, _ := g2.Check(context.Background(), "browser", click); !ok {
			t.Fatalf("chatless click denied: %s", reason)
		}
	}
	if got := prompts2.Load(); got != 2 {
		t.Errorf("chatless: %d prompts for 2 clicks, want 2 (no grant, F-25)", got)
	}
}

func TestBrowserGrant647DeclineAndUnattendedAndCardNotice(t *testing.T) {
	click := `{"action":"click","text":"Continue","expect_origin":"https://accounts.example.com"}`
	g, prompts := grant647Gate(t, accessmode.Full, false)
	if ok, _, _ := g.Check(taskCtx861(42, 42, 1001), "browser", click); ok {
		t.Fatal("declined click approved")
	}
	if ok, _, _ := g.Check(taskCtx861(42, 42, 1001), "browser", click); ok {
		t.Fatal("click after decline approved without grant")
	}
	if got := prompts.Load(); got != 2 {
		t.Errorf("%d prompts after decline, want 2 (decline grants nothing)", got)
	}
	// Unattended never rides a grant.
	g2, _ := grant647Gate(t, accessmode.Full, true)
	if ok, _, _ := g2.Check(taskCtx861(42, 42, 1001), "browser", click); !ok {
		t.Fatal("seed click denied")
	}
	if ok, _, _ := g2.Check(WithUnattendedContext(taskCtx861(42, 42, 1001)), "browser", click); ok {
		t.Error("unattended click rode the grant")
	}
	// Card announces the grant on mutating calls only.
	if s := RequestSummary("browser", click); !strings.Contains(s, "10 minutes") {
		t.Errorf("mutating card lacks grant notice: %q", s)
	}
	if s := RequestSummary("browser", `{"action":"snapshot"}`); strings.Contains(s, "10 minutes") {
		t.Errorf("read-only card carries grant notice: %q", s)
	}
}

func TestBrowserGrantPrunesExpiredTasks(t *testing.T) {
	g := NewGate(nil, nil)
	origin := "https://example.com"
	g.browserGrants647 = map[browserGrant647Key]*browserGrant647{}
	stale := browserGrant647Key{surface: "telegram", chatID: 42, updateID: 1, origin: origin}
	active := browserGrant647Key{surface: "telegram", chatID: 42, updateID: 2, origin: origin}
	g.browserGrants647[stale] = &browserGrant647{expiresAt: time.Now().Add(-time.Minute), usesLeft: 1}
	g.browserGrants647[active] = &browserGrant647{expiresAt: time.Now().Add(time.Minute), usesLeft: 1}
	g.browserGrant647Record(42, taskid.Identity{Surface: "telegram", ChatID: 42, UpdateID: 3}, origin, true)
	if _, ok := g.browserGrants647[stale]; ok {
		t.Fatal("expired task remained in map")
	}
	if _, ok := g.browserGrants647[active]; !ok {
		t.Fatal("live grant was pruned")
	}
	if len(g.browserGrants647) != 2 {
		t.Fatalf("grant count = %d, want 2", len(g.browserGrants647))
	}
}
