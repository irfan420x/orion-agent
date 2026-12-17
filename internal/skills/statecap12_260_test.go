package skills

// statecap12 r260: stats file load must be bounded (cap 2MiB,
// regular-file only, FIFO must not block); missing -> empty,
// corrupt/over-cap -> error, file untouched.

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestStatecap12StatsOverCapRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stats.json")
	big := `{"version":1,"skills":{},"pad":"` + strings.Repeat("a", 2<<20) + `"}`
	if err := os.WriteFile(path, []byte(big), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenStatsStore(path); err == nil {
		t.Fatal("over-cap stats loaded without error")
	}
	after, err := os.ReadFile(path)
	if err != nil || string(after) != big {
		t.Fatalf("file changed: err=%v identical=%v", err, string(after) == big)
	}
}

func TestStatecap12StatsFIFODoesNotBlock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stats.json")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := OpenStatsStore(path); done <- err }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("FIFO stats loaded without error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("OpenStatsStore blocked on FIFO")
	}
}

func TestStatecap12StatsMissingAndValidUnchanged(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stats.json")
	if _, err := OpenStatsStore(path); err != nil {
		t.Fatalf("missing: %v", err)
	}
	valid := `{"version":1,"skills":{"demo":{"name":"demo","listed":2,"invoked":1,"invoke_turns":1}}}`
	if err := os.WriteFile(path, []byte(valid), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := OpenStatsStore(path)
	if err != nil {
		t.Fatalf("valid: %v", err)
	}
	if got, ok := s.Snapshot()["demo"]; !ok || got.Listed != 2 || got.Invoked != 1 {
		t.Fatalf("valid snapshot: %+v", got)
	}
}
