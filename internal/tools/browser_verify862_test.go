package tools

// r862 verify862: executor stamps verdict results with the
// task stamp when ctx carries an identity; identity-less
// results are byte-identical to pre-862.

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/taskid"
)

func TestVerify862StampHelper(t *testing.T) {
	id := taskid.Identity{Surface: "telegram", ChatID: 42, UpdateID: 100}
	ctx := taskid.With(context.Background(), id)
	pass := "Browser session (firefox): VERIFY PASS: page on https://x shows \"Free\" (deterministic evidence match, not a model claim)."
	got := stampVerifyTask862(ctx, pass)
	want := pass + "\n[orion-task " + taskid.Stamp(id) + "]"
	if got != want {
		t.Fatalf("stamped PASS = %q want %q", got, want)
	}
	fail := pass + "\nPage: https://x/account"
	if got := stampVerifyTask862(ctx, fail); got != pass+"\n[orion-task "+taskid.Stamp(id)+"]\nPage: https://x/account" {
		t.Fatalf("stamped FAIL shape = %q", got)
	}
	if got := stampVerifyTask862(context.Background(), pass); got != pass {
		t.Fatalf("identity-less must be unchanged, got %q", got)
	}
	// Wiring pins: both verdict producers stamp.
	for file, pin := range map[string]string{
		"browser_session.go":     "stampVerifyTask862(runCtx, verifyResult690(",
		"browser_multileg652.go": "stampVerifyTask862(ctx, text)",
	} {
		src, err := os.ReadFile(file)
		if err != nil || !strings.Contains(string(src), pin) {
			t.Fatalf("%s not wired: %v", file, err)
		}
	}
}
