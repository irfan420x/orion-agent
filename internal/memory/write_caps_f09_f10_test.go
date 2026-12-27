package memory

// F09/F10 (stability FIX-PLAN): write-side caps must match read
// caps. A write that would produce a file the reader refuses is
// compacted first (history) or explicitly rejected with the
// previous good file and in-memory state intact — never landed.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
)

func TestF09Eight2MiBMessagesRestart(t *testing.T) {
	dir := t.TempDir()
	s, err := NewFileStore(dir)
	if err != nil {
		t.Fatalf("NewFileStore: %v", err)
	}
	for i := 0; i < 8; i++ {
		content := fmt.Sprintf("msg-%d-", i) + strings.Repeat("a", 2<<20)
		if err := s.AddMessage(model.Message{Role: "user", Content: content}); err != nil {
			t.Fatalf("AddMessage %d (2MiB): %v", i, err)
		}
	}
	info, err := os.Stat(filepath.Join(dir, memoryFileName))
	if err != nil {
		t.Fatalf("stat memory.json: %v", err)
	}
	if info.Size() > maxMemoryFileBytes {
		t.Fatalf("memory.json = %d bytes, over read cap %d", info.Size(), maxMemoryFileBytes)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	s2, err := NewFileStore(dir)
	if err != nil {
		t.Fatalf("restart after 8x2MiB messages: %v", err)
	}
	defer func() { _ = s2.Close() }()
	msgs, err := s2.RecentMessages(0)
	if err != nil {
		t.Fatalf("RecentMessages: %v", err)
	}
	if len(msgs) == 0 || !strings.HasPrefix(msgs[len(msgs)-1].Content, "msg-7-") {
		t.Fatalf("newest message not retained after restart: %d messages", len(msgs))
	}
	if len(msgs) >= 8 {
		t.Fatalf("retained %d messages; compaction should have dropped the oldest to fit the cap", len(msgs))
	}
}

func TestF09OversizeSingleMessageRejectedPreserves(t *testing.T) {
	dir := t.TempDir()
	s, err := NewFileStore(dir)
	if err != nil {
		t.Fatalf("NewFileStore: %v", err)
	}
	if err := s.AddFact("k", "v"); err != nil {
		t.Fatalf("AddFact: %v", err)
	}
	if err := s.AddMessage(model.Message{Role: "user", Content: "small"}); err != nil {
		t.Fatalf("AddMessage small: %v", err)
	}
	before, err := os.ReadFile(filepath.Join(dir, memoryFileName))
	if err != nil {
		t.Fatalf("read memory.json: %v", err)
	}
	err = s.AddMessage(model.Message{Role: "user", Content: strings.Repeat("a", (16<<20)+1)})
	if err == nil {
		t.Fatal("oversize single message accepted; want explicit rejection")
	}
	after, err := os.ReadFile(filepath.Join(dir, memoryFileName))
	if err != nil {
		t.Fatalf("read memory.json after reject: %v", err)
	}
	if string(before) != string(after) {
		t.Fatal("rejected write changed the previous good file")
	}
	msgs, err := s.RecentMessages(0)
	if err != nil || len(msgs) != 1 || msgs[0].Content != "small" {
		t.Fatalf("in-memory state after reject = %v, %v; want only the small message", msgs, err)
	}
	// The rejected op stays pending; clearing history rebases
	// behind it and lands (huge add + clear = empty), so the
	// store is not permanently poisoned.
	if err := s.ClearMessages(); err != nil {
		t.Fatalf("ClearMessages after reject: %v", err)
	}
	if err := s.AddMessage(model.Message{Role: "user", Content: "after"}); err != nil {
		t.Fatalf("AddMessage after clear: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	s2, err := NewFileStore(dir)
	if err != nil {
		t.Fatalf("restart: %v", err)
	}
	defer func() { _ = s2.Close() }()
	if fact, ok, _ := s2.GetFact("k"); !ok || fact.Value != "v" {
		t.Fatalf("fact lost across reject/restart: %+v ok=%v", fact, ok)
	}
}

func TestF09OversizeFactRejectedPreservesHistory(t *testing.T) {
	dir := t.TempDir()
	s, err := NewFileStore(dir)
	if err != nil {
		t.Fatalf("NewFileStore: %v", err)
	}
	defer func() { _ = s.Close() }()
	if err := s.AddMessage(model.Message{Role: "user", Content: "keep me"}); err != nil {
		t.Fatalf("AddMessage: %v", err)
	}
	before, _ := os.ReadFile(filepath.Join(dir, memoryFileName))
	if err := s.AddFact("big", strings.Repeat("a", (16<<20)+1)); err == nil {
		t.Fatal("oversize fact accepted; want explicit rejection")
	}
	after, _ := os.ReadFile(filepath.Join(dir, memoryFileName))
	if string(before) != string(after) {
		t.Fatal("rejected fact write changed the previous good file")
	}
	if _, ok, _ := s.GetFact("big"); ok {
		t.Fatal("rejected fact present in memory")
	}
	msgs, _ := s.RecentMessages(0)
	if len(msgs) != 1 || msgs[0].Content != "keep me" {
		t.Fatalf("history after rejected fact = %v, want intact", msgs)
	}
}

func TestF09OldOversizeFileRecoveryCopy(t *testing.T) {
	dir := t.TempDir()
	var msgs []model.Message
	for i := 0; i < 8; i++ {
		msgs = append(msgs, model.Message{Role: "user", Content: fmt.Sprintf("old-%d-", i) + strings.Repeat("a", 2<<20)})
	}
	raw, err := json.MarshalIndent(persisted{
		Version:  1,
		Facts:    []Fact{{Key: "k", Value: "v"}},
		Messages: msgs,
	}, "", "  ")
	if err != nil {
		t.Fatalf("marshal old file: %v", err)
	}
	raw = append(raw, '\n')
	if len(raw) <= maxMemoryFileBytes {
		t.Fatalf("fixture = %d bytes, want over cap %d", len(raw), maxMemoryFileBytes)
	}
	if err := os.WriteFile(filepath.Join(dir, memoryFileName), raw, 0o600); err != nil {
		t.Fatalf("write old file: %v", err)
	}
	s, err := NewFileStore(dir)
	if err != nil {
		t.Fatalf("NewFileStore over old oversize file: %v", err)
	}
	defer func() { _ = s.Close() }()
	copies, err := filepath.Glob(filepath.Join(dir, memoryFileName+".oversize-*.bak"))
	if err != nil || len(copies) != 1 {
		t.Fatalf("recovery copies = %v, %v; want exactly one", copies, err)
	}
	saved, err := os.ReadFile(copies[0])
	if err != nil || string(saved) != string(raw) {
		t.Fatalf("recovery copy is not the exact old file (err=%v, %d vs %d bytes)", err, len(saved), len(raw))
	}
	info, err := os.Stat(filepath.Join(dir, memoryFileName))
	if err != nil || info.Size() > maxMemoryFileBytes {
		t.Fatalf("recovered memory.json size = %v, err=%v; want within cap", info, err)
	}
	if fact, ok, _ := s.GetFact("k"); !ok || fact.Value != "v" {
		t.Fatalf("fact lost in recovery: %+v ok=%v", fact, ok)
	}
	got, _ := s.RecentMessages(0)
	if len(got) == 0 || !strings.HasPrefix(got[len(got)-1].Content, "old-7-") {
		t.Fatalf("newest message lost in recovery: %d messages", len(got))
	}
	// Second open is a plain open: no second recovery copy.
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	s2, err := NewFileStore(dir)
	if err != nil {
		t.Fatalf("second open: %v", err)
	}
	_ = s2.Close()
	copies, _ = filepath.Glob(filepath.Join(dir, memoryFileName+".oversize-*.bak"))
	if len(copies) != 1 {
		t.Fatalf("recovery copies after second open = %v, want still one", copies)
	}
}

func TestF09OldOversizeGarbageRefusedCopyKept(t *testing.T) {
	dir := t.TempDir()
	raw := []byte(strings.Repeat("x", maxMemoryFileBytes+1))
	if err := os.WriteFile(filepath.Join(dir, memoryFileName), raw, 0o600); err != nil {
		t.Fatalf("write garbage: %v", err)
	}
	_, err := NewFileStore(dir)
	if err == nil || !strings.Contains(err.Error(), "byte cap") {
		t.Fatalf("oversize garbage: err=%v, want byte-cap refusal", err)
	}
	after, _ := os.ReadFile(filepath.Join(dir, memoryFileName))
	if string(after) != string(raw) {
		t.Fatal("refused recovery changed the original file")
	}
	copies, _ := filepath.Glob(filepath.Join(dir, memoryFileName+".oversize-*.bak"))
	if len(copies) != 1 {
		t.Fatalf("recovery copies = %v, want one copy kept", copies)
	}
	saved, _ := os.ReadFile(copies[0])
	if string(saved) != string(raw) {
		t.Fatal("recovery copy is not the exact original")
	}
}

func TestF10TypedWriteCapBoundary(t *testing.T) {
	for _, delta := range []int{-1, 0, 1} {
		t.Run(fmt.Sprintf("delta%+d", delta), func(t *testing.T) {
			dir := t.TempDir()
			ts, err := NewTypedStore(dir)
			if err != nil {
				t.Fatalf("NewTypedStore: %v", err)
			}
			m := TypedMemory{Name: "cap-note", Description: "d", Type: TypeUser, Body: "x"}
			base, err := MarshalTypedMemory(m)
			if err != nil {
				t.Fatalf("MarshalTypedMemory: %v", err)
			}
			// Header included: pad the body so the whole file is
			// exactly cap+delta bytes.
			m.Body = strings.Repeat("a", maxTypedMemoryBytes+delta-(len(base)-1))
			data, err := MarshalTypedMemory(m)
			if err != nil || len(data) != maxTypedMemoryBytes+delta {
				t.Fatalf("fixture = %d bytes (err %v), want %d", len(data), err, maxTypedMemoryBytes+delta)
			}
			// A previous good version must survive a rejection.
			good := m
			good.Body = "good"
			if err := ts.Save(good); err != nil {
				t.Fatalf("Save good: %v", err)
			}
			err = ts.Save(m)
			if delta > 0 {
				if err == nil {
					t.Fatal("typed memory one byte over the read cap accepted")
				}
				loaded, found, lerr := ts.Load("cap-note")
				if lerr != nil || !found || loaded.Body != "good" {
					t.Fatalf("after rejection Load = %+v found=%v err=%v; want previous good", loaded, found, lerr)
				}
				list, lerr := ts.List()
				if lerr != nil || len(list) != 1 {
					t.Fatalf("List after rejection = %d, %v; want count unchanged at 1", len(list), lerr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Save at cap%+d: %v", delta, err)
			}
			loaded, found, lerr := ts.Load("cap-note")
			if lerr != nil || !found || len(loaded.Body) != len(m.Body) {
				t.Fatalf("accepted typed memory not readable: found=%v body=%d err=%v", found, len(loaded.Body), lerr)
			}
		})
	}
}
