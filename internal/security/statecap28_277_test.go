package security

import (
	"os"
	"path/filepath"
	"testing"
)

// statecap28 r277: audit dir chmod is fd-bound; a symlinked
// data dir is still tightened (by design), a non-dir refused,
// and the signed head stays 0600 via the held fd.
func TestAuditDirChmodBound28(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "real")
	if err := os.Mkdir(real, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	al, err := NewAuditLog(filepath.Join(link, "audit.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	_ = al
	if fi, _ := os.Stat(real); fi.Mode().Perm() != 0o700 {
		t.Fatalf("symlinked data dir perm = %o, want 700 tightened", fi.Mode().Perm())
	}
	if fi, err := os.Stat(filepath.Join(real, "audit.jsonl.head")); err == nil && fi.Mode().Perm() != 0o600 {
		t.Fatalf("head perm = %o, want 600", fi.Mode().Perm())
	}
	file := filepath.Join(base, "file")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(file, 0o644); err != nil { // umask-proof
		t.Fatal(err)
	}
	if err := chmodDirBound(file, 0o700); err == nil {
		t.Fatal("chmodDirBound(regular file) = nil, want refusal")
	}
	if fi, _ := os.Stat(file); fi.Mode().Perm() != 0o644 {
		t.Fatalf("file perm = %o, want 644 intact", fi.Mode().Perm())
	}
}
