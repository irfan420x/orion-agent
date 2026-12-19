package tools

// r653 lane A leansnap653 (browser gap #5, benchmark 4df03ca7):
// plain navigate/snapshot/verify/enter_code returned the full
// default snapshot (8000 chars + 100 elements) every step,
// resent in history on every later step. Default is now lean
// (2000/50, truncation named); explicit max_chars honoured
// exactly; verify verdict computed over full page evidence
// while returned evidence stays lean.

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/browserargs"
)

func bigSnap653() string {
	var b strings.Builder
	b.WriteString(`{"title":"ZebraTitle","url":"https://example.com/account","text":"`)
	b.WriteString(strings.Repeat("account page text ", 500)) // 9000 chars
	b.WriteString(`Spotify Free TAILMARKER","elements":[`)
	for i := 0; i < 80; i++ {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, `{"tag":"a","text":"Link %d","selector":"#l%d","href":"https://example.com/%d"}`, i, i, i)
	}
	b.WriteString(`]}`)
	return b.String()
}

func TestLeanSnapshotCaps653(t *testing.T) {
	// Default: lean.
	text, elems := leanSnapshotCaps653(browserargs.Args{Action: "snapshot", MaxChars: 8000})
	if text != 2000 || elems != 50 {
		t.Errorf("default caps = %d/%d, want 2000/50", text, elems)
	}
	// Explicit max_chars honoured exactly, elements full.
	text, elems = leanSnapshotCaps653(browserargs.Args{
		Action: "snapshot", MaxChars: 8000, MaxCharsExplicit: true})
	if text != 8000 || elems != maxSnapshotElements {
		t.Errorf("explicit caps = %d/%d, want 8000/%d", text, elems, maxSnapshotElements)
	}
	// Explicit small max_chars honoured, not raised to lean cap.
	text, _ = leanSnapshotCaps653(browserargs.Args{
		Action: "snapshot", MaxChars: 500, MaxCharsExplicit: true})
	if text != 500 {
		t.Errorf("explicit small caps text = %d, want 500", text)
	}
	// Innocent: chain caps unchanged (costtrim420).
	text, elems = chainSnapshotCaps420(browserargs.Args{Action: "navigate", MaxChars: 8000})
	if text != 2000 || elems != 25 {
		t.Errorf("chain caps = %d/%d, want 2000/25 unchanged", text, elems)
	}
}

func TestLeanSessionSnapshotDefault653(t *testing.T) {
	swapResolver(t, publicResolver())
	tool := sessionTool(1)
	conn := &stubChainConn379b{
		loc:     "https://example.com/account",
		replies: []string{bigSnap653()},
	}
	out, _, err := tool.leanSessionSnapshot653(context.Background(), conn,
		browserargs.Args{Action: "snapshot", MaxChars: 8000})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "TAILMARKER") {
		t.Errorf("default snapshot kept full 8k text (%d chars)", len(out))
	}
	if !strings.Contains(out, "truncated: showing 2000 of") ||
		!strings.Contains(out, "raise max_chars") {
		t.Errorf("text truncation escape missing:\n%.400s", out)
	}
	if !strings.Contains(out, "elements truncated: showing 50 of 80") {
		t.Errorf("elements truncation note missing")
	}
	if strings.Contains(out, "selector=#l79") || !strings.Contains(out, "selector=#l49") {
		t.Errorf("element cap wrong (want first 50 shown)")
	}
	if len(out) > 6500 {
		t.Errorf("default snapshot = %d chars, want <=6500 (was ~14k)", len(out))
	}
	t.Logf("default snapshot chars=%d", len(out))
}

func TestLeanSessionSnapshotExplicit653(t *testing.T) {
	swapResolver(t, publicResolver())
	tool := sessionTool(1)
	conn := &stubChainConn379b{
		loc:     "https://example.com/account",
		replies: []string{bigSnap653()},
	}
	out, _, err := tool.leanSessionSnapshot653(context.Background(), conn,
		browserargs.Args{Action: "snapshot", MaxChars: 32000, MaxCharsExplicit: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "TAILMARKER") || !strings.Contains(out, "selector=#l79") {
		t.Errorf("explicit max_chars=32000 not honoured (%d chars)", len(out))
	}
	if strings.Contains(out, "elements truncated") {
		t.Errorf("explicit snapshot truncated elements")
	}
}

// Verify ability: state text past the lean display cap (and
// past the old 8000 display cap) still verifies, because the
// verdict evidence is the full page text + element labels.
func TestLeanVerifyFullEvidence653(t *testing.T) {
	swapResolver(t, publicResolver())
	tool := sessionTool(1)
	conn := &stubChainConn379b{
		loc:     "https://example.com/account",
		replies: []string{bigSnap653()},
	}
	out, evidence, err := tool.leanSessionSnapshot653(context.Background(), conn,
		browserargs.Args{Action: "verify", MaxChars: 8000})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "Spotify Free") {
		t.Errorf("returned evidence not lean (%d chars)", len(out))
	}
	verdict, ok := verifyState650("Spotify Free", "https://example.com", evidence)
	if !ok || !strings.HasPrefix(verdict, "VERIFY PASS") {
		t.Errorf("full-evidence verdict = %q ok=%v, want PASS", verdict, ok)
	}
	// Innocent: absent state still fails closed on full evidence.
	if _, ok := verifyState650("Spotify Premium", "https://example.com", evidence); ok {
		t.Error("absent state passed on full evidence")
	}
	// Innocent: title/header words alone are not evidence.
	if _, ok := verifyState650("ZebraTitle", "https://example.com", evidence); ok {
		t.Error("title-only match passed")
	}
}

// r658: production verify evidence must carry the snapshot
// Origin header (core binds it) and must not merge element
// labels into body evidence (affordance != state).
func TestLeanVerifyEvidenceOriginElements658(t *testing.T) {
	swapResolver(t, publicResolver())
	tool := sessionTool(1)
	reply := `{"title":"Account","url":"https://example.com/account",` +
		`"text":"Your plan Spotify Premium","elements":[` +
		`{"tag":"button","text":"Switch to Spotify Free","selector":"#s"}]}`
	conn := &stubChainConn379b{
		loc:     "https://example.com/account",
		replies: []string{reply},
	}
	_, evidence, err := tool.leanSessionSnapshot653(context.Background(), conn,
		browserargs.Args{Action: "verify", MaxChars: 8000})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(evidence, "Origin: https://example.com\n") {
		t.Errorf("evidence missing origin header: %q", evidence)
	}
	if strings.Contains(evidence, "Switch to Spotify Free") {
		t.Errorf("element label merged into evidence: %q", evidence)
	}
	if _, ok := verifyState650("Spotify Free", "https://example.com", evidence); ok {
		t.Error("premium page with switch affordance passed verify")
	}
	if _, ok := verifyState650("Spotify Premium", "https://example.com", evidence); !ok {
		t.Error("body state on bound origin refused")
	}
}
