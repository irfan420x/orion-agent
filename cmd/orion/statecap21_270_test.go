package main

import (
	"strings"
	"testing"
)

// statecap21 r270: stdin api-key read is bounded; over-cap input
// is refused, under-cap trim semantics unchanged.
func TestStatecap21ReadAPIKeyStdinBounded(t *testing.T) {
	got, err := readAPIKeyStdin(strings.NewReader("  abc\n"))
	if err != nil || got != "abc" {
		t.Fatalf("under-cap: got %q err %v", got, err)
	}
	if _, err := readAPIKeyStdin(strings.NewReader(strings.Repeat("x", maxAPIKeyStdinBytes))); err != nil {
		t.Fatalf("at-cap: %v", err)
	}
	if _, err := readAPIKeyStdin(strings.NewReader(strings.Repeat("x", maxAPIKeyStdinBytes+1))); err == nil {
		t.Fatal("over-cap stdin key: want error, got nil")
	}
}
