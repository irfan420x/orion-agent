// turnjobrecover1320: recoverTurnJobs ReadDir symlink-dir leg.
// A planted symlink at <inboxDir>/chats made startup recovery
// enumerate an outside dir, adopt its turnjobs.json records,
// deliver attacker Result/Text to the parsed chat ID, and
// delete/rewrite the outside file. Recovery must refuse a
// symlinked/non-dir chats/ (fail-open, logged), while an
// inboxDir ancestor symlink and an absent chats/ keep working.
package messaging

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeOutsideTurnJobs(t *testing.T, chatDir, result string) string {
	t.Helper()
	if err := os.MkdirAll(chatDir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(chatDir, "turnjobs.json")
	data := []byte(`[{"update_id":99,"chat_id":77,"text":"planted","started_at":"2026-12-23T00:00:00Z","done":true,"result":"` + result + `"}]`)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestTurnJobRecoverRefusesSymlinkedChatsDir1320(t *testing.T) {
	outside := t.TempDir()
	outsideFile := writeOutsideTurnJobs(t, filepath.Join(outside, "77"), "OUTSIDE-RESULT-1320")
	dir := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir, "chats")); err != nil {
		t.Fatal(err)
	}
	h := newBusyHarnessOpts(t, WithInboxPersistence(dir))
	time.Sleep(150 * time.Millisecond) // startup recovery done
	h.gw.turnJobsRecovered.Store(false)
	h.gw.recoverTurnJobs(context.Background())
	time.Sleep(200 * time.Millisecond)
	if got := h.countSentContaining("OUTSIDE-RESULT-1320"); got != 0 {
		t.Fatalf("outside turn job adopted and delivered %d times, want 0", got)
	}
	if _, err := os.Stat(outsideFile); err != nil {
		t.Fatalf("outside turnjobs.json removed/rewritten by recovery: %v", err)
	}
}

func TestTurnJobRecoverAncestorSymlinkStillWorks1320(t *testing.T) {
	real := t.TempDir()
	writeOutsideTurnJobs(t, filepath.Join(real, "chats", "77"), "ANCESTOR-RESULT-1320")
	link := filepath.Join(t.TempDir(), "inbox-link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	h := newBusyHarnessOpts(t, WithInboxPersistence(link))
	time.Sleep(150 * time.Millisecond)
	h.gw.turnJobsRecovered.Store(false)
	h.gw.recoverTurnJobs(context.Background())
	h.waitSent("ANCESTOR-RESULT-1320")
}

func TestTurnJobRecoverAbsentChatsDir1320(t *testing.T) {
	dir := t.TempDir() // no chats/ at all: recovery no-ops
	h := newBusyHarnessOpts(t, WithInboxPersistence(dir))
	time.Sleep(150 * time.Millisecond)
	h.gw.turnJobsRecovered.Store(false)
	h.gw.recoverTurnJobs(context.Background()) // must not panic/send
	time.Sleep(100 * time.Millisecond)
	if got := h.countSentContaining("Interrupted by a restart"); got != 0 {
		t.Fatalf("absent chats dir produced %d recovery sends, want 0", got)
	}
}

func TestTurnJobRecoverSymlinkedChatEntrySkipped1320(t *testing.T) {
	outside := t.TempDir()
	writeOutsideTurnJobs(t, outside, "ENTRY-RESULT-1320")
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "chats"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "chats", "77")); err != nil {
		t.Fatal(err)
	}
	h := newBusyHarnessOpts(t, WithInboxPersistence(dir))
	time.Sleep(150 * time.Millisecond)
	h.gw.turnJobsRecovered.Store(false)
	h.gw.recoverTurnJobs(context.Background())
	time.Sleep(200 * time.Millisecond)
	if got := h.countSentContaining("ENTRY-RESULT-1320"); got != 0 {
		t.Fatalf("symlinked chat entry adopted %d times, want 0", got)
	}
}
