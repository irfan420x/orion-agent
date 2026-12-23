package core

// r1203 routing1203: system prompt must name the generic
// download route (capability guidance, provider maps any
// language — no hardcoded Bengali/Banglish intent). song1202:
// prompt said only "save in ~/Downloads", model web-searched
// instead of running yt-dlp via core shell_exec.

import (
	"strings"
	"testing"
)

func TestSystemPromptNamesDownloadRoute1203(t *testing.T) {
	for _, want := range []string{"yt-dlp", "shell_exec", "~/Music"} {
		if !strings.Contains(systemPrompt, want) {
			t.Errorf("systemPrompt missing download-route term %q", want)
		}
	}
}
