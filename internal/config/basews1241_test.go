package config

import (
	"strings"
	"testing"
)

// basews1241: validateBaseURL refused query/fragment (baseurl1240)
// but not whitespace. The image and STT legs TrimSpace before
// validating (config.go ImageGeneration/SpeechToText validation),
// the provider leg validates BaseURL verbatim and every consumer
// concatenates it verbatim (openai.go +"/chat/completions" etc.).
// So a trailing or internal space passed Validate and the request
// went to /v1%20/chat/completions resp. /v%201/chat/completions —
// an opaque provider 404 mid-turn — while a leading space refused
// at load with url.Parse gibberish ("first path segment in URL
// cannot contain colon"). A literal space can never be a working
// endpoint path (the working spelling is %20), so Validate must
// refuse whitespace naming it; plain, trailing-slash and
// percent-encoded bases pass.
func TestBaseURLWhitespaceRefused1241(t *testing.T) {
	cases := []struct {
		name    string
		baseURL string
		wantSub string // "" means Validate must pass
	}{
		{"leading space", " https://example.invalid/v1", "whitespace"},
		{"trailing space", "https://example.invalid/v1 ", "whitespace"},
		{"internal space", "https://example.invalid/v 1", "whitespace"},
		{"trailing tab", "https://example.invalid/v1\t", "whitespace"},
		{"plain", "https://example.invalid/v1", ""},
		{"trailing slash", "https://example.invalid/v1/", ""},
		{"percent-encoded space in path", "https://example.invalid/v%201", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Default()
			cfg.DataDir = t.TempDir()
			cfg.Providers["custom"] = ProviderConfig{
				Name:    "custom",
				BaseURL: tc.baseURL,
				Model:   "some-model",
			}
			err := cfg.Validate()
			if tc.wantSub == "" {
				if err != nil {
					t.Fatalf("Validate base_url %q: %v, want pass", tc.baseURL, err)
				}
				return
			}
			if err == nil {
				t.Fatalf("Validate base_url %q passed, want refusal naming %q", tc.baseURL, tc.wantSub)
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("Validate base_url %q error %q, want it to name %q", tc.baseURL, err, tc.wantSub)
			}
		})
	}
}
