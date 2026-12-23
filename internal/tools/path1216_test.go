package tools

// path1216 (round 1216, fresh-download FAIL on main d7de5322):
// yt-dlp lives only at ~/.local/bin/yt-dlp, the daemon PATH
// lacks ~/.local/bin, and shell_exec passed that PATH verbatim
// (scrubEnvMode), so bare `yt-dlp` exited 127 four times; each
// nonzero exit returned (text, nil) and counted as a success,
// so the repeat1182 guard stubbed it as a verified success.
// Seams: shellExecTool.Execute / ExecuteResult (public tool
// interface) and the pure PATH helper.

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPath1216EnsureLocalBin(t *testing.T) {
	home := "/home/owner"
	local := "/home/owner/.local/bin"
	cases := []struct {
		name string
		env  []string
		home string
		want string // want PATH value; "" means no PATH entry
	}{
		{"prepends when absent", []string{"HOME=" + home, "PATH=/usr/bin:/bin"}, home, local + ":/usr/bin:/bin"},
		{"keeps position when present", []string{"PATH=/usr/bin:" + local + ":/bin"}, home, "/usr/bin:" + local + ":/bin"},
		{"dedupes repeats", []string{"PATH=" + local + ":/usr/bin:" + local}, home, local + ":/usr/bin"},
		{"absent PATH gets local plus system dirs", []string{"HOME=" + home}, home, local + ":/usr/local/bin:/usr/bin:/bin"},
		{"empty PATH gets local plus system dirs", []string{"PATH="}, home, local + ":/usr/local/bin:/usr/bin:/bin"},
		{"no home leaves PATH alone", []string{"PATH=/usr/bin:/bin"}, "", "/usr/bin:/bin"},
		{"relative home leaves PATH alone", []string{"PATH=/usr/bin:/bin"}, "relative/home", "/usr/bin:/bin"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := ensureLocalBinPath1216(tc.env, tc.home)
			got, n := "", 0
			for _, kv := range out {
				if strings.HasPrefix(kv, "PATH=") {
					got = strings.TrimPrefix(kv, "PATH=")
					n++
				}
			}
			if n != 1 || got != tc.want {
				t.Fatalf("PATH entries=%d value=%q, want exactly %q (env %q)", n, got, tc.want, out)
			}
		})
	}
	// Non-PATH entries survive byte-identical and in order.
	out := ensureLocalBinPath1216([]string{"A=1", "PATH=/usr/bin", "B=two words"}, home)
	if len(out) != 3 || out[0] != "A=1" || out[2] != "B=two words" {
		t.Fatalf("non-PATH entries changed: %q", out)
	}
}

// The live failure shape: daemon PATH without ~/.local/bin, a
// user-installed binary only in ~/.local/bin. Bare name must run.
func TestPath1216ShellFindsLocalBinTool(t *testing.T) {
	home := t.TempDir()
	bin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\necho yt-dlp-fake-2026.12.12\n"
	if err := os.WriteFile(filepath.Join(bin, "yt-dlp"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("PATH", "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin")
	tool := &shellExecTool{}
	out, err := tool.Execute(context.Background(), mustJSON(t, map[string]any{"command": "yt-dlp --version"}))
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !strings.Contains(out, "exit_code: 0") || !strings.Contains(out, "yt-dlp-fake-2026.12.12") {
		t.Fatalf("bare yt-dlp not found via ~/.local/bin: %q", out)
	}
}

// Nonzero exit is a typed in-band failure (payload unchanged),
// so the agent loop counts it as failure — never as an
// identical-success repeat / conclude stub.
func TestPath1216NonzeroExitIsFailedResult(t *testing.T) {
	tool := &shellExecTool{}
	res, err := tool.ExecuteResult(context.Background(), mustJSON(t, map[string]any{"command": "echo nope; exit 7"}))
	if err != nil {
		t.Fatalf("ExecuteResult: %v", err)
	}
	if !res.Failed {
		t.Fatalf("exit 7 result Failed=false, want true (text %q)", res.Text)
	}
	if !strings.Contains(res.Text, "exit_code: 7") || !strings.Contains(res.Text, "nope") {
		t.Fatalf("payload changed: %q", res.Text)
	}
	res, err = tool.ExecuteResult(context.Background(), mustJSON(t, map[string]any{"command": "echo ok"}))
	if err != nil {
		t.Fatalf("ExecuteResult ok: %v", err)
	}
	if res.Failed || !strings.Contains(res.Text, "exit_code: 0") {
		t.Fatalf("exit 0 result Failed=%v text=%q, want success", res.Failed, res.Text)
	}
	// Execute stays the text-only view of the same result.
	out, err := tool.Execute(context.Background(), mustJSON(t, map[string]any{"command": "exit 7"}))
	if err != nil || !strings.Contains(out, "exit_code: 7") {
		t.Fatalf("Execute text view: out=%q err=%v", out, err)
	}
}
