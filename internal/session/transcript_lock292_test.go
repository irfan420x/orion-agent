package session

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/irfan/orion/internal/model"
)

// secondProcessHandle simulates another process's handle on the
// same transcript file: its own fd, bypassing the in-process
// refcount map (which would return the same handle). Cross-
// process exclusion is the kernel flock's job, so a separate fd
// in this process exercises exactly the same discipline.
func secondProcessHandle(t *testing.T, root, id string) *Transcript {
	t.Helper()
	path := filepath.Join(SessionsDir(root), id+".jsonl")
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_APPEND|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		t.Fatalf("second handle open: %v", err)
	}
	tr := &Transcript{dir: SessionsDir(root), id: id, path: path, f: f, refs: 1}
	if err := tr.scanLocked(); err != nil {
		f.Close()
		t.Fatalf("second handle scan: %v", err)
	}
	t.Cleanup(func() { f.Close() })
	return tr
}

// r292: daemon and CLI both hold the live session transcript;
// interleaved appends from both handles must all land, with
// unique monotonic seqs in file order — neither process loses
// its turn record and neither duplicates a seq.
func TestTranscriptTwoProcessHandlesInterleave(t *testing.T) {
	root := t.TempDir()
	id := NewID()
	daemon := mustOpen(t, root, id)
	defer daemon.Close()
	cli := secondProcessHandle(t, root, id)

	steps := []struct {
		tr      *Transcript
		content string
	}{
		{daemon, "daemon one"},
		{cli, "cli one"},
		{cli, "cli two"},
		{daemon, "daemon two"},
	}
	for _, s := range steps {
		if err := s.tr.AppendMessage(model.Message{Role: "user", Content: s.content}); err != nil {
			t.Fatalf("AppendMessage %q: %v", s.content, err)
		}
	}
	recs, err := cli.Records()
	if err != nil {
		t.Fatalf("Records: %v", err)
	}
	if len(recs) != len(steps) {
		t.Fatalf("Records = %d, want %d", len(recs), len(steps))
	}
	for i, r := range recs {
		if r.Seq != i+1 {
			t.Errorf("record %d seq = %d, want %d (duplicate or gap across processes)", i, r.Seq, i+1)
		}
		if r.Message == nil || r.Message.Content != steps[i].content {
			t.Errorf("record %d = %+v, want content %q", i, r.Message, steps[i].content)
		}
	}
	if got := daemon.Count(); got != len(steps) {
		// daemon's last append resynced past cli's records.
		t.Errorf("daemon Count = %d, want %d", got, len(steps))
	}
	// cli's in-memory count is stale until its next append
	// resyncs — then it must converge and take the next seq.
	if err := cli.AppendMessage(model.Message{Role: "user", Content: "cli three"}); err != nil {
		t.Fatalf("AppendMessage cli three: %v", err)
	}
	if got := cli.Count(); got != len(steps)+1 {
		t.Errorf("cli Count after resync append = %d, want %d", got, len(steps)+1)
	}
	recs, err = cli.Records()
	if err != nil || len(recs) != len(steps)+1 || recs[len(recs)-1].Seq != len(steps)+1 {
		t.Errorf("records after cli three = %v, %v; want %d records, last seq %d", recs, err, len(steps)+1, len(steps)+1)
	}
}

// r292: Open must not fail just because another process holds
// the transcript (the old lifetime-flock failure that cost the
// CLI its whole turn record). While an external flock is held
// past the bounded wait (e.g. a pre-fix daemon), append fails
// with the typed timeout and writes nothing; once released,
// the same handle appends normally.
func TestTranscriptOpenWhileExternallyFlocked(t *testing.T) {
	root := t.TempDir()
	id := NewID()
	dir := SessionsDir(root)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, id+".jsonl")
	holder, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Close()
	if err := syscall.Flock(int(holder.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatalf("holder flock: %v", err)
	}

	tr, err := Open(root, id)
	if err != nil {
		t.Fatalf("Open while externally flocked: %v (CLI must not lose its transcript)", err)
	}
	defer tr.Close()

	old := transcriptLockWait
	transcriptLockWait = 150 * time.Millisecond
	defer func() { transcriptLockWait = old }()

	err = tr.AppendMessage(model.Message{Role: "user", Content: "must not land unlocked"})
	if !errors.Is(err, ErrTranscriptLockTimeout) {
		t.Fatalf("AppendMessage under held flock err = %v, want ErrTranscriptLockTimeout", err)
	}
	if st, serr := os.Stat(path); serr != nil || st.Size() != 0 {
		t.Fatalf("file size after refused append = %v, %v; want 0 (nothing written unlocked)", st, serr)
	}

	if err := syscall.Flock(int(holder.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	if err := tr.AppendMessage(model.Message{Role: "user", Content: "lands after release"}); err != nil {
		t.Fatalf("AppendMessage after flock release: %v", err)
	}
	recs, err := tr.Records()
	if err != nil || len(recs) != 1 || recs[0].Seq != 1 {
		t.Fatalf("records = %v, %v; want one record seq 1", recs, err)
	}
}

// r292: a brief flock hold (the other process mid-append) is
// waited out within the bound, not an error.
func TestTranscriptAppendWaitsForBriefLock(t *testing.T) {
	root := t.TempDir()
	id := NewID()
	tr := mustOpen(t, root, id)
	defer tr.Close()
	holder, err := os.OpenFile(tr.Path(), os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Close()
	if err := syscall.Flock(int(holder.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatalf("holder flock: %v", err)
	}
	// Capture the fd before spawning and JOIN the releaser before
	// returning: the kernel flock unlock is not a happens-before
	// edge the race detector can see, so an unjoined releaser
	// reading holder.Fd() raced the deferred holder.Close()
	// (pollerlock855, race-enabled failure at this test).
	holderFD := int(holder.Fd())
	released := make(chan struct{})
	go func() {
		defer close(released)
		time.Sleep(120 * time.Millisecond)
		syscall.Flock(holderFD, syscall.LOCK_UN)
	}()
	start := time.Now()
	if err := tr.AppendMessage(model.Message{Role: "user", Content: "waited"}); err != nil {
		t.Fatalf("AppendMessage with brief external lock: %v", err)
	}
	<-released
	if elapsed := time.Since(start); elapsed < 100*time.Millisecond {
		t.Errorf("append returned in %v; it should have waited for the flock", elapsed)
	}
}

// r292: a torn tail (crashed writer, partial last line with no
// newline) must not merge with the next append from another
// handle: the fragment stays its own corrupt line and the new
// record is intact with the next seq.
func TestTranscriptTornTailThenAppend(t *testing.T) {
	root := t.TempDir()
	id := NewID()
	dir := SessionsDir(root)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, id+".jsonl")
	seed := `{"session_id":"` + id + `","seq":1,"timestamp":"2026-12-17T00:00:00Z","kind":"message","message":{"role":"user","content":"before crash"}}` + "\n" +
		`{"session_id":"` + id + `","seq":2,"kind":"mess`
	if err := os.WriteFile(path, []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}
	tr := mustOpen(t, root, id)
	defer tr.Close()
	if err := tr.AppendMessage(model.Message{Role: "assistant", Content: "after crash"}); err != nil {
		t.Fatalf("AppendMessage after torn tail: %v", err)
	}
	recs, err := tr.Records()
	if err != nil {
		t.Fatalf("Records: %v", err)
	}
	if len(recs) != 2 {
		t.Fatalf("Records = %d (%v), want 2 parseable (seed + new; fragment corrupt, not merged)", len(recs), recs)
	}
	if recs[1].Seq != 2 || recs[1].Message == nil || recs[1].Message.Content != "after crash" {
		t.Errorf("new record = %+v, want seq 2 'after crash'", recs[1])
	}
	if got := tr.CorruptLines(); got != 1 {
		t.Errorf("CorruptLines = %d, want 1 (the torn fragment)", got)
	}
}
