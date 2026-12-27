package budget

import (
	"errors"
	"path/filepath"
	"testing"
	"time"
)

// F28: two Budget instances share one budget.json (daemon + CLI).
// Instance A spends the whole limit; instance B, loaded earlier
// with stale in-memory totals, must refuse even 1 more token —
// Check re-reads the latest state under the same flock Record
// writes under, instead of trusting its snapshot.
func TestF28CheckSeesOtherInstanceSpend(t *testing.T) {
	path := filepath.Join(t.TempDir(), "budget.json")
	a := New(100)
	if _, err := a.SetFile(path); err != nil {
		t.Fatalf("a.SetFile: %v", err)
	}
	b := New(100)
	if _, err := b.SetFile(path); err != nil {
		t.Fatalf("b.SetFile: %v", err)
	}
	if err := a.Record(7, 100); err != nil {
		t.Fatalf("a.Record(100/100): %v", err)
	}
	if err := b.Check(7, 1); !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("b.Check(1) after a spent 100/100 = %v, want ErrBudgetExceeded", err)
	}
	if got := b.Usage(7); got != 100 {
		t.Fatalf("b.Usage after refresh = %d, want 100", got)
	}
}

// F28: concurrent claims on the last allocation — under the same
// flock, read latest + check + reserve is atomic, so two
// instances racing for the final 10 tokens cannot both be
// approved.
func TestF28ConcurrentReserveLastAllocation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "budget.json")
	a, b := New(100), New(100)
	for _, inst := range []*Budget{a, b} {
		if _, err := inst.SetFile(path); err != nil {
			t.Fatalf("SetFile: %v", err)
		}
	}
	if err := a.Record(7, 90); err != nil {
		t.Fatalf("a.Record(90): %v", err)
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, inst := range []*Budget{a, b} {
		go func(inst *Budget) {
			<-start
			_, err := inst.Reserve(7, 10)
			results <- err
		}(inst)
	}
	close(start)
	approved, refused := 0, 0
	for i := 0; i < 2; i++ {
		switch err := <-results; {
		case err == nil:
			approved++
		case errors.Is(err, ErrBudgetExceeded):
			refused++
		default:
			t.Fatalf("Reserve error = %v, want nil or ErrBudgetExceeded", err)
		}
	}
	if approved != 1 || refused != 1 {
		t.Fatalf("concurrent last allocation: approved=%d refused=%d, want 1/1", approved, refused)
	}
	if err := b.Check(7, 1); !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("Check(1) with 90 used + 10 reserved = %v, want ErrBudgetExceeded", err)
	}
}

// F28: pending usage reconciles on result (Record + release),
// on cancel (release alone), and on restart (a persisted
// reservation still counts for a fresh instance, survives
// another instance's Record rewrite, and expires after its TTL
// so a crashed owner's hold cannot block the chat forever).
func TestF28ReservationReconcileResultCancelRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "budget.json")
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	a, b := NewWithClock(100, clock), NewWithClock(100, clock)
	for _, inst := range []*Budget{a, b} {
		if _, err := inst.SetFile(path); err != nil {
			t.Fatalf("SetFile: %v", err)
		}
	}
	// Result path: reserve 60, other instance sees the hold,
	// record the actual 60 and release — no double count.
	res, err := a.Reserve(7, 60)
	if err != nil {
		t.Fatalf("a.Reserve(60): %v", err)
	}
	if err := b.Check(7, 41); !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("b.Check(41) with 60 reserved = %v, want ErrBudgetExceeded", err)
	}
	if err := a.Record(7, 60); err != nil {
		t.Fatalf("a.Record(60): %v", err)
	}
	if err := a.ReleaseReservation(res.ID); err != nil {
		t.Fatalf("ReleaseReservation after result: %v", err)
	}
	if err := b.Check(7, 40); err != nil {
		t.Fatalf("b.Check(40) after settle (60 used) = %v, want nil", err)
	}
	// Cancel path: reserve then release without recording.
	res, err = b.Reserve(7, 40)
	if err != nil {
		t.Fatalf("b.Reserve(40): %v", err)
	}
	if err := b.ReleaseReservation(res.ID); err != nil {
		t.Fatalf("ReleaseReservation on cancel: %v", err)
	}
	if err := a.Check(7, 40); err != nil {
		t.Fatalf("a.Check(40) after cancel = %v, want nil", err)
	}
	// Restart path: a holds 40 (60 used + 40 reserved = 100);
	// b's Record rewrite must not drop the hold, and a fresh
	// instance must still see it.
	if _, err := a.Reserve(7, 40); err != nil {
		t.Fatalf("a.Reserve(40) before restart: %v", err)
	}
	if err := b.Record(8, 5); err != nil {
		t.Fatalf("b.Record(other chat): %v", err)
	}
	c := NewWithClock(100, clock)
	if _, err := c.SetFile(path); err != nil {
		t.Fatalf("c.SetFile (restart): %v", err)
	}
	if err := c.Check(7, 1); !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("c.Check(1) after restart with hold = %v, want ErrBudgetExceeded", err)
	}
	// The crashed/never-settled hold expires: after the TTL a
	// fresh instance reconciles it away, recorded spend stays.
	now = now.Add(reservationTTL + time.Minute)
	d := NewWithClock(100, clock)
	if _, err := d.SetFile(path); err != nil {
		t.Fatalf("d.SetFile (after TTL): %v", err)
	}
	if err := d.Check(7, 40); err != nil {
		t.Fatalf("d.Check(40) after hold expiry (60 used) = %v, want nil", err)
	}
	if err := d.Check(7, 41); !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("d.Check(41) after hold expiry = %v, want ErrBudgetExceeded", err)
	}
}

// F28: the mid-turn abort check compares cumulative actual usage
// against the limit without double-counting the turn's own
// reservation, while other holds still count. Release is
// idempotent.
func TestF28CheckExcludingOwnReservation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "budget.json")
	a := New(100)
	if _, err := a.SetFile(path); err != nil {
		t.Fatalf("SetFile: %v", err)
	}
	res, err := a.Reserve(7, 80)
	if err != nil {
		t.Fatalf("Reserve(80): %v", err)
	}
	if err := a.CheckExcluding(7, 80, res.ID); err != nil {
		t.Fatalf("CheckExcluding(80, own) = %v, want nil", err)
	}
	if err := a.CheckExcluding(7, 101, res.ID); !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("CheckExcluding(101, own) = %v, want ErrBudgetExceeded", err)
	}
	if err := a.Check(7, 21); !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("Check(21) with 80 reserved = %v, want ErrBudgetExceeded", err)
	}
	if err := a.ReleaseReservation(res.ID); err != nil {
		t.Fatalf("ReleaseReservation: %v", err)
	}
	if err := a.ReleaseReservation(res.ID); err != nil {
		t.Fatalf("second ReleaseReservation (idempotent) = %v, want nil", err)
	}
	if err := a.Check(7, 100); err != nil {
		t.Fatalf("Check(100) after release = %v, want nil", err)
	}
}

// F28 fix-forward (Vega 16c16a6): a pending delta re-applied by
// adoptLocked and then written by persistLocked (Reserve path)
// must be cleared once that write lands — otherwise the next
// adopt re-applies it on top of the persisted total (250, want
// 150) and Save would re-flush it again.
func TestF28PersistClearsPendingDelta(t *testing.T) {
	path := filepath.Join(t.TempDir(), "budget.json")
	a := rebaseBudget(t, path, 1000)
	if err := a.Record(1, 50); err != nil {
		t.Fatal(err)
	}
	breakDisk(t, path)
	if err := a.Record(1, 100); err != nil {
		t.Fatal(err)
	}
	// Heal with the pre-break disk state (50 landed, 100 pending).
	healDisk(t, path)
	writeBudgetDay(t, path, rebaseToday, map[string]budgetFileChat{"1": {Used: 50}})
	res, err := a.Reserve(1, 10)
	if err != nil {
		t.Fatalf("Reserve: %v", err)
	}
	if got := a.Usage(1); got != 150 {
		t.Fatalf("Usage after Reserve persist = %d, want 150", got)
	}
	if err := a.Check(1, 1); err != nil {
		t.Fatalf("Check after Reserve: %v", err)
	}
	if got := a.Usage(1); got != 150 {
		t.Fatalf("Usage after next adopt = %d, want 150 (pending double-counted)", got)
	}
	if err := a.ReleaseReservation(res.ID); err != nil {
		t.Fatalf("ReleaseReservation: %v", err)
	}
	if got := a.Usage(1); got != 150 {
		t.Fatalf("Usage after release adopt = %d, want 150", got)
	}
	if err := a.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if f := readBudgetDay(t, path); f.Chats["1"].Used != 150 {
		t.Fatalf("file used = %d, want 150", f.Chats["1"].Used)
	}
}
