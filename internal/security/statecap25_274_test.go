package security

// statecap25 r274: NewAuditLog create-open followed a symlink
// plant at the log path, then os.Chmod(path,0600) and
// recoverTornTail's os.Truncate(path) damaged the TARGET
// before verify could refuse. Append/locks already refuse
// symlinks (statecap21/23); create-open must match, and the
// victim file must stay byte- and mode-identical.

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStatecap25AuditSymlinkLogRefusedVictimUntouched(t *testing.T) {
	dir := t.TempDir()
	victim := filepath.Join(dir, "victim.txt")
	// No trailing newline: torn-tail recovery would truncate
	// this to zero if it ever followed the symlink.
	content := []byte("victim-data-no-newline")
	if err := os.WriteFile(victim, content, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(victim, 0o644); err != nil { // umask-proof
		t.Fatal(err)
	}
	logPath := filepath.Join(dir, "audit", "audit.jsonl")
	if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, logPath); err != nil {
		t.Fatal(err)
	}
	if _, err := NewAuditLog(logPath); err == nil {
		t.Fatal("symlinked audit log opened through, want refusal")
	}
	after, err := os.ReadFile(victim)
	if err != nil || string(after) != string(content) {
		t.Fatalf("victim content changed: %q err=%v", after, err)
	}
	if fi, err := os.Stat(victim); err != nil || fi.Mode().Perm() != 0o644 {
		t.Fatalf("victim mode changed: %v err=%v, want 644", fi.Mode().Perm(), err)
	}
}

func TestStatecap25AuditRegularLogStillOpens(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "audit", "audit.jsonl")
	al, err := NewAuditLog(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := al.Append("tester", "statecap25", "sanity"); err != nil {
		t.Fatal(err)
	}
	// Reopen: torn-tail recovery on a regular log still works.
	if _, err := NewAuditLog(logPath); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(logPath); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("log mode = %v err=%v, want 600", fi.Mode().Perm(), err)
	}
}
