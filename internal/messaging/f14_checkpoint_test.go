// F14 (stability 2026-12-26): checkpoint + memory bound.
//
//   - A detached turn's running step/tool must reach the durable
//     turn job, so a restart at step 4 reports step 4 (not 0).
//   - detachAcked must not grow forever: confirmed old keys are
//     evicted, while a replay of a recent update still cannot
//     ack (or record work) twice.
package messaging

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/irfan/orion/internal/core"
	"github.com/irfan/orion/internal/model"
)

// Restart at step 4 shows 4: the handler reaches step 4 running
// shell_exec before the detach window, then step 5 running
// web_search after it. The durable job must carry both, and
// recovery (the restart path) must report the latest checkpoint.
func TestF14CheckpointStepToolSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	h := newBusyHarnessOpts(t, WithInboxPersistence(dir), WithDetachAfter(100*time.Millisecond))
	h.setMode(BusyModeQueue)
	advance := make(chan struct{})
	release := make(chan struct{})
	h.setHandler(func(ctx context.Context, chatID int64, text string, images []model.ImageContent, emit func(core.ProgressEvent)) (string, *core.TurnStats, error) {
		emit(core.ProgressEvent{Kind: core.EventStepStarted, Step: 4})
		emit(core.ProgressEvent{Kind: core.EventToolCallStarted, Step: 4, ToolName: "shell_exec"})
		<-advance
		emit(core.ProgressEvent{Kind: core.EventToolCallFinished, Step: 4, ToolName: "shell_exec"})
		emit(core.ProgressEvent{Kind: core.EventStepStarted, Step: 5})
		emit(core.ProgressEvent{Kind: core.EventToolCallStarted, Step: 5, ToolName: "web_search"})
		<-release
		return "F14-DONE", nil, nil
	})
	h.fake.enqueue(busyMsg(1, "checkpoint task"))
	h.waitSent("background")

	path := turnJobPath(dir, 77)
	waitFor(t, "turn job checkpoint step 4 shell_exec", func() bool {
		jobs := loadTurnJobs(path)
		return len(jobs) == 1 && jobs[0].Step == 4 && jobs[0].Tool == "shell_exec"
	})

	close(advance)
	waitFor(t, "turn job checkpoint step 5 web_search", func() bool {
		jobs := loadTurnJobs(path)
		return len(jobs) == 1 && jobs[0].Step == 5 && jobs[0].Tool == "web_search"
	})

	// Simulate the restart: recovery reports the interrupted job
	// with its last checkpoint, exactly once.
	h.gw.turnJobsRecovered.Store(false)
	h.gw.recoverTurnJobs(context.Background())
	h.waitSent("Interrupted by a restart: checkpoint task")
	h.waitSent("step 5")
	h.waitSent("web_search")

	close(release)
	h.waitSent("F14-DONE")
	if got := h.countSentContaining("Interrupted by a restart"); got != 1 {
		t.Fatalf("interrupted report sent %d times, want 1", got)
	}
}

// Long run: thousands of detached updates, each confirmed after
// its ack, must leave detachAcked bounded — and replaying the
// latest (unconfirmed) update still cannot ack twice.
func TestF14DetachAckedBoundedLongRun(t *testing.T) {
	h := newBusyHarnessOpts(t)
	for i := int64(1); i <= 3000; i++ {
		if !h.gw.claimDetachAck(i, i) {
			t.Fatalf("claimDetachAck(%d,%d) = false, want first claim true", i, i)
		}
		// The update is decided/confirmed: the watermark passes it.
		if err := h.gw.advanceOffsetTo(i + 1); err != nil {
			t.Fatalf("advanceOffsetTo(%d): %v", i+1, err)
		}
	}
	if !h.gw.claimDetachAck(3001, 3001) {
		t.Fatal("claimDetachAck(3001,3001) = false, want true")
	}
	count := h.gw.detachAcked.count()
	if count > maxDetachAckedKeys {
		t.Fatalf("detachAcked holds %d keys after 3001 confirmed updates, want bounded (<=1024)", count)
	}
	// Replay of the same (still unconfirmed) update: no second ack.
	if h.gw.claimDetachAck(3001, 3001) {
		t.Fatal("replay of update 3001 claimed a second detach ack")
	}
	// Recording the same detached job twice keeps one record.
	dir := t.TempDir()
	h2 := newBusyHarnessOpts(t, WithInboxPersistence(dir))
	job := turnJob{UpdateID: 9, ChatID: 77, Text: "dup", StartedAt: time.Now(), Step: 4, Tool: "shell_exec"}
	if err := h2.gw.recordTurnJob(job); err != nil {
		t.Fatalf("recordTurnJob first: %v", err)
	}
	if err := h2.gw.recordTurnJob(job); err != nil {
		t.Fatalf("recordTurnJob replay: %v", err)
	}
	if jobs := loadTurnJobs(turnJobPath(dir, 77)); len(jobs) != 1 {
		t.Fatalf("recordTurnJob twice left %d jobs, want 1 (replay must not double work)", len(jobs))
	}
}

// Bounded rate: a burst of step/tool events collapses into at
// most one durable write per interval (plus the first), and the
// coalesced flush still lands the latest state. A write with no
// record yet (pre-detach) is retried, not marked written.
func TestF14CheckpointCoalescesBurst(t *testing.T) {
	var mu sync.Mutex
	var writes [][2]any
	recordExists := false
	c := newTurnJobCheckpoint(80*time.Millisecond, func(step int, tool string) bool {
		mu.Lock()
		defer mu.Unlock()
		if !recordExists {
			return false
		}
		writes = append(writes, [2]any{step, tool})
		return true
	})
	defer c.stop()

	// Pre-detach: no record, nothing written, state kept pending.
	c.noteEvent(core.ProgressEvent{Kind: core.EventStepStarted, Step: 4})
	c.noteEvent(core.ProgressEvent{Kind: core.EventToolCallStarted, Step: 4, ToolName: "shell_exec"})
	mu.Lock()
	recordExists = true
	mu.Unlock()

	// Burst inside one interval: many changes, bounded writes.
	for step := 5; step <= 24; step++ {
		c.noteEvent(core.ProgressEvent{Kind: core.EventStepStarted, Step: step})
		c.noteEvent(core.ProgressEvent{Kind: core.EventToolCallStarted, Step: step, ToolName: "web_search"})
	}
	// Child events never move the main checkpoint.
	c.noteEvent(core.ProgressEvent{Kind: core.EventToolCallStarted, Step: 99, ToolName: "child_tool", Child: true})

	waitFor(t, "coalesced checkpoint flush lands latest step", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(writes) > 0 && writes[len(writes)-1] == [2]any{24, "web_search"}
	})
	mu.Lock()
	n := len(writes)
	mu.Unlock()
	if n > 3 {
		t.Fatalf("burst of 42 events caused %d durable writes, want bounded (<=3)", n)
	}
}
