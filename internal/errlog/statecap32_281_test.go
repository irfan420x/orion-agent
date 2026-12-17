package errlog

// statecap32 r281: openLocked chmodded the opened fd to 0600
// BEFORE the regular-file check. A FIFO at errors.log with a
// reader held opens O_WRONLY|O_NONBLOCK fine, so the plant was
// chmodded and only then refused. Refusal must leave the plant's
// mode untouched; a loose regular log is still tightened.

import (
	"os"
	"syscall"
	"testing"
)

func TestStatecap32ErrlogFIFOWithReaderNotChmodded(t *testing.T) {
	dir := t.TempDir()
	if err := syscall.Mkfifo(Path(dir), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(Path(dir), 0o644); err != nil { // defeat umask
		t.Fatal(err)
	}
	// Hold a reader so the O_WRONLY|O_NONBLOCK open succeeds.
	r, err := os.OpenFile(Path(dir), os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if _, err := Open(dir, Options{}); err == nil {
		t.Fatal("Open on FIFO errors.log = nil, want refusal")
	}
	fi, err := os.Stat(Path(dir))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o644 {
		t.Fatalf("FIFO mode = %o, want 644 untouched", fi.Mode().Perm())
	}
}

func TestStatecap32ErrlogLooseRegularStillTightened(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(Path(dir), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	l, err := Open(dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	fi, err := os.Stat(Path(dir))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("regular log mode = %o, want 600 tightened", fi.Mode().Perm())
	}
}
