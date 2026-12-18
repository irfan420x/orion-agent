package core

import (
	"fmt"
	"strings"
	"testing"
)

// r513 sidecap: Vega sidecost490 residuals (b)+(c). Cap slots in
// the selector prompt must be spent only on selectable headers
// whose matching text the model can actually see.

func TestSidecap513SurfacedDoNotConsumeCapSlots(t *testing.T) {
	manifest := sidecost489Manifest(60)
	surfaced := make([]string, 25)
	for i := range surfaced {
		surfaced[i] = fmt.Sprintf("mem-%03d", i)
	}
	req := selectorRequest(manifest, "quantum chromodynamics lattice", nil, surfaced)
	p := req.Messages[1].Content
	if got := strings.Count(p, "\n- \""); got != 25 {
		t.Fatalf("selector prompt carries %d headers, want cap 25", got)
	}
	if strings.Contains(p, `"mem-000"`) || strings.Contains(p, `"mem-024"`) {
		t.Fatalf("already-surfaced header sent in selector prompt:\n%s", p)
	}
	if !strings.Contains(p, `"mem-025"`) || !strings.Contains(p, `"mem-049"`) {
		t.Fatalf("next selectable headers not kept after surfaced exclusion:\n%s", p)
	}
	if strings.Contains(p, "already surfaced") {
		t.Fatalf("redundant surfaced footer still sent:\n%s", p)
	}
}

func TestSidecap513TailTokenPastDisplayBoundDoesNotRankIn(t *testing.T) {
	manifest := sidecost489Manifest(60)
	// Matching token sits past the 240-rune display bound: the
	// model never sees it, so it must not rank this header in.
	manifest[59].Description = strings.Repeat("filler ", 50) + "duckduckgo"
	req := selectorRequest(manifest, "duckduckgo", nil, nil)
	p := req.Messages[1].Content
	if got := strings.Count(p, "\n- \""); got != 25 {
		t.Fatalf("selector prompt carries %d headers, want cap 25", got)
	}
	if strings.Contains(p, `"mem-059"`) {
		t.Fatalf("tail-token header ranked in on invisible text:\n%s", p)
	}
	if !strings.Contains(p, `"mem-000"`) || !strings.Contains(p, `"mem-024"`) {
		t.Fatalf("newest 25 not kept when no visible match:\n%s", p)
	}
}

func TestSidecap513VisibleRelevantOldStillKeptWithSurfaced(t *testing.T) {
	manifest := sidecost489Manifest(60)
	manifest[59].Name = "duckduckgo-browser-title"
	manifest[59].Description = "duckduckgo browser search title verification"
	req := selectorRequest(manifest, "duckduckgo browser search title", nil, []string{"mem-000", "mem-001"})
	p := req.Messages[1].Content
	if got := strings.Count(p, "\n- \""); got != 25 {
		t.Fatalf("selector prompt carries %d headers, want cap 25", got)
	}
	if !strings.Contains(p, `"duckduckgo-browser-title"`) {
		t.Fatalf("visible relevant old memory dropped:\n%s", p)
	}
	if strings.Contains(p, `"mem-000"`) {
		t.Fatalf("surfaced header sent:\n%s", p)
	}
}
