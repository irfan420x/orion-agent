package room

// statecap34 r283: room transcript had a per-line scanner cap
// but no total cap — a planted/hand-grown <id>.jsonl loaded
// unbounded into memory on every Get. Total cap 64MiB,
// refuse-not-repair; Save refuses the same cap so it can never
// create a transcript Get would refuse.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStatecap34RoomTranscriptOverCapRefused(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "rooms"))
	if err := store.Create(testRoom()); err != nil {
		t.Fatal(err)
	}
	line := `{"seq":1,"time":"2026-12-17T00:00:00Z","kind":"say","agent":"lead","content":"` +
		strings.Repeat("x", 1024) + `"}` + "\n"
	reps := (64<<20)/len(line) + 2
	if err := os.WriteFile(store.logPath("plan"), []byte(strings.Repeat(line, reps)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.Get("plan"); err == nil {
		t.Fatal("over-cap room transcript loaded without error")
	} else if !strings.Contains(err.Error(), "cap") {
		t.Fatalf("over-cap refusal should name the cap, got: %v", err)
	}
}

func TestStatecap34RoomTranscriptInnocentPreserved(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "rooms"))
	if err := store.Create(testRoom()); err != nil {
		t.Fatal(err)
	}
	r, _, err := store.Get("plan")
	if err != nil {
		t.Fatal(err)
	}
	msgs := []Message{
		{Seq: 1, Kind: KindUser, Agent: "owner", Content: "hello room"},
		{Seq: 2, Kind: KindAnswer, Agent: "lead", Content: strings.Repeat("y", 4096), TotalTokens: 7},
	}
	if err := store.Save(r, msgs); err != nil {
		t.Fatal(err)
	}
	_, got, err := store.Get("plan")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Content != "hello room" || got[1].Content != msgs[1].Content || got[1].TotalTokens != 7 {
		t.Fatalf("innocent transcript changed: %+v", got)
	}
}

func TestStatecap34RoomSaveOverCapRefusedPriorIntact(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "rooms"))
	if err := store.Create(testRoom()); err != nil {
		t.Fatal(err)
	}
	r, _, err := store.Get("plan")
	if err != nil {
		t.Fatal(err)
	}
	prior := []Message{{Seq: 1, Kind: KindUser, Agent: "owner", Content: "prior"}}
	if err := store.Save(r, prior); err != nil {
		t.Fatal(err)
	}
	big := make([]Message, 0, 1100)
	for i := 0; i < 1100; i++ {
		big = append(big, Message{Seq: i + 1, Kind: KindAnswer, Agent: "lead", Content: strings.Repeat("z", 64<<10)})
	}
	if err := store.Save(r, big); err == nil {
		t.Fatal("over-cap Save succeeded; Get would refuse what Save wrote")
	}
	_, got, err := store.Get("plan")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Content != "prior" {
		t.Fatalf("prior transcript not intact after refused Save: %+v", got)
	}
}
