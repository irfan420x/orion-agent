package tools

// cronchats1328: cronBuckets and totalCronJobsLocked enumerated
// <dataDir>/chats with plain os.ReadDir, following a planted
// symlink at chats/ — every outside numeric <id> subdir became a
// scheduler bucket (outside cron.json jobs could fire) and the
// global cap count read outside files. The fix Lstat-refuses a
// symlinked/non-directory chats final component (absent keeps
// today's empty/0 semantics, a symlinked dataDir ancestor stays
// allowed, recorded dirFunc buckets still returned) and
// enumerates through an os.OpenRoot anchored at dataDir,
// mirroring refuseSymlinkReviewChatsDir (reviewroots1321).

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func cronChats1328Total(store *PlanningStore) int {
	store.mu.Lock()
	defer store.mu.Unlock()
	return store.totalCronJobsLocked()
}

func cronChats1328Future() string {
	return time.Now().UTC().Truncate(time.Second).Add(time.Hour).Format(time.RFC3339)
}

// Escape: chats/ is a planted symlink to an outside dir holding a
// chat-shaped bucket with a valid job. The scheduler scan must
// not adopt the outside bucket and the cap count must not read
// the outside cron.json.
func TestCronChats1328PlantedChatsSymlinkRefused(t *testing.T) {
	dataDir := t.TempDir()
	outside := t.TempDir()
	job := cronTestJob("cron_outside", "0 9 * * *", "outside job", cronChats1328Future())
	job.ChatID, job.Requester = 999, 999
	// Plant <outside>/999/cron.json directly: writeCronFile
	// would add its own chats/ component, but here outside IS
	// the chats dir the symlink points at.
	chatDir := filepath.Join(outside, fmt.Sprintf("%d", 999))
	if err := os.MkdirAll(chatDir, 0o755); err != nil {
		t.Fatal(err)
	}
	data, err := json.MarshalIndent(struct {
		Jobs []*CronJob `json:"jobs"`
	}{Jobs: []*CronJob{job}}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := atomicWriteFile(filepath.Join(chatDir, cronJobsFile), append(data, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dataDir, "chats")); err != nil {
		t.Fatal(err)
	}
	store := NewPlanningStore(dataDir)
	if buckets := store.cronBuckets(); len(buckets) != 0 {
		t.Fatalf("cronBuckets = %+v, want none (outside bucket adopted through planted chats symlink)", buckets)
	}
	if total := cronChats1328Total(store); total != 0 {
		t.Fatalf("totalCronJobsLocked = %d, want 0 (outside cron.json counted through planted chats symlink)", total)
	}
}

// Preserved: legit real chats/<id> dirs are still scheduler
// buckets and their valid jobs still count toward the cap.
func TestCronChats1328LegitChatDirsKept(t *testing.T) {
	dataDir := t.TempDir()
	future := cronChats1328Future()
	writeCronFile(t, dataDir, 111, []*CronJob{cronTestJob("cron_a", "0 9 * * *", "a", future)})
	other := cronTestJob("cron_b", "0 9 * * *", "b", future)
	other.ChatID, other.Requester = 222, 222
	writeCronFile(t, dataDir, 222, []*CronJob{other})
	store := NewPlanningStore(dataDir)
	buckets := store.cronBuckets()
	if len(buckets) != 2 || buckets[0].chatID != 111 || buckets[1].chatID != 222 {
		t.Fatalf("cronBuckets = %+v, want chats 111 and 222", buckets)
	}
	if buckets[0].dir != filepath.Join(dataDir, "chats", "111") {
		t.Fatalf("bucket dir = %q, want %q", buckets[0].dir, filepath.Join(dataDir, "chats", "111"))
	}
	if total := cronChats1328Total(store); total != 2 {
		t.Fatalf("totalCronJobsLocked = %d, want 2", total)
	}
}

// Preserved: absent chats dir (and a non-directory chats entry)
// keep today's semantics — no disk buckets, cap count 0.
func TestCronChats1328AbsentChatsPreserved(t *testing.T) {
	dataDir := t.TempDir()
	store := NewPlanningStore(dataDir)
	if buckets := store.cronBuckets(); len(buckets) != 0 {
		t.Fatalf("cronBuckets (absent chats) = %+v, want none", buckets)
	}
	if total := cronChats1328Total(store); total != 0 {
		t.Fatalf("totalCronJobsLocked (absent chats) = %d, want 0", total)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "chats"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if buckets := store.cronBuckets(); len(buckets) != 0 {
		t.Fatalf("cronBuckets (chats is a file) = %+v, want none", buckets)
	}
	if total := cronChats1328Total(store); total != 0 {
		t.Fatalf("totalCronJobsLocked (chats is a file) = %d, want 0", total)
	}
}

// Preserved: a symlinked dataDir ancestor is allowed — only the
// chats final component is refused.
func TestCronChats1328SymlinkedDataDirAncestorAllowed(t *testing.T) {
	real := t.TempDir()
	// cronTestJob defaults to chat 111; the cap validator checks
	// the job's ChatID against the bucket, so align it.
	job := cronTestJob("cron_a", "0 9 * * *", "a", cronChats1328Future())
	job.ChatID, job.Requester = 123, 123
	writeCronFile(t, real, 123, []*CronJob{job})
	link := filepath.Join(t.TempDir(), "data-link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	store := NewPlanningStore(link)
	buckets := store.cronBuckets()
	want := filepath.Join(link, "chats", "123")
	if len(buckets) != 1 || buckets[0].chatID != 123 || buckets[0].dir != want {
		t.Fatalf("cronBuckets = %+v, want one bucket {%s 123}", buckets, want)
	}
	if total := cronChats1328Total(store); total != 1 {
		t.Fatalf("totalCronJobsLocked = %d, want 1", total)
	}
}

// Preserved: recorded dirFunc buckets (F-C25) are still returned
// when the chats dir is refused or absent — they do not depend
// on the chats enumeration.
func TestCronChats1328DirFuncBucketsKeptWhenChatsRefused(t *testing.T) {
	dataDir := t.TempDir()
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(outside, "999"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dataDir, "chats")); err != nil {
		t.Fatal(err)
	}
	store := NewPlanningStore(dataDir)
	custom := filepath.Join(t.TempDir(), "custom-session")
	store.recordDirFuncBucket(custom, 555)
	buckets := store.cronBuckets()
	if len(buckets) != 1 || buckets[0].chatID != 555 || buckets[0].dir != custom {
		t.Fatalf("cronBuckets = %+v, want only the dirFunc bucket {%s 555}", buckets, custom)
	}
	// Absent chats: same dirFunc-only result.
	store2 := NewPlanningStore(t.TempDir())
	store2.recordDirFuncBucket(custom, 555)
	buckets2 := store2.cronBuckets()
	if len(buckets2) != 1 || buckets2[0].chatID != 555 || buckets2[0].dir != custom {
		t.Fatalf("cronBuckets (absent chats) = %+v, want only the dirFunc bucket {%s 555}", buckets2, custom)
	}
}
