package orion_test

import (
	"path/filepath"
	"strings"
	"testing"
)

// footerdocs534 (Vega hcnauto523 residual 2): hcnauto515/523
// added the custom aggregator routed-model footer leg, so any
// wording claiming the footer is tokens + cache hit ONLY is
// stale. Canonical wording: tokens + cache hit, plus the
// routed model on custom aggregator turns. Historical
// CHANGELOG/audit entries are dated records, not pinned here.
func TestFooterDocs534CanonicalWording(t *testing.T) {
	const canonical = "tokens + cache hit, plus the routed model on custom aggregator turns"
	read := func(rel string) string {
		return strings.ToLower(docsTruthNorm(docsTruthDoc(t, rel)))
	}
	for _, rel := range []string{
		filepath.Join("docs", "quick-start.md"),
		filepath.Join("docs", "configuration.md"),
		filepath.Join("internal", "messaging", "commands.go"),
	} {
		if got := read(rel); !strings.Contains(got, canonical) {
			t.Errorf("%s does not state canonical footer wording %q", rel, canonical)
		}
	}
	for _, rel := range []string{
		filepath.Join("docs", "quick-start.md"),
		filepath.Join("docs", "configuration.md"),
		filepath.Join("internal", "messaging", "commands.go"),
		filepath.Join("internal", "config", "config.go"),
		filepath.Join("internal", "core", "events.go"),
		filepath.Join("internal", "app", "app.go"),
		filepath.Join("internal", "app", "chats.go"),
		filepath.Join("internal", "messaging", "footer_tokens_only_test.go"),
		"docs_truth_test.go",
		// footerdocs550 (Vega footerdocs534 residual 1): the same
		// stale claim survived unqualified in these test comments
		// and one secondary doc line.
		filepath.Join("internal", "app", "turn_outcome_tool_errors_test.go"),
		filepath.Join("internal", "messaging", "memory_v2_test.go"),
		filepath.Join("internal", "messaging", "usage_cost_test.go"),
		filepath.Join("internal", "messaging", "footer_trust_test.go"),
		filepath.Join("internal", "messaging", "footer_turnplan_test.go"),
		filepath.Join("internal", "messaging", "footer_usage_source_test.go"),
		filepath.Join("docs", "cost-and-sessions.md"),
	} {
		got := read(rel)
		for _, stale := range []string{
			"only tokens + cache hit",
			"tokens + cache hit only",
			"shows only tokens",
			"tokens-only footer",
			"footer is tokens only",
			"model at all, only its tokens",
			"usual tokens+cache footer",
		} {
			if strings.Contains(got, stale) {
				t.Errorf("%s still states stale footer claim %q", rel, stale)
			}
		}
	}
	// The /footer handler reply must not claim the model always
	// stays in the turn log: on custom turns it is in the reply.
	if got := read(filepath.Join("internal", "messaging", "commands.go")); strings.Contains(got, "model, steps, duration, sandbox and redaction stay in the daemon turn log") {
		t.Errorf("commands.go /footer reply still claims model always stays in the turn log")
	}
}
