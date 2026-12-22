package core

// r867 penddate867: the chain assert PASS verdict may carry
// the executor's pending-change suffix (verifyState650). The
// deterministic final must still fire and carry the date to
// the owner; any other tail after the PASS template fails
// closed exactly as before.

import (
	"strings"
	"testing"
)

func TestChainPendDate867(t *testing.T) {
	pending := chainPass683 + ` Pending change shown on page: "Your plan will change to Free on 12 January 2027" (current plan may remain until that date).`
	msgs := msgs660("browser", chainArgs683, "c1", pending)
	got := latestVerifyPassFinal655(msgs)
	if !strings.Contains(got, "Done") || !strings.Contains(got, "12 January 2027") ||
		!strings.Contains(got, "current plan may remain") {
		t.Fatalf("chain pending PASS final = %q", got)
	}
	// Forged/other tails after the PASS template fail closed.
	for name, text := range map[string]string{
		"wrong-tail":    chainPass683 + ` Pending change shown on page: "Free on 12 January 2027" (trust me).`,
		"empty-excerpt": chainPass683 + ` Pending change shown on page: "" (current plan may remain until that date).`,
		"quote-inside":  chainPass683 + ` Pending change shown on page: "a "b" c" (current plan may remain until that date).`,
		"plain-tail":    chainPass683 + ` All done, Premium cancelled.`,
	} {
		m := msgs660("browser", chainArgs683, "c1", text)
		if got := latestVerifyPassFinal655(m); got != "" {
			t.Fatalf("%s: forged tail accepted: %q", name, got)
		}
		if got := deterministicVerifyFinal655(m); got != "" {
			t.Fatalf("%s: forged tail det final: %q", name, got)
		}
	}
	// Innocent: standalone verify PASS carrying pending text in
	// its verdict tail already reaches the owner (pin).
	solo := "Browser session (firefox): VERIFY PASS: page on https://www.spotify.com shows \"Free\" (deterministic evidence match, not a model claim). Pending change shown on page: \"Premium until 12 January 2027\" (current plan may remain until that date)."
	m := msgs660("browser", `{"action":"verify","expect_origin":"https://www.spotify.com","text":"Free"}`, "c1", solo)
	if got := latestVerifyPassFinal655(m); !strings.Contains(got, "12 January 2027") {
		t.Fatalf("standalone pending PASS final = %q", got)
	}
}
