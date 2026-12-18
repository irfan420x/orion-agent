package core

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// r489 sidecost: the selector is an every-turn side call; its
// prompt must not scale with memory-store size. At most 25
// headers are sent, relevance-ranked locally, so an old but
// clearly relevant memory survives the cap.

func sidecost489Manifest(n int) []TypedMemory {
	out := make([]TypedMemory, n)
	for i := range out {
		out[i] = TypedMemory{
			Name:        fmt.Sprintf("mem-%03d", i),
			Type:        "project",
			Description: fmt.Sprintf("unrelated topic number %d about gardening tools", i),
			UpdatedAt:   time.Unix(int64(10000-i), 0),
		}
	}
	return out
}

func TestSidecost489SelectorCapsHeadersKeepsRelevantOld(t *testing.T) {
	manifest := sidecost489Manifest(200)
	manifest[199].Name = "duckduckgo-browser-title"
	manifest[199].Description = "duckduckgo browser search title verification"
	req := selectorRequest(manifest, "duckduckgo browser search title", nil, nil)
	p := req.Messages[1].Content
	if got := strings.Count(p, "\n- \""); got != 25 {
		t.Fatalf("selector prompt carries %d headers, want cap 25", got)
	}
	if !strings.Contains(p, `"duckduckgo-browser-title"`) {
		t.Fatalf("relevant old memory dropped by cap:\n%s", p)
	}
}

func TestSidecost489SelectorNoOverlapKeepsNewest(t *testing.T) {
	manifest := sidecost489Manifest(60)
	req := selectorRequest(manifest, "quantum chromodynamics lattice", nil, nil)
	p := req.Messages[1].Content
	if got := strings.Count(p, "\n- \""); got != 25 {
		t.Fatalf("selector prompt carries %d headers, want cap 25", got)
	}
	if !strings.Contains(p, `"mem-000"`) || !strings.Contains(p, `"mem-024"`) {
		t.Fatalf("newest 25 not kept on no-overlap:\n%s", p)
	}
	if strings.Contains(p, `"mem-025"`) {
		t.Fatalf("26th header sent on no-overlap:\n%s", p)
	}
}

func TestSidecost489SelectorSmallManifestUnchanged(t *testing.T) {
	manifest := sidecost489Manifest(25)
	req := selectorRequest(manifest, "gardening tools", nil, nil)
	p := req.Messages[1].Content
	if want := selectorPrompt(manifest, "gardening tools", nil, nil); p != want {
		t.Fatalf("small-manifest prompt changed:\ngot  %q\nwant %q", p, want)
	}
}
