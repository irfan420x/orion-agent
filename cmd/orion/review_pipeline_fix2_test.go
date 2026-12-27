package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/irfan/orion/internal/memory"
	"github.com/irfan/orion/internal/review"
)

// Fix round 2 (m-i1-review.md re-review, CLI P2): list shows the
// memory type, warns on a legacy update/delete with no stored
// current-content preview, and warns when a consolidation survivor
// changed since the proposal (not only when it vanished).
func TestReviewListTypeLegacyPreviewAndSurvivorChanged(t *testing.T) {
	dataDir := writeReviewConfig(t, ``)
	typed, err := memory.NewTypedStore(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := typed.Save(memory.TypedMemory{
		Name: "Old note", Description: "An old note", Type: memory.TypeReference, Body: "old note body",
	}); err != nil {
		t.Fatal(err)
	}
	if err := typed.Save(memory.TypedMemory{
		Name: "Tea preference", Description: "Irfan prefers green tea in the morning",
		Type: memory.TypeUser, Body: "Irfan prefers green tea in the morning", Provenance: memory.ProvenanceUser,
	}); err != nil {
		t.Fatal(err)
	}
	if err := typed.Save(memory.TypedMemory{
		Name: "Morning tea", Description: "Irfan prefers green tea in the morning",
		Type: memory.TypeUser, Body: "Irfan prefers green tea in the morning", Provenance: memory.ProvenanceModelDerived,
	}); err != nil {
		t.Fatal(err)
	}
	store, err := review.NewStore(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	engine := &review.Engine{Store: store, Typed: typed}
	// Legacy/hand-edited delete: no preview, no target hash.
	if _, _, err := store.Add(review.Proposal{
		Kind: review.KindMemory, Op: review.ProposalOpDelete, TargetSlug: "old-note",
		Title: "Old note", Description: "Forget: old note", Body: "Forget this memory.",
		MemoryType: "reference", Confidence: 1, SessionID: "sess-1", TurnRefs: []int{1},
	}); err != nil {
		t.Fatal(err)
	}
	res, err := engine.ProposeConsolidation(time.Now().UTC(), 180*24*time.Hour)
	if err != nil || len(res.Proposals) != 1 {
		t.Fatalf("consolidation res=%+v err=%v", res, err)
	}
	keepSlug := res.Proposals[0].KeepSlug
	keep, found, err := typed.LoadBySlug(keepSlug)
	if err != nil || !found {
		t.Fatalf("load survivor: found=%v err=%v", found, err)
	}
	keep.Body = "Irfan prefers green tea in the morning with ginger"
	keep.Description = "Irfan prefers green tea in the morning with ginger"
	if err := typed.Save(keep); err != nil {
		t.Fatal(err)
	}

	out, _, err := captureOutput(func() error { return cmdReview(context.Background(), []string{"list"}) })
	if err != nil {
		t.Fatalf("review list: %v", err)
	}
	for _, want := range []string{
		"type: reference", // delete target type rendered
		"type: user",      // consolidation drop type rendered
		"no current-content preview",
		"survivor",
		"changed since",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("list output missing %q:\n%s", want, out)
		}
	}
}
