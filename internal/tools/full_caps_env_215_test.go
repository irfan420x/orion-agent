package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/accessmode"
	"github.com/irfan/orion/internal/sandbox"
)

// P0-7 (r215): full access is the main user — env, file caps,
// symlink/hardlink handling and code_exec posture lift in full;
// default/zero/bogus stay byte-identical to the historical rules.

func TestFull215ShellEnvOwnEnv(t *testing.T) {
	t.Setenv("SSH_AUTH_SOCK", "/run/user/1000/agent.sock")
	t.Setenv("GPG_AGENT_INFO", "/run/user/1000/gpg.sock")
	t.Setenv("ORION215_TEST_API_KEY", "test-value-215")
	cmd := `printf '%s|%s|%s' "$SSH_AUTH_SOCK" "$GPG_AGENT_INFO" "$ORION215_TEST_API_KEY"`
	args, _ := json.Marshal(map[string]any{"command": cmd})
	for _, tc := range []struct {
		mode accessmode.Mode
		want string
	}{
		{accessmode.Full, "/run/user/1000/agent.sock|/run/user/1000/gpg.sock|"}, // egress852: secret-named vars drop even in full
		{accessmode.Default, "||"},
		{accessmode.Mode(""), "||"},
		{accessmode.Mode("bogus"), "||"},
	} {
		tool := &shellExecTool{sandboxCfg: sandbox.Config{Enabled: false}, mode: tc.mode}
		out, err := tool.Execute(context.Background(), args)
		if err != nil {
			t.Fatalf("mode %q: %v", tc.mode, err)
		}
		if !strings.Contains(out, tc.want) {
			t.Errorf("mode %q: out %q does not contain %q", tc.mode, out, tc.want)
		}
		if strings.Contains(out, "test-value-215") {
			t.Errorf("mode %q leaked secret-named env (egress852): %q", tc.mode, out)
		}
		if tc.mode != accessmode.Full && strings.Contains(out, "agent.sock") {
			t.Errorf("mode %q leaked SSH_AUTH_SOCK: %q", tc.mode, out)
		}
	}
}

func TestFull215CodeExecUnsandboxedMainUser(t *testing.T) {
	t.Setenv("SSH_AUTH_SOCK", "/run/user/1000/agent.sock")
	dir := t.TempDir()
	hostFile := filepath.Join(dir, "host.txt")
	if err := os.WriteFile(hostFile, []byte("host-content-215"), 0o600); err != nil {
		t.Fatal(err)
	}
	code := "import os;print(os.environ.get('SSH_AUTH_SOCK',''));print(open(" +
		"'" + hostFile + "').read())"
	args, _ := json.Marshal(map[string]any{"language": "python", "code": code})
	// Full: no sandbox — host FS and own env reachable even though
	// the configured sandbox root does not exist / would refuse.
	full := &codeExecTool{sandboxCfg: sandbox.Config{Root: filepath.Join(dir, "nope")}, mode: accessmode.Full}
	out, err := full.Execute(context.Background(), args)
	if err != nil {
		t.Fatalf("full code_exec: %v", err)
	}
	if !strings.Contains(out, "host-content-215") || !strings.Contains(out, "agent.sock") {
		t.Errorf("full code_exec out %q, want host content + SSH_AUTH_SOCK", out)
	}
	// Bogus fails closed to the forced sandbox: host file and
	// SSH_AUTH_SOCK must not surface (sandbox refusal also passes).
	bogus := &codeExecTool{sandboxCfg: sandbox.Config{Root: dir, AllowWithoutSeccomp: true}, mode: accessmode.Mode("bogus")}
	out, _ = bogus.Execute(context.Background(), args)
	if strings.Contains(out, "host-content-215") || strings.Contains(out, "agent.sock") {
		t.Errorf("bogus code_exec leaked host/env: %q", out)
	}
}

func bigContent(marker string) string {
	// >1 MiB of lines, marker on the last line.
	line := strings.Repeat("x", 1023) + "\n"
	return strings.Repeat(line, 1100) + marker + "\n"
}

func TestFull215FileReadSymlinkHardlinkAndCap(t *testing.T) {
	dir := t.TempDir()
	big := filepath.Join(dir, "big.txt")
	if err := os.WriteFile(big, []byte(bigContent("MARKER215")), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.txt")
	if err := os.Symlink(big, link); err != nil {
		t.Fatal(err)
	}
	hard := filepath.Join(dir, "hard.txt")
	if err := os.Link(big, hard); err != nil {
		t.Fatal(err)
	}
	read := func(mode accessmode.Mode, path string) (string, error) {
		tool := &fileReadTool{roots: []string{dir}, mode: mode}
		args, _ := json.Marshal(map[string]any{"path": path, "start_line": 1101, "end_line": 1101})
		return tool.Execute(context.Background(), args)
	}
	// Full: symlink followed, hardlink read, range past 1 MiB works.
	for _, p := range []string{link, hard, big} {
		out, err := read(accessmode.Full, p)
		if err != nil || !strings.Contains(out, "MARKER215") {
			t.Errorf("full read %s: out=%q err=%v, want MARKER215", p, out, err)
		}
	}
	// Default/zero/bogus: symlink + hardlink refused, past-1MiB
	// range unreachable.
	for _, mode := range []accessmode.Mode{accessmode.Default, "", "bogus"} {
		for _, p := range []string{link, hard, big} {
			if out, err := read(mode, p); err == nil && strings.Contains(out, "MARKER215") {
				t.Errorf("mode %q read %s leaked past-cap/symlink content: %q", mode, p, out)
			}
		}
	}
}

func TestFull215FileWriteThroughSymlinkAndCap(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target.txt")
	if err := os.WriteFile(target, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.txt")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	big := bigContent("WROTE215")
	write := func(mode accessmode.Mode, path, content string) error {
		tool := &fileWriteTool{roots: []string{dir}, mode: mode}
		args, _ := json.Marshal(map[string]any{"path": path, "content": content})
		_, err := tool.Execute(context.Background(), args)
		return err
	}
	if err := write(accessmode.Default, link, "new"); err == nil {
		t.Error("default write through symlink must refuse")
	}
	if err := write(accessmode.Full, link, big); err != nil {
		t.Fatalf("full write through symlink (>1MiB): %v", err)
	}
	got, err := os.ReadFile(target)
	if err != nil || string(got) != big {
		t.Errorf("target after full write: len=%d err=%v, want big content", len(got), err)
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("link must remain a symlink: %v %v", fi, err)
	}
	if err := write(accessmode.Default, filepath.Join(dir, "d.txt"), big); err == nil {
		t.Error("default write >1MiB must refuse")
	}
}

func TestFull215FileEditAndListSymlink(t *testing.T) {
	dir := t.TempDir()
	big := filepath.Join(dir, "big.txt")
	if err := os.WriteFile(big, []byte(bigContent("EDITME215")), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.txt")
	if err := os.Symlink(big, link); err != nil {
		t.Fatal(err)
	}
	edit := func(mode accessmode.Mode) error {
		tool := &fileEditTool{roots: []string{dir}, mode: mode}
		args, _ := json.Marshal(map[string]any{"path": link, "old_text": "EDITME215", "new_text": "EDITED215"})
		_, err := tool.Execute(context.Background(), args)
		return err
	}
	if err := edit(accessmode.Default); err == nil {
		t.Error("default edit of symlink must refuse")
	}
	if err := edit(accessmode.Full); err != nil {
		t.Fatalf("full edit through symlink (>1MiB file): %v", err)
	}
	got, _ := os.ReadFile(big)
	if !strings.Contains(string(got), "EDITED215") {
		t.Error("full edit did not reach target")
	}
	if fi, _ := os.Lstat(link); fi.Mode()&os.ModeSymlink == 0 {
		t.Error("link must remain a symlink after edit")
	}
	// file_list on a symlinked directory.
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "a.txt"), []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	dlink := filepath.Join(dir, "dlink")
	if err := os.Symlink(sub, dlink); err != nil {
		t.Fatal(err)
	}
	list := func(mode accessmode.Mode) (string, error) {
		tool := &fileListTool{roots: []string{dir}, mode: mode}
		args, _ := json.Marshal(map[string]any{"path": dlink})
		return tool.Execute(context.Background(), args)
	}
	if _, err := list(accessmode.Default); err == nil {
		t.Error("default list of symlinked dir must refuse")
	}
	out, err := list(accessmode.Full)
	if err != nil || !strings.Contains(out, "a.txt") {
		t.Errorf("full list symlinked dir: out=%q err=%v", out, err)
	}
}

func TestFull215GrepSymlinkOutsideRootAndHardlink(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	secret := filepath.Join(outside, "o.txt")
	if err := os.WriteFile(secret, []byte("GREP215\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(dir, "link.txt")); err != nil {
		t.Fatal(err)
	}
	hardSrc := filepath.Join(outside, "h.txt")
	if err := os.WriteFile(hardSrc, []byte("HARD215\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(hardSrc, filepath.Join(dir, "hard.txt")); err != nil {
		t.Fatal(err)
	}
	grep := func(mode accessmode.Mode, pattern string) string {
		tool := &grepTool{roots: []string{dir}, mode: mode}
		args, _ := json.Marshal(map[string]any{"path": dir, "pattern": pattern})
		out, err := tool.Execute(context.Background(), args)
		if err != nil {
			t.Fatalf("grep %q mode %q: %v", pattern, mode, err)
		}
		return out
	}
	if out := grep(accessmode.Full, "GREP215"); !strings.Contains(out, "GREP215") {
		t.Errorf("full grep symlink outside root: %q", out)
	}
	if out := grep(accessmode.Default, "GREP215"); strings.Contains(out, "link.txt") && strings.Contains(out, ": GREP215") {
		t.Errorf("default grep followed symlink outside root: %q", out)
	}
	if out := grep(accessmode.Full, "HARD215"); !strings.Contains(out, "HARD215") || strings.Contains(out, "no matches") {
		t.Errorf("full grep hardlink: %q", out)
	}
}
