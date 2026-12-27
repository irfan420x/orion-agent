package config

// Speech-to-text config (owner order 2026-12-11): Groq Whisper
// voice-input transcription behind an explicit enabled toggle,
// mirroring text_to_speech. Absent block = OFF in code (the live
// config ships "enabled": true at deploy — the owner's default
// ON is a deploy choice, ledgered, not a code surprise for every
// other install). Absent enabled field = OFF.

import (
	"strings"
	"testing"
)

func TestSpeechToTextOffByDefault(t *testing.T) {
	cfg, err := loadTTSConfig(t, `{"default_provider":"ollama","data_dir":"__DIR__"}`)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.SpeechToText != nil {
		t.Fatalf("SpeechToText = %+v, want nil (off) when absent", cfg.SpeechToText)
	}
	s := cfg.SpeechToTextSettings()
	if s.Configured || s.Enabled {
		t.Fatalf("settings = %+v, want unconfigured + disabled with no speech_to_text config", s)
	}
}

func TestSpeechToTextEmptySectionIsOffWithDefaults(t *testing.T) {
	cfg, err := loadTTSConfig(t, `{"default_provider":"ollama","data_dir":"__DIR__","speech_to_text":{}}`)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	s := cfg.SpeechToTextSettings()
	if !s.Configured || s.Enabled {
		t.Fatalf("settings = %+v, want configured but disabled for {}", s)
	}
	if s.Model != "whisper-large-v3" {
		t.Errorf("model = %q, want whisper-large-v3 default (owner-chosen; turbo is weak on noisy Bengali)", s.Model)
	}
	if s.BaseURL != "https://api.groq.com/openai/v1" {
		t.Errorf("base_url = %q, want Groq default", s.BaseURL)
	}
	// Language defaults to bn: the 2026-12-11 smoke proof showed
	// Whisper auto-detect misread Bengali as Hindi (Devanagari
	// transcript); bn produced Bengali script.
	if s.Language != "bn" {
		t.Errorf("language = %q, want bn default", s.Language)
	}
}

func TestSpeechToTextEnabledExplicit(t *testing.T) {
	cfg, err := loadTTSConfig(t, `{"default_provider":"ollama","data_dir":"__DIR__","speech_to_text":{"enabled":true,"api_key":"test-key-123","language":"auto"}}`)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	s := cfg.SpeechToTextSettings()
	if !s.Enabled || s.APIKey != "test-key-123" || s.Language != "auto" || s.Model != "whisper-large-v3" {
		t.Fatalf("settings = %+v, want enabled with key, auto language, default model", s)
	}
}

func TestSpeechToTextEnabledCustomEndpointKeyless(t *testing.T) {
	// A custom base_url may be a keyless local OpenAI-compatible
	// transcription service (same rule as image_generation).
	cfg, err := loadTTSConfig(t, `{"default_provider":"ollama","data_dir":"__DIR__","speech_to_text":{"enabled":true,"base_url":"http://127.0.0.1:9999/v1","model":"whisper-1"}}`)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	s := cfg.SpeechToTextSettings()
	if !s.Enabled || s.BaseURL != "http://127.0.0.1:9999/v1" || s.Model != "whisper-1" {
		t.Fatalf("settings = %+v", s)
	}
}

func TestSpeechToTextValidateErrors(t *testing.T) {
	cases := []struct{ name, body, want string }{
		{"enabled without key on Groq", `{"default_provider":"ollama","data_dir":"__DIR__","speech_to_text":{"enabled":true}}`, "api_key"},
		{"bad language", `{"default_provider":"ollama","data_dir":"__DIR__","speech_to_text":{"enabled":true,"api_key":"k","language":"bengali!"}}`, "language"},
		{"bad base_url", `{"default_provider":"ollama","data_dir":"__DIR__","speech_to_text":{"enabled":true,"api_key":"k","base_url":"ftp://x"}}`, "base_url"},
		{"bad model", `{"default_provider":"ollama","data_dir":"__DIR__","speech_to_text":{"enabled":true,"api_key":"k","model":"a b"}}`, "model"},
		{"key with whitespace", `{"default_provider":"ollama","data_dir":"__DIR__","speech_to_text":{"enabled":true,"api_key":"a b"}}`, "api_key"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := loadTTSConfig(t, tc.body)
			if err == nil || !strings.Contains(strings.ToLower(err.Error()), tc.want) {
				t.Fatalf("Load err = %v, want containing %q", err, tc.want)
			}
			if err != nil && strings.Contains(err.Error(), "a b") && tc.want == "api_key" {
				t.Fatalf("validation error echoes the key value: %v", err)
			}
		})
	}
}

// F39: the language modes are verified separately — omitted
// defaults to "bn" (2026-12-11 smoke proof: auto-detection
// misread Bengali as Hindi), explicit "bn"/"en" are kept as
// forced codes, and explicit "auto" is kept so the endpoint
// detects the spoken language (Bengali or English) itself.
func TestSpeechToTextLanguageModes(t *testing.T) {
	cases := []struct{ name, field, want string }{
		{"omitted defaults to bn", "", "bn"},
		{"explicit bn", `,"language":"bn"`, "bn"},
		{"explicit en", `,"language":"en"`, "en"},
		{"explicit auto", `,"language":"auto"`, "auto"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := `{"default_provider":"ollama","data_dir":"__DIR__","speech_to_text":{"enabled":true,"api_key":"test-key-123"` + tc.field + `}}`
			cfg, err := loadTTSConfig(t, body)
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if got := cfg.SpeechToTextSettings().Language; got != tc.want {
				t.Errorf("language = %q, want %q", got, tc.want)
			}
		})
	}
}
