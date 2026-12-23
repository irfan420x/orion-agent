package inbox

import (
	"os"
	"path/filepath"
	"testing"
)

// inboxclean1318: NewAt stored the caller dir verbatim and lock()
// raw-Lstat'ed that spelling. Lstat("link") sees the symlink
// (inboxsave1270 refuses it), but Lstat("link/") and
// Lstat("link/.") resolve to the target directory, so the guard
// passed and inbox.lock/inbox.json landed inside the target.
// "base/link/../chat" likewise filesystem-resolved to
// parent-of-target/chat. NewAt must Clean the dir (empty kept:
// Clean("")="." would root an unopened store at cwd), while a
// plain symlinked final dir stays refused, a symlinked ancestor
// and real-dir a/../ stay legitimate, and an absent dir is still
// created.
func TestInboxCleanSymlinkSpelling1318(t *testing.T) {
	item := Item{UpdateID: 10, Text: "hi"}

	for _, suffix := range []string{"/", "/.", "//"} {
		t.Run("symlink dir spelled "+suffix+" refused", func(t *testing.T) {
			outside := t.TempDir()
			link := filepath.Join(t.TempDir(), "chat")
			if err := os.Symlink(outside, link); err != nil {
				t.Fatal(err)
			}
			if _, err := NewAt(link + suffix).Append(item); err == nil {
				t.Fatalf("NewAt(link%q): want error, got nil", suffix)
			}
			entries, err := os.ReadDir(outside)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 0 {
				t.Fatalf("outside dir gained %d entries, want 0", len(entries))
			}
		})
	}

	t.Run("dotdot after symlink resolves lexically", func(t *testing.T) {
		base := t.TempDir()
		outside := t.TempDir()
		sub := filepath.Join(outside, "sub")
		if err := os.MkdirAll(sub, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(sub, filepath.Join(base, "link")); err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(base, "link", "..", "chat")
		// Join already Cleaned dir; spell it verbatim instead.
		dir = base + "/link/../chat"
		if _, err := NewAt(dir).Append(item); err != nil {
			t.Fatalf("dotdot spelling: want nil, got %v", err)
		}
		if _, err := os.Stat(filepath.Join(base, "chat", "inbox.json")); err != nil {
			t.Fatalf("inbox not persisted at lexical base/chat: %v", err)
		}
		if _, err := os.Stat(filepath.Join(outside, "chat", "inbox.json")); !os.IsNotExist(err) {
			t.Fatalf("inbox escaped to parent-of-target/chat: stat err=%v", err)
		}
	})
}

func TestInboxCleanPreserved1318(t *testing.T) {
	item := Item{UpdateID: 10, Text: "hi"}

	t.Run("plain symlink final dir still refused", func(t *testing.T) {
		outside := t.TempDir()
		link := filepath.Join(t.TempDir(), "chat")
		if err := os.Symlink(outside, link); err != nil {
			t.Fatal(err)
		}
		if _, err := NewAt(link).Append(item); err == nil {
			t.Fatal("plain symlink dir: want error, got nil")
		}
	})

	t.Run("symlink ancestor still persists", func(t *testing.T) {
		real := t.TempDir()
		if err := os.MkdirAll(filepath.Join(real, "chat"), 0o700); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(t.TempDir(), "data")
		if err := os.Symlink(real, link); err != nil {
			t.Fatal(err)
		}
		if _, err := NewAt(filepath.Join(link, "chat")).Append(item); err != nil {
			t.Fatalf("symlink ancestor: want nil, got %v", err)
		}
		if _, err := os.Stat(filepath.Join(real, "chat", "inbox.json")); err != nil {
			t.Fatalf("inbox not persisted under real ancestor: %v", err)
		}
	})

	t.Run("absent dir still created", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "new", "chat")
		if _, err := NewAt(dir).Append(item); err != nil {
			t.Fatalf("absent dir: want nil, got %v", err)
		}
		if _, err := os.Stat(filepath.Join(dir, "inbox.json")); err != nil {
			t.Fatalf("inbox not persisted in created dir: %v", err)
		}
	})

	t.Run("real dir a dotdot still persists", func(t *testing.T) {
		base := t.TempDir()
		if err := os.MkdirAll(filepath.Join(base, "a"), 0o700); err != nil {
			t.Fatal(err)
		}
		if _, err := NewAt(base + "/a/../chat").Append(item); err != nil {
			t.Fatalf("real a/../: want nil, got %v", err)
		}
		if _, err := os.Stat(filepath.Join(base, "chat", "inbox.json")); err != nil {
			t.Fatalf("inbox not persisted at base/chat: %v", err)
		}
	})
}

func TestInboxCleanEmpty1318(t *testing.T) {
	if NewAt("").Exists() {
		t.Fatal("empty dir: Exists want false")
	}
	if _, err := NewAt("").Append(Item{UpdateID: 10, Text: "hi"}); err == nil {
		t.Fatal("empty dir: want error, got nil (Clean must not root it at cwd)")
	}
	if _, err := NewAt("").Load(); err == nil {
		t.Fatal("empty dir Load: want error, got nil")
	}
}
