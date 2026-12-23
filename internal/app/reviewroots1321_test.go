package app

// reviewroots1321: reviewSessionRoots enumerated <dataDir>/chats
// with plain os.ReadDir, following a planted symlink at chats/ —
// every outside subdir became a nightly-review session root, so
// outside transcripts were read and sent to the review provider.
// The fix Lstat-refuses a symlinked/non-directory chats final
// component (absent stays the global-root-only list, a symlinked
// dataDir ancestor stays allowed) and enumerates through an
// os.OpenRoot anchored at dataDir.

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/config"
)

func reviewRootsApp(dataDir string, logBuf *bytes.Buffer) *App {
	a := &App{Config: &config.Config{DataDir: dataDir}}
	if logBuf != nil {
		a.Logger = log.New(logBuf, "", 0)
	}
	return a
}

// Escape: chats/ is a planted symlink to an outside dir holding a
// chat-shaped subdir. No outside root may be adopted; the sweep
// keeps the global root only and the refusal is logged.
func TestReviewRoots1321PlantedChatsSymlinkRefused(t *testing.T) {
	dataDir := t.TempDir()
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(outside, "999", "sessions"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dataDir, "chats")); err != nil {
		t.Fatal(err)
	}
	var logBuf bytes.Buffer
	roots := reviewRootsApp(dataDir, &logBuf).reviewSessionRoots()
	if len(roots) != 1 || roots[0] != dataDir {
		t.Fatalf("roots = %v, want only [%s] (outside chat root adopted through planted chats symlink)", roots, dataDir)
	}
	if !strings.Contains(logBuf.String(), "chats") {
		t.Fatalf("refusal not logged, log = %q", logBuf.String())
	}
}

// Preserved: a legit regular chats/<id> dir is still a root.
func TestReviewRoots1321LegitChatDirKept(t *testing.T) {
	dataDir := t.TempDir()
	chatDir := filepath.Join(dataDir, "chats", "123")
	if err := os.MkdirAll(chatDir, 0o700); err != nil {
		t.Fatal(err)
	}
	roots := reviewRootsApp(dataDir, nil).reviewSessionRoots()
	if len(roots) != 2 || roots[0] != dataDir || roots[1] != chatDir {
		t.Fatalf("roots = %v, want [%s %s]", roots, dataDir, chatDir)
	}
}

// Preserved: absent chats dir and a non-directory chats entry both
// keep today's global-root-only semantics (no error surface —
// reviewSessionRoots has none).
func TestReviewRoots1321AbsentOrNonDirChatsGlobalOnly(t *testing.T) {
	t.Run("absent", func(t *testing.T) {
		dataDir := t.TempDir()
		roots := reviewRootsApp(dataDir, nil).reviewSessionRoots()
		if len(roots) != 1 || roots[0] != dataDir {
			t.Fatalf("roots = %v, want only [%s]", roots, dataDir)
		}
	})
	t.Run("regular file", func(t *testing.T) {
		dataDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dataDir, "chats"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		roots := reviewRootsApp(dataDir, nil).reviewSessionRoots()
		if len(roots) != 1 || roots[0] != dataDir {
			t.Fatalf("roots = %v, want only [%s]", roots, dataDir)
		}
	})
}

// Preserved: a symlinked dataDir ancestor is allowed — only the
// chats final component is refused.
func TestReviewRoots1321SymlinkedDataDirAncestorAllowed(t *testing.T) {
	real := t.TempDir()
	chatDir := filepath.Join(real, "chats", "123")
	if err := os.MkdirAll(chatDir, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "data-link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	roots := reviewRootsApp(link, nil).reviewSessionRoots()
	want := filepath.Join(link, "chats", "123")
	if len(roots) != 2 || roots[0] != link || roots[1] != want {
		t.Fatalf("roots = %v, want [%s %s]", roots, link, want)
	}
}

// Preserved: a symlinked per-chat entry inside a real chats dir
// stays skipped (DirEntry type bits), real siblings still listed.
func TestReviewRoots1321SymlinkedChatEntrySkipped(t *testing.T) {
	dataDir := t.TempDir()
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dataDir, "chats", "123"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dataDir, "chats", "999")); err != nil {
		t.Fatal(err)
	}
	roots := reviewRootsApp(dataDir, nil).reviewSessionRoots()
	want := filepath.Join(dataDir, "chats", "123")
	if len(roots) != 2 || roots[1] != want {
		t.Fatalf("roots = %v, want [%s %s] only", roots, dataDir, want)
	}
}
