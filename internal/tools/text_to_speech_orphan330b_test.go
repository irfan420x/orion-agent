package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// r330b: synthesize() had Setpgid + Cancel(group kill) + WaitDelay,
// but Cancel only fires while the direct child is still running. A
// synthesizer that forks a grandchild and exits first orphaned it:
// stderr-holding after the WaitDelay bound, stderr-detached on a
// clean success. The synthesizer contract is a finished WAV on exit
// — no descendant may legitimately survive (snaporphan r327 residual).

func writeOrphanSynth330b(t *testing.T, dir, spawn string) string {
	t.Helper()
	fixture := filepath.Join(dir, "fixture.wav")
	if err := os.WriteFile(fixture, testWAV(), 0o600); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(dir, "orphan-synth")
	body := "#!/bin/sh\n" +
		"cp \"" + fixture + "\" \"$2\"\n" +
		spawn + "\n" +
		"exit 0\n"
	if err := os.WriteFile(script, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	return script
}

func TestTTSKillsPipeDetachedGrandchild330b(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "grandchild-alive")
	script := writeOrphanSynth330b(t, dir,
		"(sleep 1; touch \""+marker+"\") >/dev/null 2>&1 &")
	tool, out := ttsToolForTest(t, []string{script, "{textfile}", "{output}", "{voice}"})
	start := time.Now()
	res, err := tool.Execute(context.Background(),
		mustJSON(t, map[string]any{"text": "hello"}))
	if err != nil {
		t.Fatalf("Execute detached-grandchild err = %v, want nil", err)
	}
	if !strings.Contains(res, "MEDIA:") || !strings.Contains(res, out) {
		t.Fatalf("result = %q, want saved path + MEDIA line preserved", res)
	}
	if wait := 1800*time.Millisecond - time.Since(start); wait > 0 {
		time.Sleep(wait)
	}
	if _, statErr := os.Stat(marker); statErr == nil {
		t.Fatal("pipe-detached grandchild survived orphaned (marker created)")
	}
}

func TestTTSKillsPipeHoldingGrandchild330b(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "grandchild-alive")
	// Grandchild inherits the stderr pipe and holds it; the direct
	// child exits at once. WaitDelay bounds Run at ~2s and the
	// error semantics stay (synthesis refused), but the grandchild
	// must be dead afterwards, not orphaned.
	script := writeOrphanSynth330b(t, dir,
		"(sleep 3; touch \""+marker+"\") >&2 &")
	tool, _ := ttsToolForTest(t, []string{script, "{textfile}", "{output}", "{voice}"})
	start := time.Now()
	_, err := tool.Execute(context.Background(),
		mustJSON(t, map[string]any{"text": "hello"}))
	elapsed := time.Since(start)
	if err == nil {
		t.Fatalf("pipe-holding grandchild returned nil error after %v, want ErrWaitDelay refusal", elapsed)
	}
	if elapsed > 2800*time.Millisecond {
		t.Fatalf("Execute blocked %v (want ~2s WaitDelay bound), err=%v", elapsed, err)
	}
	if wait := 4*time.Second - time.Since(start); wait > 0 {
		time.Sleep(wait)
	}
	if _, statErr := os.Stat(marker); statErr == nil {
		t.Fatalf("pipe-holding grandchild survived orphaned (marker created), err=%v", err)
	}
}

func TestTTSNormalSynthPreserved330b(t *testing.T) {
	dir := t.TempDir()
	script := writeFakeSynth(t, dir)
	tool, out := ttsToolForTest(t, []string{script, "{textfile}", "{output}", "{voice}"})
	res, err := tool.Execute(context.Background(),
		mustJSON(t, map[string]any{"text": "hello"}))
	if err != nil {
		t.Fatalf("Execute normal err = %v, want nil", err)
	}
	if !strings.Contains(res, "MEDIA:") || !strings.Contains(res, out) {
		t.Fatalf("result = %q, want saved path + MEDIA line", res)
	}
	entries, err := os.ReadDir(out)
	if err != nil || len(entries) != 1 {
		t.Fatalf("output dir entries = %v (err %v), want exactly 1 file", entries, err)
	}
}
