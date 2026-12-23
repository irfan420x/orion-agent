package tools

// ttspath1227 (round 1227 Lane B): the TTS synthesizer was the
// last scrubEnv exec site without the path1216 ~/.local/bin PATH
// guarantee — shell_exec (1216) and code_exec (1218) got it, but
// synthesize resolved argv[0] with exec.LookPath on the DAEMON
// PATH and passed scrubEnv() verbatim. A user-installed
// synthesizer (or ffmpeg) in ~/.local/bin was "not found" under
// a daemon PATH without ~/.local/bin, the exact 1216 failure
// shape. Public seam: Execute with a bare-name command whose
// binary exists only in $HOME/.local/bin.

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTTSPath1227LocalBinSynthesizerFound(t *testing.T) {
	home := t.TempDir()
	localBin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(localBin, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFakeSynth(t, localBin) // creates localBin/fake-synth
	// Daemon-shaped env: HOME set, PATH without ~/.local/bin.
	t.Setenv("HOME", home)
	t.Setenv("PATH", "/usr/bin:/bin")

	tool, out := ttsToolForTest(t, []string{"fake-synth", "{textfile}", "{output}", "{voice}"})
	res, err := tool.Execute(context.Background(), json.RawMessage(`{"text":"hello"}`))
	if err != nil {
		t.Fatalf("Execute with synthesizer only in ~/.local/bin: %v", err)
	}
	if !strings.Contains(res, "MEDIA:") || !strings.Contains(res, out) {
		t.Fatalf("result = %q, want saved path + MEDIA line", res)
	}
	entries, err := os.ReadDir(out)
	if err != nil || len(entries) != 1 {
		t.Fatalf("output dir entries = %v (err %v), want exactly 1 file", entries, err)
	}
}
