package messaging

import (
	"os"
	"path/filepath"
	"testing"
)

// msgsesssave1296: a planted symlink at the sessions data dir must
// not make load read, or save write, sessions.json in the resolved
// target outside the intended dir (saver symlink containment class,
// sidesave1268..auditsave1290). Load refuses (sticky loadErr) and
// every save refuses with the target byte-identical.
func TestSessionStoreSymlinkedDirRefused(t *testing.T) {
	base := t.TempDir()
	target := filepath.Join(base, "target")
	if err := os.MkdirAll(target, 0o700); err != nil {
		t.Fatal(err)
	}
	seed := []byte("{\"version\":1,\"sessions\":{\"42\":{\"chat_id\":42,\"title\":\"planted\",\"footer_enabled\":true}}}\n")
	if err := os.WriteFile(filepath.Join(target, "sessions.json"), seed, 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "data")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	path := filepath.Join(link, "sessions.json")

	store := NewSessionStore(path, true)
	if store.LoadError() == nil {
		t.Fatal("LoadError = nil, want refusal for symlinked sessions dir")
	}
	if got := store.Get(42).Title; got != "" {
		t.Fatalf("loaded title %q through symlinked dir, want defaults", got)
	}
	if err := store.SetTitle(42, "escaped"); err == nil {
		t.Fatal("SetTitle through symlinked dir = nil error, want refusal")
	}
	if err := store.Save(); err == nil {
		t.Fatal("Save through symlinked dir = nil error, want refusal")
	}
	after, err := os.ReadFile(filepath.Join(target, "sessions.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(seed) {
		t.Fatalf("target sessions.json changed through symlink:\n%s", after)
	}
	entries, err := os.ReadDir(target)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() != "sessions.json" {
			t.Fatalf("unexpected file landed in symlink target: %s", e.Name())
		}
	}
}

// msgsesssave1296: the normal (real dir) path still persists
// atomically at 0600 and reloads — the containment check must not
// break ordinary saves, including creating an absent data dir.
func TestSessionStoreRealDirStillPersists1296(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data", "sessions.json")
	store := NewSessionStore(path, true)
	if err := store.LoadError(); err != nil {
		t.Fatalf("LoadError on absent dir: %v", err)
	}
	if err := store.SetTitle(42, "mine"); err != nil {
		t.Fatalf("SetTitle: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("sessions.json perm = %o, want 600", perm)
	}
	if got := NewSessionStore(path, true).Get(42).Title; got != "mine" {
		t.Fatalf("reloaded title = %q, want mine", got)
	}
}
