package core

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCanonicalToolArguments(t *testing.T) {
	a := CanonicalToolArguments(`{"b":1,"a":2}`)
	b := CanonicalToolArguments(`{"a":2,"b":1}`)
	if a != b {
		t.Errorf("key order changed the canonical form: %q vs %q", a, b)
	}
	if got := CanonicalToolArguments(`  {"a": 2}  `); got != `{"a":2}` {
		t.Errorf("whitespace: got %q, want %q", got, `{"a":2}`)
	}
	if got := CanonicalToolArguments(``); got != `{}` {
		t.Errorf("empty: got %q, want {}", got)
	}
	if got := CanonicalToolArguments(`not json`); got != `not json` {
		t.Errorf("invalid JSON: got %q, want raw text", got)
	}
	if got := CanonicalToolArguments(`[1,2]`); got != `[1,2]` {
		t.Errorf("non-object: got %q, want raw text", got)
	}
	if got := CanonicalToolArguments(`{"n":1.0}`); got != CanonicalToolArguments(`{"n":1}`) {
		t.Errorf("1.0 vs 1 canonicalise differently: %q vs %q", got, CanonicalToolArguments(`{"n":1}`))
	}
}

func TestToolJournalRecordLookup(t *testing.T) {
	dir := t.TempDir()
	j, err := NewToolJournal(dir)
	if err != nil {
		t.Fatalf("NewToolJournal: %v", err)
	}
	if _, _, ok := j.Lookup(100, "echo", `{"text":"hi"}`, 0); ok {
		t.Error("Lookup on an empty journal hit, want miss")
	}
	if err := j.Record(100, "echo", `{"text":"hi"}`, "echo:hi", 0, false); err != nil {
		t.Fatalf("Record: %v", err)
	}
	if got, _, ok := j.Lookup(100, "echo", `{"text":"hi"}`, 0); !ok || got != "echo:hi" {
		t.Errorf("Lookup = %q,%v, want \"echo:hi\",true", got, ok)
	}
	// Occurrence, arguments and update id all discriminate.
	if _, _, ok := j.Lookup(100, "echo", `{"text":"hi"}`, 1); ok {
		t.Error("Lookup occurrence 1 hit, want miss")
	}
	if _, _, ok := j.Lookup(100, "echo", `{"text":"bye"}`, 0); ok {
		t.Error("Lookup different args hit, want miss")
	}
	if _, _, ok := j.Lookup(101, "echo", `{"text":"hi"}`, 0); ok {
		t.Error("Lookup different update hit, want miss")
	}
	if _, _, ok := j.Lookup(100, "other", `{"text":"hi"}`, 0); ok {
		t.Error("Lookup different tool hit, want miss")
	}
	if recs := j.Records(100); len(recs) != 1 {
		t.Errorf("Records(100) = %d, want 1", len(recs))
	}
}

func TestToolJournalPersistsAcrossInstances(t *testing.T) {
	dir := t.TempDir()
	j1, err := NewToolJournal(dir)
	if err != nil {
		t.Fatalf("NewToolJournal: %v", err)
	}
	if err := j1.Record(100, "shell_exec", `{"command":"echo hi"}`, "hi\n", 0, false); err != nil {
		t.Fatalf("Record: %v", err)
	}
	// A second instance on the same dir (a restarted daemon)
	// must see run-1's record: the file is the persistence.
	j2, err := NewToolJournal(dir)
	if err != nil {
		t.Fatalf("NewToolJournal (second instance): %v", err)
	}
	if got, _, ok := j2.Lookup(100, "shell_exec", `{"command":"echo hi"}`, 0); !ok || got != "hi\n" {
		t.Errorf("Lookup after reopen = %q,%v, want \"hi\\n\",true", got, ok)
	}
}

func TestToolJournalPrunesOldFiles(t *testing.T) {
	dir := t.TempDir()
	j, err := NewToolJournal(dir)
	if err != nil {
		t.Fatalf("NewToolJournal: %v", err)
	}
	if err := j.Record(100, "echo", `{"text":"hi"}`, "echo:hi", 0, false); err != nil {
		t.Fatalf("Record: %v", err)
	}
	// Age the file past the 24h retention, then reopen: the
	// record must be gone (Telegram never re-delivers past 24h).
	path := filepath.Join(dir, "100.jsonl")
	old := time.Now().Add(-25 * time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}
	j2, err := NewToolJournal(dir)
	if err != nil {
		t.Fatalf("NewToolJournal (second instance): %v", err)
	}
	if _, _, ok := j2.Lookup(100, "echo", `{"text":"hi"}`, 0); ok {
		t.Error("Lookup hit a pruned record, want miss")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("pruned file still exists (err=%v)", err)
	}
}

func TestToolJournalBadDir(t *testing.T) {
	if _, err := NewToolJournal(""); err == nil {
		t.Error("NewToolJournal(\"\"): expected error, got nil")
	}
	// A path that exists as a file, not a directory.
	f := filepath.Join(t.TempDir(), "afile")
	if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if _, err := NewToolJournal(f); err == nil {
		t.Error("NewToolJournal(file path): expected error, got nil")
	}
}

func TestUpdateIDContext(t *testing.T) {
	if got := UpdateIDFromContext(nil); got != 0 {
		t.Errorf("UpdateIDFromContext(nil) = %d, want 0", got)
	}
	if got := UpdateIDFromContext(context.Background()); got != 0 {
		t.Errorf("UpdateIDFromContext(background) = %d, want 0", got)
	}
	ctx := WithUpdateID(context.Background(), 100)
	if got := UpdateIDFromContext(ctx); got != 100 {
		t.Errorf("UpdateIDFromContext = %d, want 100", got)
	}
	// Clearing the id (subagent child turns) reads back as 0.
	cleared := WithUpdateID(ctx, 0)
	if got := UpdateIDFromContext(cleared); got != 0 {
		t.Errorf("UpdateIDFromContext(cleared) = %d, want 0", got)
	}
	if got := UpdateIDFromContext(WithUpdateID(nil, 7)); got != 7 {
		t.Errorf("UpdateIDFromContext(nil ctx) = %d, want 7", got)
	}
}

// Fix round 1 (P2): a journal record written before the typed
// Failed field existed (legacy shape, no "failed" key) replays as
// not-failed — pinned, including when its result text starts with
// "Error" (replay must not resurrect the prefix sniff). A
// new-shape record with "failed":true replays as failed.
func TestToolJournalLegacyRecordReplaysNotFailed(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().UTC().Format(time.RFC3339Nano)
	legacy := `{"update_id":100,"occurrence":0,"tool":"echo","arguments":"{\"text\":\"hi\"}","result":"Error: old failure text","recorded_at":"` + now + `"}` + "\n"
	current := `{"update_id":100,"occurrence":1,"tool":"echo","arguments":"{\"text\":\"hi\"}","result":"Error: new failure text","failed":true,"recorded_at":"` + now + `"}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "100.jsonl"), []byte(legacy+current), 0600); err != nil {
		t.Fatal(err)
	}
	j, err := NewToolJournal(dir)
	if err != nil {
		t.Fatalf("NewToolJournal: %v", err)
	}
	got, failed, ok := j.Lookup(100, "echo", `{"text":"hi"}`, 0)
	if !ok || got != "Error: old failure text" || failed {
		t.Errorf("legacy Lookup = %q failed=%v ok=%v, want result preserved, failed=false, ok=true", got, failed, ok)
	}
	got, failed, ok = j.Lookup(100, "echo", `{"text":"hi"}`, 1)
	if !ok || got != "Error: new failure text" || !failed {
		t.Errorf("current Lookup = %q failed=%v ok=%v, want result preserved, failed=true, ok=true", got, failed, ok)
	}
}

// union1350 (forkjournal1339 Vega residual): a secret canary in
// browser enter_code arguments AND result must not persist
// verbatim in either the pending intent or the completion
// record. Arguments are hashed (lookup needs equality only);
// the result is redacted/scrubbed before persist. Replay still
// hits for the identical call and misses for different args.
func TestToolJournal1350CanaryNotPersisted(t *testing.T) {
	const canary = "CANARY-SECRET-12345"
	dir := t.TempDir()
	j, err := NewToolJournal(dir)
	if err != nil {
		t.Fatalf("NewToolJournal: %v", err)
	}
	id := TaskIdentity{Surface: "telegram", ChatID: 11, UpdateID: 700}
	args := CanonicalToolArguments(`{"action":"enter_code","code":"` + canary + `","expect_origin":"https://example.com","selector":"#otp"}`)
	if _, _, replayed, err := j.BeginBrowserEffect(id, "browser", args, 0); err != nil || replayed {
		t.Fatalf("BeginBrowserEffect replayed=%v err=%v, want fresh intent", replayed, err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "700.jsonl"))
	if err != nil {
		t.Fatalf("read pending journal: %v", err)
	}
	if strings.Contains(string(raw), canary) {
		t.Fatalf("pending journal persists canary verbatim:\n%s", raw)
	}
	// Pending intent still blocks an identical re-dispatch.
	if _, _, replayed, err := j.BeginBrowserEffect(id, "browser", args, 0); err != nil || !replayed {
		t.Fatalf("BeginBrowserEffect identical replayed=%v err=%v, want replayed unknown-effect", replayed, err)
	}
	if err := j.RecordTask(id, "browser", args, "entered code "+canary+" verified=yes", 0, false); err != nil {
		t.Fatalf("RecordTask: %v", err)
	}
	raw, err = os.ReadFile(filepath.Join(dir, "700.jsonl"))
	if err != nil {
		t.Fatalf("read journal: %v", err)
	}
	if strings.Contains(string(raw), canary) {
		t.Fatalf("journal persists canary verbatim:\n%s", raw)
	}
	got, failed, ok := j.LookupTask(id, "browser", args, 0)
	if !ok || failed || !strings.Contains(got, "verified=yes") || strings.Contains(got, canary) {
		t.Errorf("LookupTask = %q failed=%v ok=%v, want redacted replay with verdict", got, failed, ok)
	}
	other := CanonicalToolArguments(`{"action":"enter_code","code":"999999","expect_origin":"https://example.com","selector":"#otp"}`)
	if _, _, ok := j.LookupTask(id, "browser", other, 0); ok {
		t.Error("LookupTask different code hit, want miss")
	}
	// Restart: hashed records still replay from disk.
	j2, err := NewToolJournal(dir)
	if err != nil {
		t.Fatalf("NewToolJournal (restart): %v", err)
	}
	if got, _, ok := j2.LookupTask(id, "browser", args, 0); !ok || strings.Contains(got, canary) {
		t.Errorf("LookupTask after restart = %q ok=%v, want redacted hit", got, ok)
	}
}
