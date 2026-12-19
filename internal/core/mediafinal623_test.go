package core

import (
	"strings"
	"testing"
)

// mediafinal623 (Atlas 629fdc54 live FAIL): the chain leg's verdict
// must end the turn deterministically — rewrite once, record the
// outcome, deliver title/play final with NO provider final call and
// no repeat navigate. Title is the owner's, not redacted.
const mediaChainArgs623 = `{"action":"navigate","url":"https://www.youtube.com/results?search_query=bangla+song","selector":"ytd-video-renderer a#video-title","wait_ms":2000}`

func armed623(t *testing.T) toolTurnState {
	t.Helper()
	var st toolTurnState
	st.armMediaChain583("ekta bangla gan chalao")
	if out := st.rewriteMediaChain583("browser", `{"action":"navigate","url":"https://www.youtube.com/"}`); out == "" {
		t.Fatal("first navigate not rewritten")
	}
	return st
}

func TestMediaFinal623RewriteOnceOnly(t *testing.T) {
	st := armed623(t)
	if out := st.rewriteMediaChain583("browser", `{"action":"navigate","url":"https://www.youtube.com/results?search_query=x"}`); out != "" {
		t.Errorf("second navigate rewritten again: %s (repeat-navigate loop)", out)
	}
	if out := st.rewriteMediaChain583("browser", `{"action":"snapshot"}`); out != "" {
		t.Errorf("snapshot rewritten after chain leg: %s", out)
	}
}

func TestMediaFinal623OpenedVerdictFinal(t *testing.T) {
	st := armed623(t)
	st.recordMediaOutcome623("browser", mediaChainArgs623, false, false,
		`Browser page: https://www.youtube.com/results?search_query=bangla+song; media chain opened first video result "Tumi Robe Nirobe | Rabindra Sangeet" at https://www.youtube.com/watch?v=abc123XYZ_- (title verified on the watch page). Answer from this verdict; do not snapshot or click.`)
	final := st.mc583.final
	if final == "" {
		t.Fatal("opened verdict produced no deterministic final")
	}
	for _, want := range []string{"Tumi Robe Nirobe | Rabindra Sangeet", "https://www.youtube.com/watch?v=abc123XYZ_-", "verified"} {
		if !strings.Contains(final, want) {
			t.Errorf("final %q missing %q", final, want)
		}
	}
	if strings.Contains(final, "redacted") {
		t.Errorf("final title redacted for owner: %q", final)
	}
	if !st.mc583.done {
		t.Error("mc583.done not set on opened verdict")
	}
}

func TestMediaFinal623NotOpenedAndDeniedFinals(t *testing.T) {
	st := armed623(t)
	st.recordMediaOutcome623("browser", mediaChainArgs623, false, false,
		`head; media chain NOT opened: no video result found; navigate results with a different search_query to retry.`)
	if !strings.Contains(st.mc583.final, "no video result found") || strings.Contains(st.mc583.final, "retry") {
		t.Errorf("NOT-opened final = %q, want honest reason, no retry invitation", st.mc583.final)
	}

	st2 := armed623(t)
	st2.recordMediaOutcome623("browser", mediaChainArgs623, true, true, "denied by owner")
	if st2.mc583.final == "" || strings.Contains(strings.ToLower(st2.mc583.final), "playing") {
		t.Errorf("gate-denied final = %q, want honest non-playing final", st2.mc583.final)
	}

	// Non-chain / non-media outcomes never set a final.
	var st3 toolTurnState
	st3.recordMediaOutcome623("browser", mediaChainArgs623, false, false,
		`media chain opened first video result "X" at https://www.youtube.com/watch?v=abc`)
	if st3.mc583.final != "" {
		t.Errorf("unarmed turn got media final %q", st3.mc583.final)
	}
	st4 := armed623(t)
	st4.recordMediaOutcome623("browser", `{"action":"navigate","url":"https://example.com/"}`, false, false, "ok")
	if st4.mc583.final != "" {
		t.Errorf("non-chain browser call set media final %q", st4.mc583.final)
	}
}
