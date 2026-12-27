package app

// M-I3 fix round 1 probes (cards + delivery + trigger state).

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/irfan/orion/internal/review"
)

// P2-3: split-lexeme secret across fields must not reach the
// card: redaction is joint over all rendered fields, and a
// jointly-refused card carries no Approve button (the owner
// cannot approve content they were not shown).
func TestReviewCardJointRedactionSplitLexeme(t *testing.T) {
	p := review.Proposal{
		ID: "rev-0123456789abcdef01234567", Kind: review.KindMemory,
		Title: "pass", Description: "note",
		Body:       "word rotation happens monthly for the team.",
		MemoryType: "user", SessionID: "s1", Confidence: 0.9,
		Status: review.StatusPending,
	}
	text, kb := ReviewProposalCard(p)
	if strings.Contains(text, "word rotation") {
		t.Fatalf("split-lexeme field leaked to card:\n%s", text)
	}
	for _, row := range kb.Rows {
		for _, b := range row {
			if strings.Contains(b.CallbackData, "approve") {
				t.Fatalf("jointly-redacted card still offers Approve: %+v\n%s", kb, text)
			}
		}
	}
}

// P2-2: the post-decision card edit must redact Title /
// AppliedTarget like the card body does.
func TestReviewCardDecidedEditRedactsTitle(t *testing.T) {
	a, _, _ := reviewTestApp(t, true)
	p, _, err := a.mistakeRecorder.store.Add(review.Proposal{
		Kind: review.KindMemory, Title: "the wifi password is hunter2",
		Description: "x", Body: "y", MemoryType: "user",
		SessionID: "s1", TurnRefs: []int{1}, Confidence: 0.9,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, kb := ReviewProposalCard(p)
	// Deny button (last button; a redacted card may carry only it).
	var denyData string
	for _, row := range kb.Rows {
		for _, b := range row {
			if strings.Contains(b.CallbackData, "deny") {
				denyData = b.CallbackData
			}
		}
	}
	if denyData == "" {
		t.Fatalf("no deny button on card: %+v", kb)
	}
	h := a.ReviewCardHandler(cardOwnerID)
	gw := &fakeCardGateway{}
	if err := h.HandleCallback(context.Background(), gw,
		fakeCardQuery{data: denyData, id: "q9", sender: cardOwnerID}); err != nil {
		t.Fatal(err)
	}
	if len(gw.edits) != 1 {
		t.Fatalf("edits = %v, want one decided edit", gw.edits)
	}
	if strings.Contains(gw.edits[0], "hunter2") || strings.Contains(gw.edits[0], "password") {
		t.Fatalf("decided edit leaked raw title: %q", gw.edits[0])
	}
}

// P2-8: a body over the card cap must not be approvable from a
// truncated card: no Approve button, honest too-long state.
func TestReviewCardTooLongHasNoApprove(t *testing.T) {
	p := review.Proposal{
		ID: "rev-0123456789abcdef01234567", Kind: review.KindMemory,
		Title: "Long note", Description: "long",
		Body:       strings.Repeat("The user likes long detailed notes about gardening. ", 120),
		MemoryType: "user", SessionID: "s1", Confidence: 0.9,
		Status: review.StatusPending,
	}
	text, kb := ReviewProposalCard(p)
	if len([]rune(text)) > 4096 {
		t.Fatalf("card text %d runes over Telegram cap", len([]rune(text)))
	}
	if !strings.Contains(strings.ToLower(text), "too long") {
		t.Fatalf("over-cap card does not say too long:\n%.400s", text)
	}
	hasDeny := false
	for _, row := range kb.Rows {
		for _, b := range row {
			if strings.Contains(b.CallbackData, "approve") {
				t.Fatalf("truncated card still offers Approve (owner would approve unseen content)")
			}
			if strings.Contains(b.CallbackData, "deny") {
				hasDeny = true
			}
		}
	}
	if !hasDeny {
		t.Fatal("too-long card lost its Deny button")
	}
}

// P3: callback ids must be full ids, never prefixes.
func TestReviewCardPrefixCallbackRefused(t *testing.T) {
	a, _, _ := reviewTestApp(t, true)
	p := seedProposal(t, a)
	h := a.ReviewCardHandler(cardOwnerID)
	gw := &fakeCardGateway{}
	prefix := p.ID[:12]
	if err := h.HandleCallback(context.Background(), gw,
		fakeCardQuery{data: "rev:approve:" + prefix, id: "qp", sender: cardOwnerID}); err != nil {
		t.Fatal(err)
	}
	got, _ := a.mistakeRecorder.store.Get(p.ID)
	if got.Status != review.StatusPending {
		t.Fatalf("prefix callback decided proposal: %q", got.Status)
	}
}

// P2-4: concurrent delivery of the same proposal sends one
// card (claim-before-send); a failed send releases the claim so
// a later retry can deliver.
func TestDeliverProposalClaimBeforeSend(t *testing.T) {
	a, _, _ := reviewTestApp(t, true)
	p := seedProposal(t, a)
	var sends atomic.Int32
	entered := make(chan struct{}, 4)
	release := make(chan struct{})
	a.SetReviewNotifier(func(_ context.Context, _ review.Proposal) error {
		sends.Add(1)
		entered <- struct{}{}
		<-release
		return nil
	})
	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); a.deliverProposal(context.Background(), p) }()
	}
	<-entered
	// Give the other goroutines their chance to (wrongly) send.
	time.Sleep(100 * time.Millisecond)
	close(release)
	wg.Wait()
	if sends.Load() != 1 {
		t.Fatalf("concurrent delivery sent %d cards, want exactly 1", sends.Load())
	}
}

func TestDeliverProposalFailedSendReleasesClaim(t *testing.T) {
	a, _, _ := reviewTestApp(t, true)
	p := seedProposal(t, a)
	var sends atomic.Int32
	a.SetReviewNotifier(func(_ context.Context, _ review.Proposal) error {
		if sends.Add(1) == 1 {
			return errors.New("telegram down")
		}
		return nil
	})
	a.deliverProposal(context.Background(), p) // fails, claim released
	a.deliverProposal(context.Background(), p) // retry delivers
	a.deliverProposal(context.Background(), p) // delivered: no-op
	if sends.Load() != 2 {
		t.Fatalf("sends = %d, want 2 (fail + retry, then delivered)", sends.Load())
	}
}

// P2-7 / F37: ledger delivery must not block the user turn.
// The notifier is controlled: it signals entry, then blocks
// until released. While it is blocked, the caller must already
// have returned AND the proposal record must already exist in
// the store — ledger-write timing is separate from notifier
// timing (the earlier timeout-only shape could not tell a slow
// ledger write from a blocked notifier).
//
// The waits below are deadlock guards, not speed assertions:
// the notifier blocks until released, so a caller that returns
// before release proves non-blocking at ANY duration, while a
// caller coupled to the notifier never returns at all. The old
// 2s bound conflated the two — under -race on a loaded host the
// ledger's fsync'd persist alone exceeded it (5/5 failures with
// delivery already async), which is the F37 timeout flake.
func TestRecordMistakeDoesNotBlockOnDelivery(t *testing.T) {
	const guard = 30 * time.Second
	a, _, dir := reviewTestApp(t, true)
	release := make(chan struct{})
	entered := make(chan struct{}, 1)
	delivered := make(chan struct{}, 1)
	a.SetReviewNotifier(func(_ context.Context, _ review.Proposal) error {
		entered <- struct{}{}
		<-release
		delivered <- struct{}{}
		return nil
	})
	rule := "Verify calculator inputs before retrying."
	how := "Check arguments first."
	if err := a.mistakeRecorder.RecordMistake("tool-failure", "the calculator tool", rule, how, "session:a"); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- a.mistakeRecorder.RecordMistake("tool-failure", "the calculator tool", rule, how, "session:b")
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(guard):
		t.Fatal("RecordMistake blocked on card delivery (user turn would hang)")
	}
	// Caller returned. Now prove the notifier really is the
	// blocked party (entered, not yet delivered) and that the
	// record was created independently of it: the pending
	// proposal is already in the store while delivery hangs.
	select {
	case <-entered:
	case <-time.After(guard):
		t.Fatal("notifier never entered; blocked-notifier state not established")
	}
	select {
	case <-delivered:
		t.Fatal("delivery completed before release; notifier was not blocked")
	default:
	}
	pending, err := a.mistakeRecorder.store.List(review.StatusPending)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 {
		t.Fatalf("pending proposals while notifier blocked = %d, want 1 (record created before delivery)", len(pending))
	}
	close(release)
	select {
	case <-delivered:
	case <-time.After(guard):
		t.Fatal("async delivery never happened")
	}
	// Drain the async delivery goroutine before returning: the
	// notifier signals from inside deliverProposal, which then
	// persists the delivered state (trigger-state.json
	// temp+rename) and appends the card-delivered audit line —
	// both inside the TempDir. Returning on delivery alone races
	// those writes against TempDir RemoveAll cleanup ("directory
	// not empty", the CI flake). The audit append is the
	// goroutine's terminal write (state save precedes it; nothing
	// writes after it), so condition-waiting for the
	// card-delivered line proves the goroutine is done writing.
	// Same drain as TestNewSessionFiresReviewTrigger.
	waitAuditLog(t, dir, `"event":"card-delivered"`)
}

// P3: empty / null trigger state is corrupt, not fresh: the
// trigger disables loudly instead of resetting watermarks.
func TestReviewTriggerEmptyOrNullStateIsCorrupt(t *testing.T) {
	for _, content := range []string{"", "  \n", "null", "null\n"} {
		a, _, dir := reviewTestApp(t, true)
		if err := os.MkdirAll(filepath.Join(dir, "review"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "review", "trigger-state.json"),
			[]byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if loop := a.ensureReviewLoop(); loop != nil {
			t.Fatalf("state %q: ensureReviewLoop = non-nil, want disabled (corrupt)", content)
		}
	}
}

// P3: delivery cap counts only successful sends — failures do
// not eat the nightly delivery budget.
func TestDeliverPendingCapCountsOnlySuccesses(t *testing.T) {
	a, _, _ := reviewTestApp(t, true)
	store := a.mistakeRecorder.store
	// Seed more proposals than the cap; the first ones fail.
	total := reviewNightlyMaxDeliveries + 3
	for i := 0; i < total; i++ {
		_, _, err := store.Add(review.Proposal{
			Kind: review.KindMemory, Title: "Note number " + string(rune('a'+i)),
			Description: "d", Body: "body", MemoryType: "user",
			SessionID: "s", TurnRefs: []int{1}, Confidence: 0.5,
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	var attempts, successes atomic.Int32
	a.SetReviewNotifier(func(_ context.Context, _ review.Proposal) error {
		n := attempts.Add(1)
		if n <= 3 {
			return errors.New("telegram down")
		}
		successes.Add(1)
		return nil
	})
	a.deliverPendingProposals(context.Background())
	if successes.Load() != int32(reviewNightlyMaxDeliveries) {
		t.Fatalf("successful deliveries = %d, want cap %d (failures must not eat the cap)",
			successes.Load(), reviewNightlyMaxDeliveries)
	}
}
