package security

// statecap20 r268: the audit LOG itself (recoverTornTail,
// readLogEntries, ReadVerifiedAuditEntries) must be bounded like
// the key/head already are (statecap15): cap 64MiB, regular-file
// only, FIFO must not block daemon startup or `orion audit
// verify`; over-cap refused whole and untouched (never truncated
// by torn-tail recovery), valid/torn-tail semantics unchanged.

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestStatecap20AuditLogOverCapRefusedUntouched(t *testing.T) {
	path := buildVerifyLog(t, 2)
	// Sparse-grow past the 64MiB cap: a planted huge log.
	if err := os.Truncate(path, 64<<20+1); err != nil {
		t.Fatal(err)
	}
	if _, err := NewAuditLog(path); err == nil || !strings.Contains(err.Error(), "byte cap") {
		t.Fatalf("over-cap audit log open: err=%v, want cap refusal", err)
	}
	if _, _, err := ReadVerifiedAuditEntries(path); err == nil || !strings.Contains(err.Error(), "byte cap") {
		t.Fatalf("over-cap audit log verify: err=%v, want cap refusal", err)
	}
	st, err := os.Stat(path)
	if err != nil || st.Size() != 64<<20+1 {
		t.Fatalf("over-cap log changed: size=%v err=%v, want untouched %d", st, err, 64<<20+1)
	}
}

func TestStatecap20AuditLogFIFODoesNotBlock(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "audit.jsonl")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	// Sequential, one FIFO each: concurrent writer+reader opens
	// would rendezvous on the same FIFO and mask the hang.
	for _, open := range []func(string) error{
		func(p string) error { _, err := NewAuditLog(p); return err },
		func(p string) error { _, _, err := ReadVerifiedAuditEntries(p); return err },
	} {
		done := make(chan error, 1)
		go func() { done <- open(path) }()
		select {
		case err := <-done:
			if err == nil {
				t.Fatal("FIFO audit log loaded without error")
			}
		case <-time.After(5 * time.Second):
			t.Fatal("audit log load blocked on FIFO")
		}
	}
}

func TestStatecap20AuditLogValidAndTornTailUnchanged(t *testing.T) {
	path := buildVerifyLog(t, 3)
	entries, rep, err := ReadVerifiedAuditEntries(path)
	if err != nil || !rep.OK || len(entries) != 3 || rep.EntriesChecked != 3 {
		t.Fatalf("valid log verify: entries=%d rep=%+v err=%v", len(entries), rep, err)
	}
	// Torn tail (crash mid-append) still recovered on open.
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"seq":4,"actor":"us`); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	al, err := NewAuditLog(path)
	if err != nil {
		t.Fatalf("torn-tail reopen: %v", err)
	}
	got, err := al.Entries()
	if err != nil || len(got) != 3 {
		t.Fatalf("torn-tail entries: n=%d err=%v, want 3", len(got), err)
	}
}
