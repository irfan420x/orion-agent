package tools

import (
	"os"
	"strings"
	"testing"
)

// r690: deferred verify689 lean gap. Standalone verify discarded
// the pass bool and always appended the lean snapshot, resent in
// history on every later step. Chain assert_text PASS already
// omits the dump (r682) and core r655 parses only the anchored
// first line, so PASS (default caps) returns the verdict line
// only; FAIL keeps the snapshot for diagnosis and an explicit
// max_chars is honoured exactly (dump kept), leansnap653
// contract. Dialog evidence stays on the verdict line.
func TestVerifyResult690PassOmitsSnapshot(t *testing.T) {
	const snap = "Page: https://www.spotify.com/account\n" +
		"Origin: https://www.spotify.com\n\nSpotify Free\n" +
		"Interactive elements:\n- [e1] button \"Log out\"\n"
	pass := `VERIFY PASS: page on https://www.spotify.com shows "Spotify Free" (deterministic evidence match, not a model claim).`
	fail := `VERIFY FAIL: expected state "Spotify Free" NOT verified on https://www.spotify.com — page evidence does not show it; do not claim success, snapshot and check what state the page is actually in.`
	dialog := " Dialog dismissed: \"Are you sure?\""

	// PASS, default caps: verdict line only, no dump, dialog kept.
	got := verifyResult690("firefox", pass, true, dialog, snap, false)
	want := "Browser session (firefox): " + pass + dialog
	if got != want {
		t.Errorf("PASS default =\n%q\nwant\n%q", got, want)
	}
	if strings.Contains(got, "Interactive elements") ||
		strings.Contains(got, "\n") {
		t.Errorf("PASS default still carries snapshot dump: %q", got)
	}
	// PASS, explicit max_chars: dump kept, old format byte-exact.
	if got := verifyResult690("firefox", pass, true, "", snap, true); got !=
		"Browser session (firefox): "+pass+"\n"+snap {
		t.Errorf("PASS explicit = %q, want verdict + snapshot", got)
	}
	// FAIL: snapshot kept for diagnosis, explicit or not.
	for _, explicit := range []bool{false, true} {
		if got := verifyResult690("firefox", fail, false, dialog, snap, explicit); got !=
			"Browser session (firefox): "+fail+dialog+"\n"+snap {
			t.Errorf("FAIL explicit=%v = %q, want verdict + snapshot",
				explicit, got)
		}
	}
	// Wiring pin: the standalone verify case must pass the real
	// pass bool into the core, not discard it (a dropped wiring
	// leg must fail here, not pass on a comment mention).
	src, err := os.ReadFile("browser_session.go")
	if err != nil {
		t.Fatal(err)
	}
	// Failure analysis (green run 1): the wiring call spans two
	// lines, so a single-line pin missed MaxCharsExplicit on
	// the continuation line. Pin over non-comment code joined,
	// anchored on the exact call head so a comment or fallback
	// string cannot satisfy it.
	var codeLines []string
	for _, line := range strings.Split(string(src), "\n") {
		code := strings.TrimSpace(line)
		if strings.HasPrefix(code, "//") {
			continue
		}
		if strings.Contains(code, "verdict, _ :=") {
			t.Errorf("verify case still discards pass bool: %s", code)
		}
		codeLines = append(codeLines, code)
	}
	joined := strings.Join(codeLines, " ")
	wired := strings.Contains(joined,
		"verifyResult690(conn.engine(), verdict, pass,") &&
		strings.Contains(joined, "snap, a.MaxCharsExplicit)")
	if !wired {
		t.Error("browser_session.go verify case not wired to verifyResult690 with pass + MaxCharsExplicit")
	}
}
