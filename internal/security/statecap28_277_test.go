package security

import (
	"os"
	"path/filepath"
	"testing"
)

// statecap28 r277: audit dir chmod is fd-bound and a
// non-dir is refused. auditsave1290 reverses the original
// symlinked-data-dir pin: a symlinked final log dir now
// refuses open and the victim is left untouched (see
// auditsave1290_test.go).
func TestAuditDirChmodBound28(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "real")
	if err := os.Mkdir(real, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(real, 0o755); err != nil { // umask-proof
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if _, err := NewAuditLog(filepath.Join(link, "audit.jsonl")); err == nil {
		t.Fatal("NewAuditLog(symlinked log dir) = nil, want refusal (auditsave1290)")
	}
	if fi, _ := os.Stat(real); fi.Mode().Perm() != 0o755 {
		t.Fatalf("symlink victim perm = %o, want 755 untouched", fi.Mode().Perm())
	}
	if entries, _ := os.ReadDir(real); len(entries) != 0 {
		t.Fatalf("audit state written into symlink victim: %v", entries)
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
