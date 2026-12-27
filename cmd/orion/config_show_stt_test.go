package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// `orion config show` prints the speech_to_text toggle state
// with model/language (owner order 2026-12-11: Groq Whisper
// voice input, explicit toggle) — and never the API key.
func TestConfigShowPrintsSTTState(t *testing.T) {
	writeConfig := func(t *testing.T, sttFields string) {
		t.Helper()
		home := scratchHome(t)
		dataDir := filepath.Join(home, ".orion")
		if err := os.MkdirAll(dataDir, 0o700); err != nil {
			t.Fatal(err)
		}
		cfgJSON := `{
  "default_provider": "ollama",
  "providers": {
    "ollama": {"name": "ollama", "api_key": "", "base_url": "http://127.0.0.1:11434/v1", "model": "test-model"}
  },
  ` + sttFields + `
  "telegram_token": "",
  "data_dir": "` + dataDir + `",
  "max_steps": 20,
  "timeout_seconds": 120,
  "sandbox": {"enabled": false}
}`
		if err := os.WriteFile(filepath.Join(dataDir, "config.json"), []byte(cfgJSON), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("absent is disabled", func(t *testing.T) {
		writeConfig(t, ``)
		out, _, err := captureOutput(func() error { return cmdConfig([]string{"show"}) })
		if err != nil {
			t.Fatalf("config show: %v", err)
		}
		if !strings.Contains(out, "speech_to_text: disabled (not configured)") {
			t.Errorf("config show does not mark absent speech_to_text disabled, output:\n%s", out)
		}
	})

	t.Run("enabled shows model and language, never the key", func(t *testing.T) {
		writeConfig(t, `"speech_to_text": {"enabled": true, "api_key": "test-secret-key-999"},`)
		out, _, err := captureOutput(func() error { return cmdConfig([]string{"show"}) })
		if err != nil {
			t.Fatalf("config show: %v", err)
		}
		want := "speech_to_text: enabled model=whisper-large-v3 language=bn api_key=****"
		if !strings.Contains(out, want) {
			t.Errorf("config show missing %q, output:\n%s", want, out)
		}
		if strings.Contains(out, "test-secret-key-999") {
			t.Errorf("config show leaked the speech_to_text api_key:\n%s", out)
		}
	})

	t.Run("explicit en language is shown", func(t *testing.T) {
		writeConfig(t, `"speech_to_text": {"enabled": true, "api_key": "test-secret-key-999", "language": "en"},`)
		out, _, err := captureOutput(func() error { return cmdConfig([]string{"show"}) })
		if err != nil {
			t.Fatalf("config show: %v", err)
		}
		want := "speech_to_text: enabled model=whisper-large-v3 language=en api_key=****"
		if !strings.Contains(out, want) {
			t.Errorf("config show missing %q, output:\n%s", want, out)
		}
	})

	t.Run("explicit off keeps settings visible", func(t *testing.T) {
		writeConfig(t, `"speech_to_text": {"enabled": false, "api_key": "test-secret-key-999", "language": "auto"},`)
		out, _, err := captureOutput(func() error { return cmdConfig([]string{"show"}) })
		if err != nil {
			t.Fatalf("config show: %v", err)
		}
		want := "speech_to_text: disabled model=whisper-large-v3 language=auto api_key=****"
		if !strings.Contains(out, want) {
			t.Errorf("config show missing %q, output:\n%s", want, out)
		}
		if strings.Contains(out, "test-secret-key-999") {
			t.Errorf("config show leaked the speech_to_text api_key:\n%s", out)
		}
	})
}
