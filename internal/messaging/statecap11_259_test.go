package messaging

// statecap11 r259: turnjobs.json load bounded (cap 8MiB,
// regular-file only); any error still reads as no jobs.

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestStatecap11TurnJobsOverCapRefused(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "turnjobs.json")
	big := `[{"update_id":1,"chat_id":2,"text":"` + strings.Repeat("a", 8<<20) + `","started_at":"2026-12-17T00:00:00Z"}]`
	if err := os.WriteFile(path, []byte(big), 0o600); err != nil {
		t.Fatal(err)
	}
	if jobs := loadTurnJobs(path); jobs != nil {
		t.Fatalf("over-cap turnjobs loaded %d jobs, want nil", len(jobs))
	}
}

func TestStatecap11TurnJobsFIFODoesNotBlock(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "turnjobs.json")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan []turnJob, 1)
	go func() { done <- loadTurnJobs(path) }()
	select {
	case jobs := <-done:
		if jobs != nil {
			t.Fatalf("FIFO turnjobs loaded %v", jobs)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("loadTurnJobs blocked on FIFO")
	}
}

func TestStatecap11TurnJobsMissingAndValidUnchanged(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "turnjobs.json")
	if jobs := loadTurnJobs(path); jobs != nil {
		t.Fatalf("missing: %v", jobs)
	}
	if err := saveTurnJobs(path, []turnJob{{UpdateID: 3, ChatID: 4, Text: "x"}}); err != nil {
		t.Fatal(err)
	}
	jobs := loadTurnJobs(path)
	if len(jobs) != 1 || jobs[0].UpdateID != 3 {
		t.Fatalf("valid: %v", jobs)
	}
}
