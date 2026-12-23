package security

// auditsave1290: audit log/head saver symlink-dir
// containment. Final-file legs were NOFOLLOW (statecap
// 20/23/25) but no leg Lstat'd the log dir: NewAuditLog
// followed a planted symlinked dir (chmod victim 0700,
// create log/lock/head inside), Append followed a dir
// swapped post-open, writeHead CreateTemp+Rename landed
// the signed head in the victim. Same class as
// filesave1280..auditkey1289. Behaviour change: a
// legitimately symlinked final log/data dir now refuses
// (reverses statecap28 pin); symlinked ancestors above
// the final dir still work.

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAuditsave1290SymlinkedLogDirOpenRefused(t *testing.T) {
	base := t.TempDir()
	victim := filepath.Join(base, "victim")
	if err := os.Mkdir(victim, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(victim, 0o755); err != nil { // umask-proof
		t.Fatal(err)
	}
	link := filepath.Join(base, "data")
	if err := os.Symlink(victim, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if _, err := NewAuditLog(filepath.Join(link, "audit.jsonl")); err == nil {
		t.Fatal("audit log opened through symlinked log dir, want refusal")
	}
	if entries, _ := os.ReadDir(victim); len(entries) != 0 {
		t.Fatalf("audit state written into victim dir: %v", entries)
	}
	if fi, _ := os.Stat(victim); fi.Mode().Perm() != 0o755 {
		t.Fatalf("victim dir perm = %o, want 755 untouched", fi.Mode().Perm())
	}
}

func TestAuditsave1290WriteHeadSymlinkedDirRefused(t *testing.T) {
	base := t.TempDir()
	victim := filepath.Join(base, "victim")
	if err := os.Mkdir(victim, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "data")
	if err := os.Symlink(victim, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	// Simulates the log dir swapped for a symlink after
	// open: the head saver itself must refuse.
	key := make([]byte, auditKeyLen)
	if err := writeHead(filepath.Join(link, "audit.jsonl.head"), key, 1, "abc"); err == nil {
		t.Fatal("writeHead landed through symlinked dir, want refusal")
	}
	if entries, _ := os.ReadDir(victim); len(entries) != 0 {
		t.Fatalf("head written into victim dir: %v", entries)
	}
}

func TestAuditsave1290AppendAfterDirSwapRefused(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "data")
	al, err := NewAuditLog(filepath.Join(dir, "audit.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := al.Append("owner", "test", "first"); err != nil {
		t.Fatal(err)
	}
	victim := filepath.Join(base, "victim")
	if err := os.Mkdir(victim, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(dir, filepath.Join(base, "data-real")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, dir); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if _, err := al.Append("owner", "test", "second"); err == nil {
		t.Fatal("append landed through swapped symlinked dir, want refusal")
	}
	if entries, _ := os.ReadDir(victim); len(entries) != 0 {
		t.Fatalf("audit state written into victim dir: %v", entries)
	}
}

func TestAuditsave1290HeadTargetSymlinkReplacedNotFollowed(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "data")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	victim := filepath.Join(base, "victim.head")
	if err := os.WriteFile(victim, []byte("sentinel"), 0o600); err != nil {
		t.Fatal(err)
	}
	head := filepath.Join(dir, "audit.jsonl.head")
	if err := os.Symlink(victim, head); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	key := make([]byte, auditKeyLen)
	if err := writeHead(head, key, 1, "abc"); err != nil {
		t.Fatalf("writeHead over target symlink: %v", err)
	}
	if data, err := os.ReadFile(victim); err != nil || string(data) != "sentinel" {
		t.Fatalf("victim file followed/overwritten: %q err=%v", data, err)
	}
	if info, err := os.Lstat(head); err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
		t.Fatalf("head not replaced with regular 0600 file: mode=%v err=%v", info.Mode(), err)
	}
}

func TestAuditsave1290SymlinkedAncestorAndAbsentPreserved(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "real")
	if err := os.Mkdir(real, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	// Absent final dir under a symlinked ancestor: created
	// as before; append + head advance work.
	al, err := NewAuditLog(filepath.Join(link, "data", "audit.jsonl"))
	if err != nil {
		t.Fatalf("open under symlinked ancestor: %v", err)
	}
	if _, err := al.Append("owner", "test", "first"); err != nil {
		t.Fatalf("append under symlinked ancestor: %v", err)
	}
	if err := al.Verify(); err != nil {
		t.Fatalf("verify under symlinked ancestor: %v", err)
	}
}
