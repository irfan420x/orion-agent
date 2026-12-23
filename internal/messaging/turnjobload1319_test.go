package messaging

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// turnjobload1319: turnjob1269 hardened only the save WRITE leg.
// loadTurnJobs still followed a planted symlink at chats/, the
// chat dir, or turnjobs.json itself, loading outside state that
// recoverTurnJobs then redelivers to the chat; the empty-jobs
// remove leg (os.Remove) followed a symlinked dir and deleted
// turnjobs.json inside the outside target. Both legs must refuse
// a symlinked chats//chat dir (load: nil, remove: loud error),
// load must refuse a symlinked/non-regular final file, while an
// ancestor (dataDir) symlink, absent dir/file, and legit regular
// load/remove keep working.
func plantTurnJobs(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	data := []byte(`[{"update_id":7,"chat_id":42,"text":"planted","started_at":"2026-01-01T00:00:00Z","result":"injected","done":true}]`)
	if err := os.WriteFile(filepath.Join(dir, "turnjobs.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestLoadTurnJobsSymlink1319(t *testing.T) {
	t.Run("symlink chat dir loads nothing outside", func(t *testing.T) {
		outside := t.TempDir()
		plantTurnJobs(t, outside)
		dataDir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dataDir, "chats"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(dataDir, "chats", "42")); err != nil {
			t.Fatal(err)
		}
		if got := loadTurnJobs(turnJobPath(dataDir, 42)); got != nil {
			t.Fatalf("symlink chat dir: loaded %+v, want nil", got)
		}
	})

	t.Run("symlink chats parent loads nothing outside", func(t *testing.T) {
		outside := t.TempDir()
		plantTurnJobs(t, filepath.Join(outside, "42"))
		dataDir := t.TempDir()
		if err := os.Symlink(outside, filepath.Join(dataDir, "chats")); err != nil {
			t.Fatal(err)
		}
		if got := loadTurnJobs(turnJobPath(dataDir, 42)); got != nil {
			t.Fatalf("symlink chats parent: loaded %+v, want nil", got)
		}
	})

	t.Run("symlink state file loads nothing outside", func(t *testing.T) {
		outside := t.TempDir()
		plantTurnJobs(t, outside)
		dataDir := t.TempDir()
		dir := filepath.Dir(turnJobPath(dataDir, 42))
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(outside, "turnjobs.json"), turnJobPath(dataDir, 42)); err != nil {
			t.Fatal(err)
		}
		if got := loadTurnJobs(turnJobPath(dataDir, 42)); got != nil {
			t.Fatalf("symlink state file: loaded %+v, want nil", got)
		}
	})

	t.Run("ancestor symlink preserved", func(t *testing.T) {
		real := t.TempDir()
		plantTurnJobs(t, filepath.Dir(turnJobPath(real, 42)))
		link := filepath.Join(t.TempDir(), "data-link")
		if err := os.Symlink(real, link); err != nil {
			t.Fatal(err)
		}
		if got := loadTurnJobs(turnJobPath(link, 42)); len(got) != 1 || got[0].UpdateID != 7 {
			t.Fatalf("ancestor symlink: loaded %+v, want 1 job update 7", got)
		}
	})

	t.Run("absent dir and file load nil", func(t *testing.T) {
		dataDir := t.TempDir()
		if got := loadTurnJobs(turnJobPath(dataDir, 42)); got != nil {
			t.Fatalf("absent: loaded %+v, want nil", got)
		}
		if err := os.MkdirAll(filepath.Dir(turnJobPath(dataDir, 42)), 0o700); err != nil {
			t.Fatal(err)
		}
		if got := loadTurnJobs(turnJobPath(dataDir, 42)); got != nil {
			t.Fatalf("absent file: loaded %+v, want nil", got)
		}
	})

	t.Run("legit regular file loads", func(t *testing.T) {
		dataDir := t.TempDir()
		jobs := []turnJob{{UpdateID: 3, ChatID: 42, Text: "hi", StartedAt: time.Unix(1, 0)}}
		if err := saveTurnJobs(turnJobPath(dataDir, 42), jobs); err != nil {
			t.Fatal(err)
		}
		if got := loadTurnJobs(turnJobPath(dataDir, 42)); len(got) != 1 || got[0].UpdateID != 3 {
			t.Fatalf("legit: loaded %+v, want 1 job update 3", got)
		}
	})
}

func TestRemoveTurnJobsSymlink1319(t *testing.T) {
	t.Run("symlink chat dir remove deletes nothing outside", func(t *testing.T) {
		outside := t.TempDir()
		plantTurnJobs(t, outside)
		dataDir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dataDir, "chats"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(dataDir, "chats", "42")); err != nil {
			t.Fatal(err)
		}
		if err := saveTurnJobs(turnJobPath(dataDir, 42), nil); err == nil {
			t.Fatal("symlink chat dir remove: want error, got nil")
		}
		if _, err := os.Stat(filepath.Join(outside, "turnjobs.json")); err != nil {
			t.Fatalf("outside file deleted through symlink: %v", err)
		}
	})

	t.Run("symlink chats parent remove deletes nothing outside", func(t *testing.T) {
		outside := t.TempDir()
		plantTurnJobs(t, filepath.Join(outside, "42"))
		dataDir := t.TempDir()
		if err := os.Symlink(outside, filepath.Join(dataDir, "chats")); err != nil {
			t.Fatal(err)
		}
		if err := saveTurnJobs(turnJobPath(dataDir, 42), nil); err == nil {
			t.Fatal("symlink chats parent remove: want error, got nil")
		}
		if _, err := os.Stat(filepath.Join(outside, "42", "turnjobs.json")); err != nil {
			t.Fatalf("outside file deleted through symlink: %v", err)
		}
	})

	t.Run("symlink state file remove unlinks link only", func(t *testing.T) {
		outside := t.TempDir()
		plantTurnJobs(t, outside)
		dataDir := t.TempDir()
		dir := filepath.Dir(turnJobPath(dataDir, 42))
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(outside, "turnjobs.json"), turnJobPath(dataDir, 42)); err != nil {
			t.Fatal(err)
		}
		if err := saveTurnJobs(turnJobPath(dataDir, 42), nil); err != nil {
			t.Fatalf("symlink state file remove: want nil, got %v", err)
		}
		if _, err := os.Stat(filepath.Join(outside, "turnjobs.json")); err != nil {
			t.Fatalf("victim deleted through symlink: %v", err)
		}
		if _, err := os.Lstat(turnJobPath(dataDir, 42)); !os.IsNotExist(err) {
			t.Fatalf("link still present: %v", err)
		}
	})

	t.Run("absent remove is nil", func(t *testing.T) {
		dataDir := t.TempDir()
		if err := saveTurnJobs(turnJobPath(dataDir, 42), nil); err != nil {
			t.Fatalf("absent remove: want nil, got %v", err)
		}
	})

	t.Run("legit regular remove works", func(t *testing.T) {
		dataDir := t.TempDir()
		jobs := []turnJob{{UpdateID: 3, ChatID: 42, Text: "hi", StartedAt: time.Unix(1, 0)}}
		if err := saveTurnJobs(turnJobPath(dataDir, 42), jobs); err != nil {
			t.Fatal(err)
		}
		if err := saveTurnJobs(turnJobPath(dataDir, 42), nil); err != nil {
			t.Fatalf("legit remove: want nil, got %v", err)
		}
		if _, err := os.Stat(turnJobPath(dataDir, 42)); !os.IsNotExist(err) {
			t.Fatalf("state file still present: %v", err)
		}
	})
}
