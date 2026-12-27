package core

// F09 (stability FIX-PLAN): a memory-store failure during
// compaction is handled separately from the transcript result.
// The transcript summary still lands, and a rejected memory
// append never suppresses the transcript record of a turn.

import (
	"context"
	"errors"
	"testing"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/tools"
)

// summaryFactFailStore fails only the conversation-summary fact
// write (as an F09 oversize rejection of memory.json would).
type summaryFactFailStore struct {
	*fakeStore
}

func (s *summaryFactFailStore) AddFact(key, value string) error {
	if key == "conversation-summary" {
		return errors.New("memory: encoded state over byte cap; refusing to write")
	}
	return s.fakeStore.AddFact(key, value)
}

func TestF09CompactMemoryFactFailureStillRecordsTranscript(t *testing.T) {
	cfg := testConfig(5)
	cfg.MaxHistoryTokens = 1024
	base := newFakeStore()
	seedHistory(t, base, 30, 50)
	store := &summaryFactFailStore{fakeStore: base}
	agent := newTestAgent(t, cfg, &fakeProvider{}, tools.NewRegistry(), store)
	sink := &fakeTranscriptSink{}
	agent.SetTranscript(sink)
	agent.SetCompactionSummariser(func(_ context.Context, old []model.Message) (string, error) {
		return "The user's favourite number is 17.", nil
	})
	if _, err := agent.Run(context.Background(), "hello"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if _, sums := sink.counts(); sums != 1 {
		t.Fatalf("transcript summaries = %d, want 1: memory failure must not suppress the transcript record", sums)
	}
	// The summary is durable in the transcript, so the
	// summarised prefix is still dropped and history relieved.
	if got := len(base.allMessages()); got >= 30 {
		t.Fatalf("history = %d, want the summarised prefix dropped despite the fact failure", got)
	}
	if st := agent.CompactionStatus(); st.Compactions != 1 {
		t.Fatalf("CompactionStatus = %+v, want 1 compaction", st)
	}
}

// addMessageFailStore rejects every history append (as an F09
// oversize rejection would).
type addMessageFailStore struct {
	*fakeStore
}

func (s *addMessageFailStore) AddMessage(msg model.Message) error {
	return errors.New("memory: encoded state over byte cap; refusing to write")
}

func TestF09RecordMessageMemoryFailureStillRecordsTranscript(t *testing.T) {
	cfg := testConfig(5)
	store := &addMessageFailStore{fakeStore: newFakeStore()}
	agent := newTestAgent(t, cfg, &fakeProvider{}, tools.NewRegistry(), store)
	sink := &fakeTranscriptSink{}
	agent.SetTranscript(sink)
	if _, err := agent.Run(context.Background(), "hello"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	msgs, _ := sink.counts()
	if msgs == 0 {
		t.Fatal("transcript recorded no messages: a memory append failure suppressed the transcript record")
	}
}
