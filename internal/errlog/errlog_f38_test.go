package errlog

// F38 (stability 2026-12-26): a multiline log record reaches Write
// as one buffer whose first line carries the orion prefix and
// whose continuation lines carry none. Write used to classify
// each line independently, so continuation lines without an
// error/warn word were dropped from errors.log (and ones with
// such a word became separate entries under the wrong
// component). The group must be kept together from the
// first-line prefix; the next prefixed line is a separate event.

import (
	"strings"
	"testing"
)

func TestWriteGroupsMultilineRecordFromFirstLinePrefix(t *testing.T) {
	dir := t.TempDir()
	l, err := Open(dir, Options{DedupeWindow: -1})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	record := "orion: 2026/12/27 08:00:00 mcp: server failed to start\n" +
		"  cause: exit status 1 during handshake\n" +
		"  credential in use: sk-f38secretvalue0123456789\n" +
		"  hint: check the server command path\n"
	if _, err := l.Write([]byte(record)); err != nil {
		t.Fatal(err)
	}
	// The next prefixed line is a separate event, not a
	// continuation of the group above.
	if _, err := l.Write([]byte("orion: 2026/12/27 08:00:01 budget: persist failed\n")); err != nil {
		t.Fatal(err)
	}
	entries := readEntries(t, dir)
	if len(entries) != 2 {
		t.Fatalf("entries = %d (%+v), want 2 (one grouped multiline + next event)", len(entries), entries)
	}
	first := entries[0]
	if first.Level != "error" || first.Component != "mcp" {
		t.Fatalf("grouped entry = %+v, want error/mcp", first)
	}
	for _, want := range []string{
		"server failed to start",
		"cause: exit status 1 during handshake",
		"credential in use:",
		"hint: check the server command path",
	} {
		if !strings.Contains(first.Message, want) {
			t.Fatalf("grouped message missing line %q:\n%s", want, first.Message)
		}
	}
	if strings.Contains(first.Message, "sk-f38secretvalue") {
		t.Fatalf("secret in continuation line not redacted:\n%s", first.Message)
	}
	if entries[1].Component != "budget" || !strings.Contains(entries[1].Message, "persist failed") {
		t.Fatalf("next event = %+v, want separate budget entry", entries[1])
	}
	if strings.Contains(entries[1].Message, "hint:") {
		t.Fatalf("next event absorbed the previous group: %+v", entries[1])
	}
}

// The length cap holds for the grouped message as a whole: a
// huge continuation cannot push the stored message past the cap.
func TestWriteMultilineGroupLengthCapHolds(t *testing.T) {
	dir := t.TempDir()
	l, err := Open(dir, Options{DedupeWindow: -1})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	record := "orion: 2026/12/27 08:00:00 mcp: server failed\n" +
		"  detail: " + strings.Repeat("x", 32<<10) + "\n"
	if _, err := l.Write([]byte(record)); err != nil {
		t.Fatal(err)
	}
	entries := readEntries(t, dir)
	if len(entries) != 1 {
		t.Fatalf("entries = %d, want 1 grouped entry", len(entries))
	}
	if len(entries[0].Message) > maxMessageBytes+len("...(truncated)") {
		t.Fatalf("grouped message %d bytes over cap %d", len(entries[0].Message), maxMessageBytes)
	}
	if !strings.Contains(entries[0].Message, "...(truncated)") {
		t.Fatalf("over-cap grouped message not marked truncated: %.80q", entries[0].Message)
	}
}
