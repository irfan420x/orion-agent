package core

// r1205 download1205: song1204 step1 routed correctly but
// yt-dlp failed (YouTube bot-check, no JS runtime) and the
// model fabricated a 24B placeholder via file_write instead
// of retrying. Prompt must carry the generic recovery
// guidance (capability text only, no language intents).

import (
	"strings"
	"testing"
)

func TestSystemPromptDownloadRecovery1205(t *testing.T) {
	for _, want := range []string{
		"$HOME/Music",        // absolute path, never quoted "~"
		"--js-runtimes node", // bot-check / JS-runtime retry
		"retry once",         // one alternate-form retry
		"placeholder",        // never fabricate the file
		"100KB",              // size floor proves a real download
	} {
		if !strings.Contains(systemPrompt, want) {
			t.Errorf("systemPrompt missing download-recovery term %q", want)
		}
	}
}
