package main

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/irfan/orion/internal/messaging"
)

// statecap10 r258: neutralizeRestoredAllowAll was plain unbounded
// os.ReadFile — a FIFO allow-all-until in a restored snapshot hung
// the restore instead of the documented fail-closed leave-alone
// (the gateway reader twin was capped in statecap-240).

func statecap10Neutralize(t *testing.T, dir string) (bool, error) {
	t.Helper()
	type res struct {
		closed bool
		err    error
	}
	done := make(chan res, 1)
	go func() {
		closed, err := neutralizeRestoredAllowAll(dir)
		done <- res{closed, err}
	}()
	select {
	case r := <-done:
		return r.closed, r.err
	case <-time.After(5 * time.Second):
		t.Fatal("neutralizeRestoredAllowAll blocked >5s")
		return false, nil
	}
}

func TestStatecap10AllowAllFIFOLeftAloneNoBlock(t *testing.T) {
	dir := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(dir, messaging.AllowAllStateFileName), 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	closed, err := statecap10Neutralize(t, dir)
	if closed || err != nil {
		t.Fatalf("FIFO: closed=%v err=%v, want leave-alone", closed, err)
	}
}

func TestStatecap10AllowAllSymlinkAndOversizeLeftAlone(t *testing.T) {
	future := time.Now().Add(time.Hour).Format(time.RFC3339Nano) + "\n"
	target := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.WriteFile(target, []byte(future), 0o600); err != nil {
		t.Fatal(err)
	}
	linkDir := t.TempDir()
	if err := os.Symlink(target, filepath.Join(linkDir, messaging.AllowAllStateFileName)); err != nil {
		t.Fatal(err)
	}
	closed, err := statecap10Neutralize(t, linkDir)
	if closed || err != nil {
		t.Fatalf("symlink: closed=%v err=%v, want leave-alone", closed, err)
	}
	if got, _ := os.ReadFile(target); string(got) != future {
		t.Fatalf("symlink target rewritten: %q", got)
	}

	bigDir := t.TempDir()
	p := filepath.Join(bigDir, messaging.AllowAllStateFileName)
	if err := os.WriteFile(p, []byte(future+strings.Repeat(" ", 8192)), 0o600); err != nil {
		t.Fatal(err)
	}
	closed, err = statecap10Neutralize(t, bigDir)
	if closed || err != nil {
		t.Fatalf("oversize: closed=%v err=%v, want leave-alone", closed, err)
	}
}

func TestStatecap10AllowAllInnocentExact(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, messaging.AllowAllStateFileName)
	future := time.Now().Add(time.Hour).Format(time.RFC3339Nano) + "\n"
	if err := os.WriteFile(p, []byte(future), 0o600); err != nil {
		t.Fatal(err)
	}
	closed, err := statecap10Neutralize(t, dir)
	if !closed || err != nil {
		t.Fatalf("future: closed=%v err=%v, want closed", closed, err)
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	deadline, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(string(raw)))
	if err != nil || deadline.After(time.Now()) {
		t.Fatalf("rewritten deadline %q err=%v, want past", raw, err)
	}
	// Missing and past stay leave-alone.
	closed, err = statecap10Neutralize(t, t.TempDir())
	if closed || err != nil {
		t.Fatalf("missing: closed=%v err=%v", closed, err)
	}
}
