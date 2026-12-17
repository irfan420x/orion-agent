package security

// statecap13 r261: Append-side line-cap guard (Vega statecap4
// verdict residual). Readers refuse any audit line over 1 MiB
// (statecap4 maxAuditLineBytes); Append must never write a line
// its own readers would refuse, or one oversized caller bricks
// the log until manual surgery. Refuse-not-repair: over-cap
// appends error, log + head stay byte-identical, seq unchanged,
// and the next normal append still lands.

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func statecap13Open(t *testing.T) (*AuditLog, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	al, err := NewAuditLog(path)
	if err != nil {
		t.Fatalf("NewAuditLog: %v", err)
	}
	if _, err := al.Append("system", "boot", "normal entry"); err != nil {
		t.Fatalf("seed Append: %v", err)
	}
	return al, path
}

func statecap13Snapshot(t *testing.T, path string) (logBytes, headBytes []byte) {
	t.Helper()
	logBytes, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read log: %v", err)
	}
	headBytes, err = os.ReadFile(path + ".head")
	if err != nil {
		t.Fatalf("read head: %v", err)
	}
	return logBytes, headBytes
}

func statecap13AssertUnchanged(t *testing.T, al *AuditLog, path string, logBefore, headBefore []byte) {
	t.Helper()
	logAfter, headAfter := statecap13Snapshot(t, path)
	if !bytes.Equal(logBefore, logAfter) {
		t.Errorf("log changed after refused Append: %d -> %d bytes", len(logBefore), len(logAfter))
	}
	if !bytes.Equal(headBefore, headAfter) {
		t.Errorf("head changed after refused Append")
	}
	entries, err := al.Entries()
	if err != nil {
		t.Fatalf("Entries after refused Append: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("entries = %d, want 1 (refused append must not land)", len(entries))
	}
	e, err := al.Append("system", "after", "still works")
	if err != nil {
		t.Fatalf("Append after refusal: %v", err)
	}
	if e.Seq != 2 {
		t.Errorf("seq after refusal = %d, want 2", e.Seq)
	}
	if err := al.Verify(); err != nil {
		t.Errorf("Verify after refusal + append: %v", err)
	}
}

func TestStatecap13AppendOverCapDetailRefused(t *testing.T) {
	al, path := statecap13Open(t)
	logBefore, headBefore := statecap13Snapshot(t, path)
	if _, err := al.Append("system", "big", strings.Repeat("a", (1<<20)+1)); err == nil {
		t.Fatal("Append with >1MiB detail = nil error, want refusal")
	}
	statecap13AssertUnchanged(t, al, path, logBefore, headBefore)
}

func TestStatecap13AppendOverCapActorActionRefused(t *testing.T) {
	al, path := statecap13Open(t)
	logBefore, headBefore := statecap13Snapshot(t, path)
	if _, err := al.Append(strings.Repeat("a", (1<<20)+1), "act", "d"); err == nil {
		t.Fatal("Append with >1MiB actor = nil error, want refusal")
	}
	if _, err := al.Append("actor", strings.Repeat("a", (1<<20)+1), "d"); err == nil {
		t.Fatal("Append with >1MiB action = nil error, want refusal")
	}
	statecap13AssertUnchanged(t, al, path, logBefore, headBefore)
}

// Raw detail is well under the cap, but JSON escaping expands
// each '<' to a 6-byte unicode escape, so the encoded line
// exceeds 1 MiB: the guard must judge the encoded line, not
// the raw fields alone.
func TestStatecap13AppendEscapeExpansionRefused(t *testing.T) {
	al, path := statecap13Open(t)
	logBefore, headBefore := statecap13Snapshot(t, path)
	if _, err := al.Append("system", "esc", strings.Repeat("<", 200_000)); err == nil {
		t.Fatal("Append with escape-expanding detail = nil error, want refusal")
	}
	statecap13AssertUnchanged(t, al, path, logBefore, headBefore)
}

// Innocent leg: a large-but-under-cap entry still appends,
// verifies, and round-trips byte-identical detail.
func TestStatecap13AppendUnderCapLargeDetailOK(t *testing.T) {
	al, _ := statecap13Open(t)
	detail := strings.Repeat("b", 900_000)
	e, err := al.Append("system", "large", detail)
	if err != nil {
		t.Fatalf("Append 900k detail: %v", err)
	}
	if e.Seq != 2 || e.Detail != detail {
		t.Errorf("entry seq/detail mismatch: seq=%d detailLen=%d", e.Seq, len(e.Detail))
	}
	if err := al.Verify(); err != nil {
		t.Errorf("Verify: %v", err)
	}
	entries, err := al.Entries()
	if err != nil {
		t.Fatalf("Entries: %v", err)
	}
	if len(entries) != 2 || entries[1].Detail != detail {
		t.Errorf("round-trip mismatch: entries=%d", len(entries))
	}
}
