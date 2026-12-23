package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// tilde1199 (song1198): the model wrote a fake file to the literal
// path /home/irfan/~/Music/ via file_write — no tilde handling in
// the file tools, so the "~" segment was created as a real
// directory and the write silently landed nowhere useful. Leading
// ~/ must expand to home (before confinement, so sensitive/root
// checks still apply); a literal "~" segment anywhere else must be
// refused with a steer error so the model retries the real path.

func TestTilde1199LeadingExpandsToHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	w := &fileWriteTool{roots: []string{home}}
	out, err := w.Execute(context.Background(), mustJSON(t, map[string]any{
		"path": "~/Music/Akash.txt", "content": "song",
	}))
	if err != nil {
		t.Fatalf("file_write ~/Music/Akash.txt: %v", err)
	}
	want := filepath.Join(home, "Music", "Akash.txt")
	if !strings.Contains(out, want) {
		t.Fatalf("output %q does not name expanded path %q", out, want)
	}
	data, err := os.ReadFile(want)
	if err != nil || string(data) != "song" {
		t.Fatalf("expanded file: data=%q err=%v", data, err)
	}
	if _, err := os.Lstat(filepath.Join(home, "~")); !os.IsNotExist(err) {
		t.Fatalf("literal ~ directory was created under home (err=%v)", err)
	}
}

func TestTilde1199LiteralSegmentRejected(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	w := &fileWriteTool{roots: []string{home}}
	for _, p := range []string{
		filepath.Join(home, "~", "Music", "Akash.txt"), // /home/x/~/Music shape
		"x/~/y.txt",
		"~/a/~/b.txt",
		"~someone/x.txt",
	} {
		_, err := w.Execute(context.Background(), mustJSON(t, map[string]any{
			"path": p, "content": "fake",
		}))
		if err == nil {
			t.Fatalf("file_write %q: expected refusal, got success", p)
		}
		if !strings.Contains(err.Error(), "~") || !strings.Contains(err.Error(), "absolute") {
			t.Fatalf("file_write %q: error %q lacks steer to ~/ or absolute path", p, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(home, "~")); !os.IsNotExist(err) {
		t.Fatalf("literal ~ directory was created under home (err=%v)", err)
	}
}

func TestTilde1199ExpansionDoesNotBypassSensitive(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	w := &fileWriteTool{roots: []string{home}}
	_, err := w.Execute(context.Background(), mustJSON(t, map[string]any{
		"path": "~/.ssh/id_test", "content": "x",
	}))
	if err == nil {
		t.Fatal("file_write ~/.ssh/id_test: expected protected refusal, got success")
	}
	if _, err := os.Lstat(filepath.Join(home, ".ssh", "id_test")); !os.IsNotExist(err) {
		t.Fatalf("sensitive file was created via ~/ expansion (err=%v)", err)
	}
}
