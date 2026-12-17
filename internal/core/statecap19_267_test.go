package core

// statecap19 r267: drift grepTree bounded reads. A FIFO in the
// scanned tree (Lstat size 0, passes the 1MiB pre-check) or a
// symlink to an over-cap/FIFO target must be skipped, not block
// the turn or load the whole target. Valid/symlink-to-regular
// semantics pinned.

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func sc19CoreNoHang(t *testing.T, what string, fn func()) {
	t.Helper()
	done := make(chan struct{}, 1)
	go func() { fn(); done <- struct{}{} }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("%s blocked >5s", what)
	}
}

func TestStatecap19DriftFIFOSkipped(t *testing.T) {
	root := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(root, "a_fifo"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "z.go"),
		[]byte("package z\nfunc WantedSymbol19() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var got map[codeReference]bool
	sc19CoreNoHang(t, "grepTree FIFO", func() {
		got = grepTree(root, []codeReference{{Kind: refSymbol, Text: "WantedSymbol19"}})
	})
	if !got[codeReference{Kind: refSymbol, Text: "WantedSymbol19"}] {
		t.Fatal("symbol in regular file after FIFO must still be found")
	}
}

func TestStatecap19DriftSymlinkOverCapSkipped(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "big.go")
	big := "WantedSymbol19\n" + strings.Repeat("x", maxDriftFileBytes)
	if err := os.WriteFile(outside, []byte(big), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "link.go")); err != nil {
		t.Fatal(err)
	}
	got := grepTree(root, []codeReference{{Kind: refSymbol, Text: "WantedSymbol19"}})
	if got[codeReference{Kind: refSymbol, Text: "WantedSymbol19"}] {
		t.Fatal("over-cap symlink target must be refused, not loaded")
	}
}

func TestStatecap19DriftValidAndSymlinkRegularPinned(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "real.go")
	if err := os.WriteFile(outside, []byte("func WantedSymbol19() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "link.go")); err != nil {
		t.Fatal(err)
	}
	got := grepTree(root, []codeReference{
		{Kind: refSymbol, Text: "WantedSymbol19"},
		{Kind: refSymbol, Text: "AbsentSymbol19"},
	})
	if !got[codeReference{Kind: refSymbol, Text: "WantedSymbol19"}] {
		t.Fatal("symlink-to-regular within cap must still be followed")
	}
	if got[codeReference{Kind: refSymbol, Text: "AbsentSymbol19"}] {
		t.Fatal("absent symbol must not be found")
	}
}
