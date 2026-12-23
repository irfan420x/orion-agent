package inbox

import (
	"os"
	"path/filepath"
	"testing"
)

// inboxsave1270: lock() did MkdirAll(<dataDir>/chats/<chatID>) and
// writeLocked CreateTemp+Rename with no symlink check, so a planted
// symlink at the chat dir (or at chats/ itself) redirected
// inbox.lock and inbox.json (queued owner-message text) outside the
// intended dir. Append must refuse a symlinked chats/ or chat dir
// with an error (queueOwnerMessage already logs it and runs the
// message anyway — fail-open), while a symlinked target file stays
// safe by rename semantics (the link is replaced, never followed)
// and a symlinked dataDir itself stays legitimate (configured root;
// containment starts at chats/).
func TestInboxSaveSymlinkDir1270(t *testing.T) {
	item := Item{UpdateID: 10, Text: "hi"}

	t.Run("symlink chat dir writes nothing outside", func(t *testing.T) {
		outside := t.TempDir()
		dataDir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dataDir, "chats"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(dataDir, "chats", "42")); err != nil {
			t.Fatal(err)
		}
		if _, err := New(dataDir, 42).Append(item); err == nil {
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
		if _, err := New(dataDir, 42).Append(item); err == nil {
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
		const sentinel = `[{"update_id":99,"kind":"text","text":"victim","received_at":"2026-01-01T00:00:00Z","status":"queued"}]`
		if err := os.WriteFile(victim, []byte(sentinel), 0o600); err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(dataDir, "chats", "42")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(victim, filepath.Join(dir, "inbox.json")); err != nil {
			t.Fatal(err)
		}
		if _, err := New(dataDir, 42).Append(item); err != nil {
			t.Fatalf("symlink target: want nil, got %v", err)
		}
		got, err := os.ReadFile(victim)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != sentinel {
			t.Fatalf("victim overwritten through symlink: %q", got)
		}
		info, err := os.Lstat(filepath.Join(dir, "inbox.json"))
		if err != nil {
			t.Fatal(err)
		}
		if !info.Mode().IsRegular() {
			t.Fatalf("inbox file mode = %v, want regular (link replaced)", info.Mode())
		}
	})

	t.Run("symlink dataDir still persists", func(t *testing.T) {
		real := t.TempDir()
		link := filepath.Join(t.TempDir(), "data")
		if err := os.Symlink(real, link); err != nil {
			t.Fatal(err)
		}
		if _, err := New(link, 42).Append(item); err != nil {
			t.Fatalf("symlink dataDir: want nil, got %v", err)
		}
		if _, err := os.Stat(filepath.Join(real, "chats", "42", "inbox.json")); err != nil {
			t.Fatalf("inbox not persisted under real dataDir: %v", err)
		}
	})

	t.Run("real dir still persists 0600", func(t *testing.T) {
		dataDir := t.TempDir()
		if _, err := New(dataDir, 42).Append(item); err != nil {
			t.Fatalf("real dir: want nil, got %v", err)
		}
		path := filepath.Join(dataDir, "chats", "42", "inbox.json")
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("inbox not persisted: %v", err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("inbox file perm = %o, want 600", info.Mode().Perm())
		}
		items, err := New(dataDir, 42).Load()
		if err != nil || len(items) != 1 || items[0].UpdateID != 10 {
			t.Fatalf("round trip = %+v err=%v, want 1 item update 10", items, err)
		}
	})
}
