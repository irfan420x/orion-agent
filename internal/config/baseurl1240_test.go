package config

import (
	"strings"
	"testing"
)

// baseurl1240: every base_url consumer joins the endpoint path by
// string concatenation (openai.go +"/chat/completions",
// image_generate.go +"/images/generations", speech_to_text.go
// +"/audio/transcriptions"), so a query or fragment in base_url
// swallows the appended path and the request silently goes to the
// bare base path with the API key header. Validate must refuse
// those shapes at load time; plain and percent-encoded bases pass.
func TestBaseURLQueryFragmentRefused1240(t *testing.T) {
	cases := []struct {
		name    string
		baseURL string
		wantSub string // "" means Validate must pass
	}{
		{"query", "https://example.invalid/v1?api-version=1", "query"},
		{"bare question mark", "https://example.invalid/v1?", "query"},
		{"fragment", "https://example.invalid/v1#section", "fragment"},
		{"bare hash", "https://example.invalid/v1#", "fragment"},
		{"plain", "https://example.invalid/v1", ""},
		{"trailing slash", "https://example.invalid/v1/", ""},
		{"percent-encoded question mark in path", "https://example.invalid/v1%3Fx", ""},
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
