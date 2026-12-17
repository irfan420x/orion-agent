package selfheal

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// statecap7 r255: crash/offset state reads must be bounded and must
// not block on a FIFO (both run on daemon startup paths).

func TestStatecap7CrashStateOverCapIsFresh(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "crash.json")
	// Valid JSON padded past any sane cap with trailing whitespace:
	// unbounded ReadFile parses it, bounded read treats as corrupt.
	content := `{"streak":7,"last_start_unix":100}` + strings.Repeat(" ", 1<<20)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if st := loadCrashState(p); st.Streak != 0 {
		t.Errorf("over-cap crash state streak=%d, want fresh 0", st.Streak)
	}
}

func TestStatecap7CrashStateInnocentExact(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "crash.json")
	if err := os.WriteFile(p, []byte("{\"streak\":3,\"last_start_unix\":100}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if st := loadCrashState(p); st.Streak != 3 || st.LastStart != 100 {
		t.Errorf("innocent crash state=%+v, want streak 3 last 100", st)
	}
	// Symlink to a regular file keeps working (follow variant).
	link := filepath.Join(dir, "link.json")
	if err := os.Symlink(p, link); err != nil {
		t.Fatal(err)
	}
	if st := loadCrashState(link); st.Streak != 3 {
		t.Errorf("symlinked crash state streak=%d, want 3", st.Streak)
	}
}

func TestStatecap7OffsetOverCapRefused(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "telegram-offset")
	// Valid fields, just far past the gateway loader's 256KiB cap.
	content := "12345\n" + strings.Repeat("12346\n", 100000)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := CheckOffsetState(p); err == nil {
		t.Error("over-cap offset state accepted, want corrupt error")
	}
}

func TestStatecap7OffsetInnocentExact(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "telegram-offset")
	if err := os.WriteFile(p, []byte("12345\n12346\n12347\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := CheckOffsetState(p); err != nil {
		t.Errorf("innocent offset rejected: %v", err)
	}
}

func TestStatecap7StateReadsDoNotBlockOnFIFO(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skipf("mkfifo unavailable: %v", err)
	}
	done := make(chan struct{}, 2)
	go func() { _ = loadCrashState(fifo); done <- struct{}{} }()
	go func() { _ = CheckOffsetState(fifo); done <- struct{}{} }()
	for i := 0; i < 2; i++ {
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("state read blocked on FIFO (startup hang)")
		}
	}
}
