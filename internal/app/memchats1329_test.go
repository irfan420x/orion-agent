package app

import (
	"os"
	"path/filepath"
	"testing"
)

// memchats1329: BackfillMemory(includeChatSessions) enumerated
// per-chat session logs with a plain filepath.Glob over
// <dataDir>/chats/*/session-memory.md, so a planted chats symlink
// (or a symlinked per-chat dir / session file) made outside
// session-memory.md content promotable into the shared typed
// store. Enumeration must be contained like reviewroots1321 /
// cronchats1328: refuse a symlinked chats final component,
// enumerate through os.OpenRoot, skip symlinked entries/files.
// (A symlinked dataDir itself is already refused by the memory
// store; pinned below.)

const memChats1329Entry = "## 2026-12-01 10:00:00 UTC\n" +
	"The user picked Poland as the migration target.\n"

func memChats1329Write(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(memChats1329Entry), 0o600); err != nil {
		t.Fatal(err)
	}
}

// memChats1329Backfill runs a dry-run backfill with chat sessions
// included against dataDir, isolated from the real config/home.
func memChats1329Backfill(t *testing.T, dataDir string) int {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ORION_DATA_DIR", dataDir)
	t.Setenv("ORION_MODEL", "")
	t.Setenv("ORION_TELEGRAM_TOKEN", "")
	t.Setenv("ORION_SANDBOX", "off")
	t.Setenv("ORION_SANDBOX_ROOT", "")
	t.Setenv("ORION_PRICE_REFRESH", "off")
	rep, err := BackfillMemory(true, true)
	if err != nil {
		t.Fatalf("BackfillMemory(dry-run, include chats): %v", err)
	}
	return rep.Created
}

func TestMemChats1329PlantedChatsSymlinkRefused(t *testing.T) {
	dataDir := t.TempDir()
	outside := t.TempDir()
	memChats1329Write(t, filepath.Join(outside, "999", "session-memory.md"))
	if err := os.Symlink(outside, filepath.Join(dataDir, "chats")); err != nil {
		t.Fatal(err)
	}
	if created := memChats1329Backfill(t, dataDir); created != 0 {
		t.Fatalf("Created=%d, want 0 (outside session log adopted through planted chats symlink)", created)
	}
}

func TestMemChats1329SymlinkedChatEntryAndFileSkipped(t *testing.T) {
	dataDir := t.TempDir()
	outside := t.TempDir()
	memChats1329Write(t, filepath.Join(outside, "999", "session-memory.md"))
	memChats1329Write(t, filepath.Join(outside, "planted.md"))
	if err := os.MkdirAll(filepath.Join(dataDir, "chats", "555"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "999"), filepath.Join(dataDir, "chats", "999")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "planted.md"),
		filepath.Join(dataDir, "chats", "555", "session-memory.md")); err != nil {
		t.Fatal(err)
	}
	if created := memChats1329Backfill(t, dataDir); created != 0 {
		t.Fatalf("Created=%d, want 0 (outside session log adopted through symlinked chat entry/file)", created)
	}
}

func TestMemChats1329PreservedSemantics(t *testing.T) {
	t.Run("legit chat session promoted", func(t *testing.T) {
		dataDir := t.TempDir()
		memChats1329Write(t, filepath.Join(dataDir, "chats", "555", "session-memory.md"))
		if created := memChats1329Backfill(t, dataDir); created != 1 {
			t.Fatalf("Created=%d, want 1 (legit per-chat session log)", created)
		}
	})
	t.Run("absent chats global only", func(t *testing.T) {
		dataDir := t.TempDir()
		memChats1329Write(t, filepath.Join(dataDir, "session-memory.md"))
		if created := memChats1329Backfill(t, dataDir); created != 1 {
			t.Fatalf("Created=%d, want 1 (global session log, no chats dir)", created)
		}
	})
	// A symlinked dataDir itself is already refused by the memory
	// store before enumeration (stricter than the chats-final-
	// component rule); pin that existing behaviour.
	t.Run("symlinked dataDir refused by store", func(t *testing.T) {
		real := t.TempDir()
		memChats1329Write(t, filepath.Join(real, "chats", "555", "session-memory.md"))
		link := filepath.Join(t.TempDir(), "data-link")
		if err := os.Symlink(real, link); err != nil {
			t.Fatal(err)
		}
		t.Setenv("HOME", t.TempDir())
		t.Setenv("ORION_DATA_DIR", link)
		t.Setenv("ORION_SANDBOX", "off")
		if _, err := BackfillMemory(true, true); err == nil {
			t.Fatal("BackfillMemory via symlinked dataDir: want error, got nil")
		}
	})
}
