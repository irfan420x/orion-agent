package messaging

// F12 (stability 2026-12-26): persist before ack. The detach
// timer and worker completion share one coordinated state
// transition: the turnjob record is file+dir synced before the
// detached mark/ack, a write failure keeps the turn foreground
// (no ack, no offset advance), and a worker finishing just
// before/after the timer leaves no fake interrupted job.

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/irfan/orion/internal/core"
	"github.com/irfan/orion/internal/model"
)

// Write failure at the detach window (here: a corrupt turnjobs
// file the F11 loader refuses to overwrite) must not ack and
// must not advance the offset: the handler stays foreground
// until the worker finishes, then delivers normally.
func TestF12PersistFailureNoAckNoOffsetForeground(t *testing.T) {
	dir := t.TempDir()
	corrupt := []byte(`[{"update_id":99,"chat_id":77,"text":"earlier","started_at":"2026-12-26T00:00:00Z"}`)
	path := writeTurnJobsRaw(t, dir, 77, corrupt)

	h := newBusyHarnessOpts(t, WithInboxPersistence(dir), WithDetachAfter(50*time.Millisecond))
	h.setMode(BusyModeQueue)
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseWorker := func() { releaseOnce.Do(func() { close(release) }) }
	defer releaseWorker()
	h.setHandler(func(ctx context.Context, chatID int64, text string, images []model.ImageContent, emit func(core.ProgressEvent)) (string, *core.TurnStats, error) {
		select {
		case started <- struct{}{}:
		default:
		}
		<-release
		return "F12-FOREGROUND-RESULT", nil, nil
	})

	h.fake.enqueue(busyMsg(1, "long running task"))
	select {
	case <-started:
	case <-time.After(scaledTimeout(5 * time.Second)):
		t.Fatal("turn handler never started")
	}
	// Well past the 50ms detach window: on the old code the ack
	// went out and the offset advanced despite the failed record.
	time.Sleep(400 * time.Millisecond)
	if got := h.countSentContaining("background"); got != 0 {
		t.Errorf("background ack count = %d after failed persist, want 0", got)
	}
	if off := h.gw.Offset(); off >= 2 {
		t.Errorf("offset = %d after failed persist, want < 2 (update not decided)", off)
	}

	releaseWorker()
	h.waitSent("F12-FOREGROUND-RESULT")
	h.waitOffset(2)
	if got := h.countSentContaining("background"); got != 0 {
		t.Fatalf("background ack count = %d, want 0", got)
	}
	if got := h.countSentContaining("F12-FOREGROUND-RESULT"); got != 1 {
		t.Fatalf("result delivered %d times, want exactly 1", got)
	}
	// The corrupt file is still preserved byte-exact (F11).
	assertTurnJobsBytes(t, path, corrupt)
}

// Persist success: by the time the ack is visible the record is
// durable on disk and the offset may advance; after delivery
// the record is gone, so a restart reports nothing interrupted.
func TestF12PersistBeforeAckRecordDurableThenCleaned(t *testing.T) {
	dir := t.TempDir()
	h := newBusyHarnessOpts(t, WithInboxPersistence(dir), WithDetachAfter(50*time.Millisecond))
	h.setMode(BusyModeQueue)
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseWorker := func() { releaseOnce.Do(func() { close(release) }) }
	defer releaseWorker()
	h.setHandler(func(ctx context.Context, chatID int64, text string, images []model.ImageContent, emit func(core.ProgressEvent)) (string, *core.TurnStats, error) {
		<-release
		return "F12-DETACHED-RESULT", nil, nil
	})

	h.fake.enqueue(busyMsg(1, "long running task"))
	h.waitSent("background")
	// Ack visible => record must already be on disk, unfinished.
	jobs, err := loadTurnJobsE(turnJobPath(dir, 77))
	if err != nil || len(jobs) != 1 || jobs[0].UpdateID != 1 || jobs[0].Done {
		t.Fatalf("at ack: jobs=%v err=%v, want one unfinished job for update 1", jobs, err)
	}
	h.waitOffset(2)

	releaseWorker()
	h.waitSent("F12-DETACHED-RESULT")
	waitFor(t, "turnjob record cleaned after delivery", func() bool {
		jobs, err := loadTurnJobsE(turnJobPath(dir, 77))
		return err == nil && len(jobs) == 0
	})
	if got := h.countSentContaining("background"); got != 1 {
		t.Fatalf("background ack count = %d, want 1", got)
	}
	if got := h.countSentContaining("F12-DETACHED-RESULT"); got != 1 {
		t.Fatalf("result delivered %d times, want exactly 1", got)
	}
}

// Worker finishing just BEFORE the timer: the timer leg must
// not persist or ack a completed turn (no fake interrupted
// job), whichever worker leg lands first.
func TestF12TransitionWorkerFinishesBeforeTimer(t *testing.T) {
	for _, leg := range []string{"result", "cleanup"} {
		gate := &detachTransition{}
		stored, removed, persisted := false, false, false
		if leg == "result" {
			if err := gate.workerResult(func() error { stored = true; return nil }); err != nil {
				t.Fatal(err)
			}
		} else {
			if err := gate.workerCleanup(func() error { removed = true; return nil }); err != nil {
				t.Fatal(err)
			}
		}
		detached, err := gate.tryDetach(func() error { persisted = true; return nil })
		if err != nil || detached || persisted {
			t.Fatalf("%s-first: detached=%v persisted=%v err=%v, want no persist/ack", leg, detached, persisted, err)
		}
		if stored || removed {
			t.Fatalf("%s-first: stored=%v removed=%v, want neither (no record exists)", leg, stored, removed)
		}
		// The remaining worker leg is a no-op too.
		if err := gate.workerCleanup(func() error { removed = true; return nil }); err != nil || removed {
			t.Fatalf("%s-first cleanup: removed=%v err=%v, want no-op", leg, removed, err)
		}
	}
}

// Worker finishing just AFTER the timer starts persisting: its
// result leg blocks until the record is durable and detached
// is marked, then stores into that record — never lost, never
// a fake interrupted job.
func TestF12TransitionWorkerFinishesDuringPersist(t *testing.T) {
	gate := &detachTransition{}
	var mu sync.Mutex
	var events []string
	note := func(s string) { mu.Lock(); events = append(events, s); mu.Unlock() }

	persistEntered := make(chan struct{})
	persistRelease := make(chan struct{})
	detachDone := make(chan bool, 1)
	go func() {
		detached, err := gate.tryDetach(func() error {
			close(persistEntered)
			<-persistRelease
			note("persist")
			return nil
		})
		if err != nil {
			t.Errorf("tryDetach err = %v", err)
		}
		detachDone <- detached
	}()
	<-persistEntered

	resultDone := make(chan struct{})
	go func() {
		defer close(resultDone)
		if err := gate.workerResult(func() error { note("store"); return nil }); err != nil {
			t.Errorf("workerResult err = %v", err)
		}
	}()
	select {
	case <-resultDone:
		t.Fatal("workerResult returned during persist — completion interleaved with the record write")
	case <-time.After(100 * time.Millisecond):
	}
	close(persistRelease)
	if detached := <-detachDone; !detached {
		t.Fatal("tryDetach detached=false, want true after successful persist")
	}
	<-resultDone
	mu.Lock()
	got := append([]string(nil), events...)
	mu.Unlock()
	if len(got) != 2 || got[0] != "persist" || got[1] != "store" {
		t.Fatalf("events = %v, want [persist store]", got)
	}
	removed := false
	if err := gate.workerCleanup(func() error { removed = true; return nil }); err != nil || !removed {
		t.Fatalf("cleanup after detached delivery: removed=%v err=%v, want removal", removed, err)
	}
}

// Persist failure: not detached, the worker result is not
// stored into a non-durable record, and cleanup still attempts
// removal (a rename may have landed before a dir-sync error).
func TestF12TransitionPersistFailure(t *testing.T) {
	gate := &detachTransition{}
	boom := errors.New("disk full")
	detached, err := gate.tryDetach(func() error { return boom })
	if detached || !errors.Is(err, boom) {
		t.Fatalf("tryDetach = %v, %v; want false, boom", detached, err)
	}
	stored := false
	if err := gate.workerResult(func() error { stored = true; return nil }); err != nil || stored {
		t.Fatalf("workerResult after persist failure: stored=%v err=%v, want no store", stored, err)
	}
	removed := false
	if err := gate.workerCleanup(func() error { removed = true; return nil }); err != nil || !removed {
		t.Fatalf("workerCleanup after persist failure: removed=%v err=%v, want removal attempt", removed, err)
	}
	// No second persist attempt after the failure/finish.
	persisted := false
	detached, err = gate.tryDetach(func() error { persisted = true; return nil })
	if detached || err != nil || persisted {
		t.Fatalf("second tryDetach = %v, %v, persisted=%v; want no-op", detached, err, persisted)
	}
}

// File sync precedes rename; dir syncs follow it (chat dir,
// chats/, data dir). A sync failure is a persist failure: file
// sync failure leaves no record at all, dir sync failure
// returns the error so the caller stays foreground and its
// cleanup removes the renamed record.
func TestF12SaveTurnJobsSyncOrderAndFailure(t *testing.T) {
	boom := errors.New("sync failed")
	jobs := []turnJob{{UpdateID: 1, ChatID: 77, Text: "task", StartedAt: time.Now()}}

	// Order on success.
	dir := t.TempDir()
	path := turnJobPath(dir, 77)
	var order []string
	err := saveTurnJobsWithSync(path, jobs,
		func(*os.File) error { order = append(order, "file"); return nil },
		func(d string) error { order = append(order, "dir:"+d); return nil })
	if err != nil {
		t.Fatalf("save with sync: %v", err)
	}
	want := []string{"file",
		"dir:" + filepath.Join(dir, "chats", "77"),
		"dir:" + filepath.Join(dir, "chats"),
		"dir:" + dir}
	if len(order) != len(want) {
		t.Fatalf("sync order = %v, want %v", order, want)
	}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("sync order = %v, want %v", order, want)
		}
	}

	// File sync failure: no rename, no record left behind.
	dir2 := t.TempDir()
	path2 := turnJobPath(dir2, 77)
	err = saveTurnJobsWithSync(path2, jobs,
		func(*os.File) error { return boom },
		func(string) error { return nil })
	if !errors.Is(err, boom) {
		t.Fatalf("file sync failure err = %v, want boom", err)
	}
	if _, err := os.Lstat(path2); !os.IsNotExist(err) {
		t.Fatalf("file sync failure left a record (lstat err=%v)", err)
	}

	// Dir sync failure after rename: error surfaces, and the
	// foreground cleanup leg removes the renamed record.
	dir3 := t.TempDir()
	path3 := turnJobPath(dir3, 77)
	err = saveTurnJobsWithSync(path3, jobs,
		func(*os.File) error { return nil },
		func(string) error { return boom })
	if !errors.Is(err, boom) {
		t.Fatalf("dir sync failure err = %v, want boom", err)
	}
	g := &TelegramGateway{inboxDir: dir3}
	if err := g.updateTurnJob(77, 1, func(*turnJob) bool { return false }); err != nil {
		t.Fatalf("cleanup after dir sync failure: %v", err)
	}
	if _, err := os.Lstat(path3); !os.IsNotExist(err) {
		t.Fatalf("cleanup left the renamed record (lstat err=%v)", err)
	}
}
