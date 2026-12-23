package security

// auditcli1294: `orion audit verify|approvals` final-component
// symlink containment. The daemon saver refuses a symlinked log
// file (statecap25 O_NOFOLLOW), but ReadVerifiedAuditEntries
// followed symlinked audit.jsonl / audit.jsonl.head final
// components, so a planted link adopted an outside forged legacy
// log (unkeyed v0 hash is recomputable) as a verified trust
// receipt. Dir-symlink refusal is auditverify1291's leg; the
// key-FILE symlink follow (statecap15/29) is preserved here.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeForgedLegacyLog1294(t *testing.T, path string) {
	t.Helper()
	ts := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	detail := FormatApprovalDecisionDetail("shell_exec", "approved", "prompt", 42)
	e := Entry{
		Seq:       1,
		Timestamp: ts,
		Actor:     "user",
		Action:    ApprovalDecisionAction,
		Detail:    detail,
		PrevHash:  "",
		Version:   auditVersionLegacy,
	}
	e.Hash = computeHash(e.PrevHash, e.Seq, e.Timestamp, e.Actor, e.Action, e.Detail)
	data, err := json.Marshal(e)
	if err != nil {
		t.Fatalf("marshal forged entry: %v", err)
	}
	if err := os.WriteFile(path, append(data, '\n'), 0o600); err != nil {
		t.Fatalf("write forged log: %v", err)
	}
}

func TestAuditcli1294SymlinkedLogForgedLegacyRefused(t *testing.T) {
	base := t.TempDir()
	outside := filepath.Join(base, "outside.jsonl")
	writeForgedLegacyLog1294(t, outside)
	dir := filepath.Join(base, "data")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(dir, "audit.jsonl")
	if err := os.Symlink(outside, logPath); err != nil {
		t.Fatal(err)
	}
	entries, rep, err := ReadVerifiedAuditEntries(logPath)
	if err == nil && rep.OK {
		t.Fatalf("symlinked log verified OK (%+v, %d entries), want refusal", rep, len(entries))
	}
	if entries != nil {
		t.Fatalf("entries = %v, want nil on refusal (approvals must list nothing)", entries)
	}
}

func TestAuditcli1294SymlinkedHeadRefused(t *testing.T) {
	path := buildVerifyLog(t, 3)
	outside := filepath.Join(filepath.Dir(filepath.Dir(path)), "outside.head")
	if err := os.Rename(path+".head", outside); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, path+".head"); err != nil {
		t.Fatal(err)
	}
	rep, err := VerifyAuditLogReadOnly(path)
	if err == nil && rep.OK {
		t.Fatalf("symlinked head verified OK (%+v), want refusal", rep)
	}
	if !rep.HeadPresent {
		t.Fatalf("HeadPresent = false for symlinked head, want present-but-invalid (%+v)", rep)
	}
}

func TestAuditcli1294RealLogStillVerifies(t *testing.T) {
	path := buildVerifyLog(t, 3)
	rep, err := VerifyAuditLogReadOnly(path)
	if err != nil {
		t.Fatalf("VerifyAuditLogReadOnly: %v", err)
	}
	if !rep.OK || rep.EntriesChecked != 3 || !rep.HeadPresent || rep.HeadSeq != 3 {
		t.Fatalf("report = %+v, want OK 3 entries head seq 3", rep)
	}
}

func TestAuditcli1294AbsentLogErrorUnchanged(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data", "audit.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	entries, rep, err := ReadVerifiedAuditEntries(path)
	if err == nil {
		t.Fatalf("absent log: err = nil rep=%+v, want error", rep)
	}
	if entries != nil {
		t.Fatalf("entries = %v, want nil", entries)
	}
}

func TestAuditcli1294KeyFileSymlinkPreserved(t *testing.T) {
	path := buildVerifyLog(t, 2)
	dir := filepath.Dir(path)
	keyPath := auditKeyPath(dir)
	outside := filepath.Join(filepath.Dir(dir), "outside.key")
	if err := os.Rename(keyPath, outside); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, keyPath); err != nil {
		t.Fatal(err)
	}
	rep, err := VerifyAuditLogReadOnly(path)
	if err != nil {
		t.Fatalf("VerifyAuditLogReadOnly with symlinked key file: %v", err)
	}
	if !rep.OK {
		t.Fatalf("symlinked key file must stay preserved (statecap15/29), got %+v", rep)
	}
}
