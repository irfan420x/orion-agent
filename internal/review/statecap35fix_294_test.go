package review

// statecap35fix r294 leg 1 (Vega FIX-NEEDED 3ba6f46c): Add
// checked only the count cap, so it could create a store
// over the byte cap that List then refused. Add must refuse
// when existing total + new proposal bytes exceed the cap,
// leaving the store loadable.

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func plantProposalSized(t *testing.T, s *Store, i, size int) {
	t.Helper()
	prefix := fmt.Sprintf(`{"id":"rev-%024x","kind":"memory","title":"t%d","body":"`, i, i)
	suffix := fmt.Sprintf(`","status":"pending","created_at":"2026-12-17T00:00:00Z","dedup_hash":"%024x"}`, i)
	pad := size - len(prefix) - len(suffix)
	if pad < 0 {
		t.Fatalf("size %d too small", size)
	}
	body := prefix + strings.Repeat("b", pad) + suffix
	p := filepath.Join(s.proposalsDir, fmt.Sprintf("rev-%024x.json", i))
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestStatecap35FixAddByteCapRefusedStoreStillLoads(t *testing.T) {
	s, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// Plant a store at cap-100B: 63 files at the 1MiB
	// per-file cap plus one remainder file.
	for i := 0; i < 63; i++ {
		plantProposalSized(t, s, i, maxProposalBytes)
	}
	plantProposalSized(t, s, 63, maxProposalsTotalBytes-100-63*maxProposalBytes)
	if got, err := s.List(""); err != nil || len(got) != 64 {
		t.Fatalf("planted near-cap List = %d, %v; want 64, nil", len(got), err)
	}
	if _, _, err := s.Add(Proposal{Kind: KindMemory, Title: "new", Body: strings.Repeat("x", 500)}); err == nil {
		t.Fatal("Add past the byte cap succeeded; it created a store List refuses")
	} else if !strings.Contains(err.Error(), "cap") {
		t.Fatalf("Add byte-cap refusal should name the cap, got: %v", err)
	}
	if got, err := s.List(""); err != nil || len(got) != 64 {
		t.Fatalf("List after refused Add = %d, %v; want 64, nil (store not poisoned)", len(got), err)
	}
}
