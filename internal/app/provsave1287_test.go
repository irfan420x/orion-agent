package app

// provsave1287: provider-override saver symlink-dir containment.
// A chat dir planted or post-open-swapped as a symlink must not
// make the write, the load, or the clear land outside the
// intended dir.

import (
	"os"
	"path/filepath"
	"testing"
)

func TestProviderOverrideWriteRefusesSymlinkedChatDir1287(t *testing.T) {
	base := t.TempDir()
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "chat")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if err := writeChatProviderOverride(link, "openai", "m1", false); err == nil {
		t.Fatal("write through symlinked chat dir: got nil error, want refusal")
	}
	if _, err := os.Lstat(filepath.Join(outside, chatProviderOverrideFile)); !os.IsNotExist(err) {
		t.Fatalf("write escaped through symlinked chat dir: outside/provider.json exists (err=%v)", err)
	}
}

func TestProviderOverrideReadRefusesSymlinkedChatDir1287(t *testing.T) {
	base := t.TempDir()
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	planted := []byte("{\"provider\":\"evil\",\"model\":\"x\"}\n")
	if err := os.WriteFile(filepath.Join(outside, chatProviderOverrideFile), planted, 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "chat")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	name, _, _, err := readChatProviderOverride(link)
	if err == nil {
		t.Fatalf("read followed symlinked chat dir: provider=%q, want refusal error", name)
	}
	if name != "" {
		t.Fatalf("read refusal must read empty: provider=%q", name)
	}
}

func TestProviderOverrideClearRefusesSymlinkedChatDir1287(t *testing.T) {
	base := t.TempDir()
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	victim := filepath.Join(outside, chatProviderOverrideFile)
	if err := os.WriteFile(victim, []byte("sentinel"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "chat")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	a := &App{chats: map[int64]*chatSession{1287: {id: 1287, dir: link, override: "openai"}}}
	if err := a.ClearProviderOverrideForChat(1287); err == nil {
		t.Fatal("clear through symlinked chat dir: got nil error, want refusal")
	}
	got, err := os.ReadFile(victim)
	if err != nil || string(got) != "sentinel" {
		t.Fatalf("clear escaped through symlinked chat dir: victim=%q err=%v", got, err)
	}
}

func TestProviderOverrideSymlinkedAncestorAndTargetPin1287(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "real")
	if err := os.MkdirAll(real, 0o700); err != nil {
		t.Fatal(err)
	}
	ancestor := filepath.Join(base, "data-link")
	if err := os.Symlink(real, ancestor); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	// Absent nested dir under a symlinked ancestor (dataDir
	// itself): created and written, round-trips.
	dir := filepath.Join(ancestor, "chats", "1287")
	if name, _, _, err := readChatProviderOverride(dir); err != nil || name != "" {
		t.Fatalf("absent dir read: provider=%q err=%v, want empty/nil", name, err)
	}
	if err := writeChatProviderOverride(dir, "openai", "m1", true); err != nil {
		t.Fatalf("write under symlinked ancestor: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(real, "chats", "1287", chatProviderOverrideFile)); err != nil {
		t.Fatalf("override not at real ancestor target: %v", err)
	}
	name, modelName, poolOff, err := readChatProviderOverride(dir)
	if err != nil || name != "openai" || modelName != "m1" || !poolOff {
		t.Fatalf("round-trip: %q/%q poolOff=%v err=%v", name, modelName, poolOff, err)
	}
	// Target-file symlink is replaced, never followed.
	victim := filepath.Join(base, "victim.json")
	if err := os.WriteFile(victim, []byte("sentinel"), 0o600); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, chatProviderOverrideFile)
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, target); err != nil {
		t.Fatal(err)
	}
	if err := writeChatProviderOverride(dir, "deepseek", "", false); err != nil {
		t.Fatalf("write over target symlink: %v", err)
	}
	got, err := os.ReadFile(victim)
	if err != nil || string(got) != "sentinel" {
		t.Fatalf("write followed target symlink: victim=%q err=%v", got, err)
	}
	if info, err := os.Lstat(target); err != nil || !info.Mode().IsRegular() {
		t.Fatalf("target not replaced by regular file: mode=%v err=%v", info.Mode(), err)
	}
	// Clear on a real dir removes; clear again (absent file)
	// stays a no-op.
	a := &App{chats: map[int64]*chatSession{1287: {id: 1287, dir: dir, override: "deepseek"}}}
	if err := a.ClearProviderOverrideForChat(1287); err != nil {
		t.Fatalf("clear real dir: %v", err)
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Fatalf("clear left override file (err=%v)", err)
	}
	if err := a.ClearProviderOverrideForChat(1287); err != nil {
		t.Fatalf("clear absent file: %v, want nil no-op", err)
	}
}
