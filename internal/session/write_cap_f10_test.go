package session

// F10 (stability FIX-PLAN): the transcript write cap matches the
// 16MiB encoded-line read cap. Boundary -1/= /+1 on the encoded
// JSON line: accepted records are readable, a rejected append
// changes no count and consumes no seq.

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func f10Record(t *testing.T, tr *Transcript, seq, target int) Record {
	t.Helper()
	r := Record{
		SessionID: tr.ID(),
		Seq:       seq,
		Timestamp: time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC),
		Kind:      KindSummary,
		Text:      "x",
	}
	base, err := json.Marshal(r)
	if err != nil {
		t.Fatalf("marshal base: %v", err)
	}
	r.Text = strings.Repeat("a", target-(len(base)-1))
	data, err := json.Marshal(r)
	if err != nil || len(data) != target {
		t.Fatalf("fixture = %d bytes (err %v), want %d", len(data), err, target)
	}
	// appendLocked assigns seq/session itself; zero them so the
	// record it encodes is byte-identical to the fixture.
	r.Seq = 0
	r.SessionID = ""
	return r
}

func TestF10TranscriptWriteCapBoundary(t *testing.T) {
	for _, delta := range []int{-1, 0, 1} {
		t.Run(fmt.Sprintf("delta%+d", delta), func(t *testing.T) {
			tr := mustOpen(t, t.TempDir(), NewID())
			defer func() { _ = tr.Close() }()
			err := tr.appendLocked(f10Record(t, tr, 1, maxTranscriptLineBytes+delta))
			if delta > 0 {
				if err == nil {
					t.Fatal("transcript line one byte over the read cap accepted")
				}
				if got := tr.Count(); got != 0 {
					t.Fatalf("Count after rejection = %d, want unchanged at 0", got)
				}
				recs, rerr := tr.Records()
				if rerr != nil || len(recs) != 0 {
					t.Fatalf("Records after rejection = %d, %v; want none", len(recs), rerr)
				}
				return
			}
			if err != nil {
				t.Fatalf("append at cap%+d: %v", delta, err)
			}
			if got := tr.Count(); got != 1 {
				t.Fatalf("Count = %d, want 1", got)
			}
			recs, rerr := tr.Records()
			if rerr != nil || len(recs) != 1 || len(recs[0].Text) == 0 {
				t.Fatalf("accepted transcript record not readable: %d records, %v", len(recs), rerr)
			}
			if got := tr.CorruptLines(); got != 0 {
				t.Fatalf("CorruptLines = %d, want 0 (accepted line must not read as overlong)", got)
			}
		})
	}
}

func TestF10TranscriptRejectedAppendKeepsCountAndSeq(t *testing.T) {
	tr := mustOpen(t, t.TempDir(), NewID())
	defer func() { _ = tr.Close() }()
	if err := tr.AppendSummary("first"); err != nil {
		t.Fatalf("AppendSummary first: %v", err)
	}
	if err := tr.appendLocked(f10Record(t, tr, 2, maxTranscriptLineBytes+1)); err == nil {
		t.Fatal("oversize transcript append accepted")
	}
	if got := tr.Count(); got != 1 {
		t.Fatalf("Count after rejection = %d, want unchanged at 1", got)
	}
	if err := tr.AppendSummary("second"); err != nil {
		t.Fatalf("AppendSummary second: %v", err)
	}
	recs, err := tr.Records()
	if err != nil || len(recs) != 2 {
		t.Fatalf("Records = %d, %v; want 2", len(recs), err)
	}
	if recs[1].Seq != 2 {
		t.Fatalf("second record seq = %d, want 2 (rejection consumed no seq)", recs[1].Seq)
	}
}
