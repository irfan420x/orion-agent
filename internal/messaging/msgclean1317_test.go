package messaging

import (
	"os"
	"path/filepath"
	"testing"
)

// msgclean1317: ".." after a symlinked component in the
// caller-spelled sessions path must resolve lexically on every
// leg. Dir(path) already collapses link/.. lexically, so the
// msgsesssave1296 dir check and the save leg use the lexical
// dir — but readDiskSessions opened s.path verbatim and
// filesystem-resolved link/.. to the parent of the link
// target, loading pre-planted sessions from outside the
// intended dir.
func TestSessionStoreDotDotAfterSymlinkPlantedNotLoaded1317(t *testing.T) {
	base := t.TempDir()
	outside := filepath.Join(base, "outside")
	sub := filepath.Join(outside, "sub")
	if err := os.MkdirAll(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	seed := []byte("{\"version\":1,\"sessions\":{\"42\":{\"chat_id\":42,\"title\":\"planted\",\"footer_enabled\":true}}}\n")
	if err := os.WriteFile(filepath.Join(outside, "sessions.json"), seed, 0o600); err != nil {
		t.Fatal(err)
	}
	inner := filepath.Join(base, "inner")
	if err := os.MkdirAll(inner, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(sub, filepath.Join(inner, "link")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	// Lexical file is inner/sessions.json (absent = empty);
	// filesystem resolution would read outside/sessions.json.
	path := inner + "/link/../sessions.json"

	store := NewSessionStore(path, true)
	if err := store.LoadError(); err != nil {
		t.Fatalf("LoadError = %v, want nil (lexical file absent)", err)
	}
	if got := store.Get(42).Title; got != "" {
		t.Fatalf("loaded title %q via link/.. spelling, want defaults (planted outside file must not load)", got)
	}
	if err := store.SetTitle(42, "mine"); err != nil {
		t.Fatalf("SetTitle: %v", err)
	}
	if got := NewSessionStore(path, true).Get(42).Title; got != "mine" {
		t.Fatalf("reloaded title via same spelling = %q, want mine (load/save must agree lexically)", got)
	}
	after, err := os.ReadFile(filepath.Join(outside, "sessions.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(seed) {
		t.Fatalf("outside sessions.json changed:\n%s", after)
	}
}

// msgclean1317 preserved pins: a symlinked ancestor above the
// data dir, a real-dir "a/../" spelling, and an absent data
// dir all keep working exactly as before.
func TestSessionStoreCleanPreservedSpellings1317(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "real")
	if err := os.MkdirAll(filepath.Join(real, "a"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(base, "ancestor")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}

	// Symlinked ancestor, real final dir below it.
	ancPath := filepath.Join(base, "ancestor", "data", "sessions.json")
	store := NewSessionStore(ancPath, true)
	if err := store.LoadError(); err != nil {
		t.Fatalf("ancestor-symlink LoadError: %v", err)
	}
	if err := store.SetTitle(7, "anc"); err != nil {
		t.Fatalf("ancestor-symlink SetTitle: %v", err)
	}
	if got := NewSessionStore(ancPath, true).Get(7).Title; got != "anc" {
		t.Fatalf("ancestor-symlink reload = %q, want anc", got)
	}

	// Real-dir a/../ spelling is the same lexical file.
	dotdotPath := real + "/a/../sessions.json"
	store = NewSessionStore(dotdotPath, true)
	if err := store.SetTitle(8, "dd"); err != nil {
		t.Fatalf("real-dir dotdot SetTitle: %v", err)
	}
	if got := NewSessionStore(filepath.Join(real, "sessions.json"), true).Get(8).Title; got != "dd" {
		t.Fatalf("real-dir dotdot reload = %q, want dd", got)
	}

	// Absent nested dir still created on save.
	absentPath := filepath.Join(base, "nope", "deep", "sessions.json")
	store = NewSessionStore(absentPath, true)
	if err := store.LoadError(); err != nil {
		t.Fatalf("absent-dir LoadError: %v", err)
	}
	if err := store.SetTitle(9, "abs"); err != nil {
		t.Fatalf("absent-dir SetTitle: %v", err)
	}
	if got := NewSessionStore(absentPath, true).Get(9).Title; got != "abs" {
		t.Fatalf("absent-dir reload = %q, want abs", got)
	}
}

// msgclean1317 preserved pins: empty path stays in-memory, and
// a trailing-dot spelling of a symlinked final dir stays
// refused (Dir already Cleans — pin, not new behaviour).
func TestSessionStoreCleanEmptyAndDotDir1317(t *testing.T) {
	store := NewSessionStore("", true)
	if err := store.LoadError(); err != nil {
		t.Fatalf("empty-path LoadError: %v", err)
	}
	if err := store.SetTitle(1, "mem"); err != nil {
		t.Fatalf("empty-path SetTitle: %v", err)
	}
	if got := store.Get(1).Title; got != "mem" {
		t.Fatalf("empty-path title = %q, want mem", got)
	}

	base := t.TempDir()
	target := filepath.Join(base, "target")
	if err := os.MkdirAll(target, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(base, "data")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	store = NewSessionStore(base+"/data/./sessions.json", true)
	if store.LoadError() == nil {
		t.Fatal("LoadError = nil, want refusal for symlinked sessions dir via dot spelling")
	}
	if err := store.SetTitle(1, "x"); err == nil {
		t.Fatal("SetTitle via dot-spelled symlinked dir = nil error, want refusal")
	}
}
