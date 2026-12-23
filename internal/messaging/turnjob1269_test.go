package messaging

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// turnjob1269: saveTurnJobs did MkdirAll + CreateTemp + Rename on
// <dataDir>/chats/<chatID> with no symlink check, so a planted
// symlink at the chat dir (or at chats/ itself) redirected
// turnjobs.json outside the intended dir. The save must refuse a
// symlinked chats/ or chat dir with an error (callers already
// ignore it — fail-open), while a symlinked target file stays
// safe by rename semantics (the link is replaced, never followed).
func TestSaveTurnJobsSymlinkDir1269(t *testing.T) {
	jobs := []turnJob{{UpdateID: 1, ChatID: 42, Text: "hi", StartedAt: time.Unix(1, 0)}}

	t.Run("symlink chat dir writes nothing outside", func(t *testing.T) {
		outside := t.TempDir()
		dataDir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dataDir, "chats"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(dataDir, "chats", "42")); err != nil {
			t.Fatal(err)
		}
		if err := saveTurnJobs(turnJobPath(dataDir, 42), jobs); err == nil {
			t.Fatal("symlink chat dir: want error, got nil")
		}
		entries, err := os.ReadDir(outside)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Fatalf("outside dir gained %d entries, want 0", len(entries))
		}
	})

	t.Run("symlink chats parent writes nothing outside", func(t *testing.T) {
		outside := t.TempDir()
		dataDir := t.TempDir()
		if err := os.Symlink(outside, filepath.Join(dataDir, "chats")); err != nil {
			t.Fatal(err)
		}
		if err := saveTurnJobs(turnJobPath(dataDir, 42), jobs); err == nil {
			t.Fatal("symlink chats parent: want error, got nil")
		}
		entries, err := os.ReadDir(outside)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Fatalf("outside dir gained %d entries, want 0", len(entries))
		}
	})

	t.Run("symlink target file replaced, victim untouched", func(t *testing.T) {
		dataDir := t.TempDir()
		victim := filepath.Join(t.TempDir(), "victim.json")
		const sentinel = `{"sentinel":true}`
		if err := os.WriteFile(victim, []byte(sentinel), 0o600); err != nil {
			t.Fatal(err)
		}
		dir := filepath.Dir(turnJobPath(dataDir, 42))
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(victim, turnJobPath(dataDir, 42)); err != nil {
			t.Fatal(err)
		}
		if err := saveTurnJobs(turnJobPath(dataDir, 42), jobs); err != nil {
			t.Fatalf("symlink target: want nil, got %v", err)
		}
		got, err := os.ReadFile(victim)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != sentinel {
			t.Fatalf("victim overwritten through symlink: %q", got)
		}
		info, err := os.Lstat(turnJobPath(dataDir, 42))
		if err != nil {
			t.Fatal(err)
		}
		if !info.Mode().IsRegular() {
			t.Fatalf("state file mode = %v, want regular (link replaced)", info.Mode())
		}
	})

	t.Run("real dir still persists 0600", func(t *testing.T) {
		dataDir := t.TempDir()
		if err := saveTurnJobs(turnJobPath(dataDir, 42), jobs); err != nil {
			t.Fatalf("real dir: want nil, got %v", err)
		}
		info, err := os.Stat(turnJobPath(dataDir, 42))
		if err != nil {
			t.Fatalf("state not persisted: %v", err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("state file perm = %o, want 600", info.Mode().Perm())
		}
		if got := loadTurnJobs(turnJobPath(dataDir, 42)); len(got) != 1 || got[0].UpdateID != 1 {
			t.Fatalf("round trip = %+v, want 1 job update 1", got)
		}
	})
}
