package app

import (
	"os"
	"path/filepath"
	"testing"
)

// chatsdir1333: chatSessionFor must refuse a planted symlinked
// <dataDir>/chats component. Every per-chat consumer guards only
// the chat-dir final component, so chats -> outside passed them
// all and per-chat memory/provider/transcript state loaded from
// (and wrote to) outside the data dir. Inbox/turnjob already
// treat chats/ as the containment boundary.
func TestChatsDirSymlinkRefused1333(t *testing.T) {
	dataDir := t.TempDir()
	outside := t.TempDir()
	chatOutside := filepath.Join(outside, "111")
	if err := os.MkdirAll(chatOutside, 0o700); err != nil {
		t.Fatal(err)
	}
	// Planted provider override outside the data dir: pre-fix it
	// loads into the chat session through the chats symlink.
	if err := os.WriteFile(filepath.Join(chatOutside, chatProviderOverrideFile),
		[]byte(`{"provider":"openai","model":"planted-outside"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dataDir, "chats")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	a := testAppOnDir(t, dataDir)
	cs, err := a.chatSessionFor(111)
	if err == nil {
		t.Fatalf("chatSessionFor through symlinked chats/ succeeded (override=%q model=%q dir=%q); want refusal",
			cs.override, cs.modelOverride, cs.dir)
	}
}

func TestChatsDirRealAndAbsent1333(t *testing.T) {
	// Absent chats/ (first run) still creates a session.
	a := testAppOnDir(t, t.TempDir())
	if _, err := a.chatSessionFor(222); err != nil {
		t.Fatalf("absent chats dir: %v", err)
	}
	// Real chats/ with a real chat dir still works.
	dataDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dataDir, "chats", "333"), 0o700); err != nil {
		t.Fatal(err)
	}
	a2 := testAppOnDir(t, dataDir)
	if _, err := a2.chatSessionFor(333); err != nil {
		t.Fatalf("real chats dir: %v", err)
	}
}

func TestChatsDirSymlinkedAncestor1333(t *testing.T) {
	// A symlinked ancestor ABOVE the data dir stays allowed;
	// containment starts at the app-constructed chats/ component.
	realParent := t.TempDir()
	dataDir := filepath.Join(realParent, "data")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	linkParent := filepath.Join(t.TempDir(), "linkparent")
	if err := os.Symlink(realParent, linkParent); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	a := testAppOnDir(t, filepath.Join(linkParent, "data"))
	if _, err := a.chatSessionFor(444); err != nil {
		t.Fatalf("symlinked ancestor above data dir: %v", err)
	}
}
