package review

// statecap35 r284: per-proposal 1MiB cap left the proposals
// directory aggregate unbounded — listLocked read and
// unmarshalled every file into one slice on every
// List/Get/Add. Count+total caps, refuse-not-repair; Add
// refuses a new proposal at cap so it can never create a
// store List would refuse.

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func plantProposals(t *testing.T, s *Store, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		body := fmt.Sprintf(`{"id":"rev-%024x","kind":"memory","title":"t%d","body":"b","status":"pending","created_at":"2026-12-17T00:00:00Z","dedup_hash":"%024x"}`, i, i, i)
		p := filepath.Join(s.proposalsDir, fmt.Sprintf("rev-%024x.json", i))
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestStatecap35ProposalsOverCountRefusedAddAtCapRefused(t *testing.T) {
	s, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	plantProposals(t, s, 4096)
	if got, err := s.List(""); err != nil || len(got) != 4096 {
		t.Fatalf("at-cap List = %d, %v; want %d, nil", len(got), err, 4096)
	}
	if _, _, err := s.Add(Proposal{Kind: KindMemory, Title: "new", Body: "b"}); err == nil {
		t.Fatal("Add at cap succeeded; List would refuse what Add created")
	} else if !strings.Contains(err.Error(), "cap") {
		t.Fatalf("Add-at-cap refusal should name the cap, got: %v", err)
	}
	plantProposals(t, s, 4096+1) // rewrites 0..cap, adds one
	if _, err := s.List(""); err == nil {
		t.Fatal("over-count proposals loaded without error")
	} else if !strings.Contains(err.Error(), "cap") {
		t.Fatalf("over-count refusal should name the cap, got: %v", err)
	}
}

func TestStatecap35ProposalsInnocentPreserved(t *testing.T) {
	s, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	stored, deduped, err := s.Add(Proposal{Kind: KindMemory, Title: "keep", Body: "body text"})
	if err != nil || deduped {
		t.Fatalf("Add = %+v, %v, %v", stored, deduped, err)
	}
	got, err := s.List(StatusPending)
	if err != nil || len(got) != 1 || got[0].ID != stored.ID || got[0].Body != "body text" {
		t.Fatalf("innocent List = %+v, %v", got, err)
	}
}
