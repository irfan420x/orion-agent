package hooks

import (
	"path/filepath"
	"strings"
	"testing"
)

// hookffpath1231: a hook child must find user-installed tools in
// ~/.local/bin under a daemon PATH without it (path1216 shape,
// as shell_exec/code_exec/TTS/MCP/browser already do). The hook
// itself runs by path, but bare names it invokes (yt-dlp shape)
// exited 127. Scrub still runs first: no secret resurrection.
func TestHookPath1231LocalBin(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", "/usr/bin:/bin")
	t.Setenv("HOOK1231_SECRET_API_KEY", "should-never-appear")

	env := hookEnv(EventPreToolUse, "shell_exec")
	local := filepath.Join(home, ".local", "bin")
	pathVal := ""
	for _, kv := range env {
		if strings.Contains(kv, "should-never-appear") {
			t.Fatalf("hook env leaked secret: %q", kv)
		}
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			if pathVal != "" {
				t.Fatalf("duplicate PATH entries in hook env: %q", env)
			}
			pathVal = v
		}
	}
	dirs := filepath.SplitList(pathVal)
	if len(dirs) == 0 || dirs[0] != local {
		t.Fatalf("hook PATH = %q, want %q first", pathVal, local)
	}
	joined := strings.Join(env, "\n")
	if !strings.Contains(joined, "ORION_HOOK_EVENT=PreToolUse") ||
		!strings.Contains(joined, "ORION_TOOL_NAME=shell_exec") {
		t.Fatalf("hook env missing Orion-set variables:\n%s", joined)
	}
}
