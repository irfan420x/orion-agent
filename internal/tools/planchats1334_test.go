package tools

// planchats1334: the planning bucket <dataDir>/chats/<chatID>
// read legs (loadTodos/loadTasks/loadCronJobs/loadStoredPlan)
// never called ensurePlanningDir, so a planted <dataDir>/chats
// symlink loaded outside todos/tasks/cron jobs/plans into the
// chat; and ensurePlanningDir ran MkdirAll before its
// containment check, creating <outside>/<chatID> before
// refusing. Cron enumeration was already guarded
// (cronchats1328); this closes the direct bucket leg.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func planChats1334Write(t *testing.T, path string, v any) {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(data, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
}

// Escape: chats/ is a planted symlink to an outside dir holding
// a full bucket. Every load leg must refuse, not load outside
// state.
func TestPlanChats1334PlantedChatsSymlinkLoadsRefused(t *testing.T) {
	dataDir := t.TempDir()
	outside := t.TempDir()
	bucket := filepath.Join(outside, "111")
	if err := os.MkdirAll(bucket, 0o700); err != nil {
		t.Fatal(err)
	}
	planChats1334Write(t, filepath.Join(bucket, planningTodosFile), map[string]any{
		"todos": []TodoItem{{Content: "outside todo", Status: TodoPending}},
	})
	planChats1334Write(t, filepath.Join(bucket, planningTasksFile), map[string]any{
		"tasks": []*Task{{ID: "task_outside", Title: "outside task", Status: TaskPending}},
	})
	job := cronTestJob("cron_outside", "0 9 * * *", "outside job",
		time.Now().UTC().Add(time.Hour).Format(time.RFC3339))
	planChats1334Write(t, filepath.Join(bucket, cronJobsFile), map[string]any{
		"jobs": []*CronJob{job},
	})
	planChats1334Write(t, filepath.Join(bucket, planningPlansFile), map[string]any{
		"plan": &planState{ID: "plan_outside", Goal: "outside plan", Requester: 111,
			ExpiresAt: time.Now().UTC().Add(time.Hour).Format(time.RFC3339)},
	})
	if err := os.Symlink(outside, filepath.Join(dataDir, "chats")); err != nil {
		t.Fatal(err)
	}
	store := NewPlanningStore(dataDir)
	dir := filepath.Join(dataDir, "chats", "111")
	store.mu.Lock()
	defer store.mu.Unlock()
	if todos, err := store.loadTodos(dir, ""); err == nil {
		t.Errorf("loadTodos through planted chats symlink = %+v, want refusal", todos)
	}
	if tasks, err := store.loadTasks(dir, ""); err == nil {
		t.Errorf("loadTasks through planted chats symlink = %+v, want refusal", tasks)
	}
	if doc, err := loadCronJobs(store, dir, ""); err == nil {
		t.Errorf("loadCronJobs through planted chats symlink = %+v, want refusal", doc.validJobs())
	}
	if plan, _, err := loadStoredPlan(store, dir, ""); err == nil {
		t.Errorf("loadStoredPlan through planted chats symlink = %+v, want refusal", plan)
	}
}

// Escape (write side effect): ensurePlanningDir must refuse a
// planted chats symlink WITHOUT creating the bucket outside.
func TestPlanChats1334EnsureDoesNotCreateOutsideBucket(t *testing.T) {
	dataDir := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dataDir, "chats")); err != nil {
		t.Fatal(err)
	}
	if err := ensurePlanningDir(filepath.Join(dataDir, "chats", "111"), dataDir); err == nil {
		t.Fatal("ensurePlanningDir through planted chats symlink must refuse")
	}
	if _, err := os.Lstat(filepath.Join(outside, "111")); !os.IsNotExist(err) {
		t.Fatalf("outside bucket was created before refusal (lstat err = %v)", err)
	}
}

// Preserved: absent chats/bucket is empty state and first-run
// creation still works; a real bucket round-trips.
func TestPlanChats1334AbsentAndRealBucketPreserved(t *testing.T) {
	dataDir := t.TempDir()
	store := NewPlanningStore(dataDir)
	dir := filepath.Join(dataDir, "chats", "111")
	store.mu.Lock()
	defer store.mu.Unlock()
	if todos, err := store.loadTodos(dir, ""); err != nil || len(todos) != 0 {
		t.Fatalf("loadTodos absent = %+v, %v; want empty, nil", todos, err)
	}
	if tasks, err := store.loadTasks(dir, ""); err != nil || len(tasks) != 0 {
		t.Fatalf("loadTasks absent = %+v, %v; want empty, nil", tasks, err)
	}
	if doc, err := loadCronJobs(store, dir, ""); err != nil || len(doc.validJobs()) != 0 {
		t.Fatalf("loadCronJobs absent = %+v, %v; want empty, nil", doc, err)
	}
	if plan, expired, err := loadStoredPlan(store, dir, ""); err != nil || plan != nil || expired {
		t.Fatalf("loadStoredPlan absent = %+v, %v, %v; want nil, false, nil", plan, expired, err)
	}
	want := []*Task{{ID: "task_real", Title: "real task", Status: TaskPending}}
	if err := store.saveTasks(dir, "", want); err != nil {
		t.Fatalf("saveTasks first-run: %v", err)
	}
	got, err := store.loadTasks(dir, "")
	if err != nil || len(got) != 1 || got[0].Title != "real task" {
		t.Fatalf("loadTasks real bucket = %+v, %v", got, err)
	}
}

// Preserved: a symlinked dataDir ancestor is allowed, and a
// dirFunc bucket outside the data dir (host-trusted) still
// round-trips.
func TestPlanChats1334AncestorAndDirFuncPreserved(t *testing.T) {
	real := t.TempDir()
	link := filepath.Join(t.TempDir(), "data-link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	store := NewPlanningStore(link)
	dir := filepath.Join(link, "chats", "111")
	store.mu.Lock()
	want := []*Task{{ID: "task_link", Title: "linked ancestor task", Status: TaskPending}}
	if err := store.saveTasks(dir, "", want); err != nil {
		store.mu.Unlock()
		t.Fatalf("saveTasks under symlinked dataDir: %v", err)
	}
	got, err := store.loadTasks(dir, "")
	store.mu.Unlock()
	if err != nil || len(got) != 1 || got[0].Title != "linked ancestor task" {
		t.Fatalf("loadTasks under symlinked dataDir = %+v, %v", got, err)
	}

	store2 := NewPlanningStore(t.TempDir())
	custom := filepath.Join(t.TempDir(), "custom-session")
	store2.mu.Lock()
	defer store2.mu.Unlock()
	if err := store2.saveTasks(custom, "", want); err != nil {
		t.Fatalf("saveTasks dirFunc bucket outside dataDir: %v", err)
	}
	got, err = store2.loadTasks(custom, "")
	if err != nil || len(got) != 1 {
		t.Fatalf("loadTasks dirFunc bucket outside dataDir = %+v, %v", got, err)
	}
}
