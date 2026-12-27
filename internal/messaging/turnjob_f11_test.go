package messaging

// F11 (stability 2026-12-26): a corrupt / oversize / unreadable
// turnjobs.json must survive another update's cleanup or record
// byte-exact, and a new write must never exceed the 8 MiB load
// cap (which would make it unreadable on the next load).

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeTurnJobsRaw(t *testing.T, dataDir string, chatID int64, raw []byte) string {
	t.Helper()
	path := turnJobPath(dataDir, chatID)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func assertTurnJobsBytes(t *testing.T, path string, want []byte) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("turnjobs file gone/unreadable after refused mutation: %v", err)
	}
	if string(got) != string(want) {
		t.Fatalf("turnjobs bytes changed:\n got %q\nwant %q", got, want)
	}
}

func TestF11CorruptTurnJobsPreservedOnUpdateAndRecord(t *testing.T) {
	dir := t.TempDir()
	// Incomplete JSON: job 1 was being written when the process died.
	corrupt := []byte(`[{"update_id":1,"chat_id":77,"text":"first","started_at":"2026-12-26T00:00:00Z"}`)
	path := writeTurnJobsRaw(t, dir, 77, corrupt)
	g := &TelegramGateway{inboxDir: dir}

	// Cleanup for a different update must not delete the file.
	if err := g.updateTurnJob(77, 2, func(*turnJob) bool { return false }); err == nil {
		t.Fatal("updateTurnJob on corrupt file: nil error, want refusal")
	} else if !errors.Is(err, errTurnJobsCorrupt) {
		t.Fatalf("updateTurnJob error = %v, want errTurnJobsCorrupt", err)
	}
	assertTurnJobsBytes(t, path, corrupt)

	// Recording a new job must not overwrite the corrupt bytes.
	if err := g.recordTurnJob(turnJob{UpdateID: 2, ChatID: 77, Text: "second", StartedAt: time.Now()}); err == nil {
		t.Fatal("recordTurnJob on corrupt file: nil error, want refusal")
	} else if !errors.Is(err, errTurnJobsCorrupt) {
		t.Fatalf("recordTurnJob error = %v, want errTurnJobsCorrupt", err)
	}
	assertTurnJobsBytes(t, path, corrupt)
}

func TestF11LoadTurnJobsDistinguishesMissingCorruptOversize(t *testing.T) {
	dir := t.TempDir()

	// Missing file/dir: empty, no error — first run may create it.
	jobs, err := loadTurnJobsE(turnJobPath(dir, 77))
	if err != nil || jobs != nil {
		t.Fatalf("missing: jobs=%v err=%v, want nil,nil", jobs, err)
	}
	if errors.Is(err, fs.ErrNotExist) {
		t.Fatal("missing must not surface as an error to mutation callers")
	}

	corrupt := []byte(`[{"update_id":1,`)
	path := writeTurnJobsRaw(t, dir, 77, corrupt)
	if _, err := loadTurnJobsE(path); !errors.Is(err, errTurnJobsCorrupt) {
		t.Fatalf("corrupt: err=%v, want errTurnJobsCorrupt", err)
	}

	oversize := []byte(`[{"update_id":1,"chat_id":77,"text":"` +
		strings.Repeat("a", maxTurnJobsBytes) + `"}]`)
	writeTurnJobsRaw(t, dir, 77, oversize)
	if _, err := loadTurnJobsE(path); !errors.Is(err, errTurnJobsTooLarge) {
		t.Fatalf("oversize: err=%v, want errTurnJobsTooLarge", err)
	}

	// Oversize file also survives another update's cleanup.
	g := &TelegramGateway{inboxDir: dir}
	if err := g.updateTurnJob(77, 2, func(*turnJob) bool { return false }); !errors.Is(err, errTurnJobsTooLarge) {
		t.Fatalf("update on oversize: err=%v, want errTurnJobsTooLarge", err)
	}
	assertTurnJobsBytes(t, path, oversize)
}

func TestF11SaveTurnJobsRefusesOverCapWrite(t *testing.T) {
	dir := t.TempDir()
	valid := []byte(`[{"update_id":1,"chat_id":77,"text":"keep","started_at":"2026-12-26T00:00:00Z"}]`)
	path := writeTurnJobsRaw(t, dir, 77, valid)

	huge := []turnJob{{UpdateID: 2, ChatID: 77, Text: strings.Repeat("a", maxTurnJobsBytes), StartedAt: time.Now()}}
	if err := saveTurnJobs(path, huge); !errors.Is(err, errTurnJobsTooLarge) {
		t.Fatalf("save over cap: err=%v, want errTurnJobsTooLarge", err)
	}
	assertTurnJobsBytes(t, path, valid)

	// Fresh path: refused write leaves no unreadable file behind.
	fresh := turnJobPath(dir, 78)
	if err := saveTurnJobs(fresh, huge); !errors.Is(err, errTurnJobsTooLarge) {
		t.Fatalf("fresh save over cap: err=%v, want errTurnJobsTooLarge", err)
	}
	if _, err := os.Lstat(fresh); !os.IsNotExist(err) {
		t.Fatalf("fresh over-cap save left a file (lstat err=%v)", err)
	}

	// A write at/under the cap still round-trips through the loader.
	g := &TelegramGateway{inboxDir: dir}
	if err := g.recordTurnJob(turnJob{UpdateID: 3, ChatID: 78, Text: "ok", StartedAt: time.Now()}); err != nil {
		t.Fatalf("record on missing file: %v", err)
	}
	jobs, err := loadTurnJobsE(fresh)
	if err != nil || len(jobs) != 1 || jobs[0].UpdateID != 3 {
		t.Fatalf("round-trip: jobs=%v err=%v", jobs, err)
	}
}
