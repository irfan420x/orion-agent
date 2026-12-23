package config

import (
	"strings"
	"testing"
)

// baseecho1244: validateBaseURL refusals echoed the raw base_url,
// so the refusal itself leaked whatever secret the URL carried —
// ?api_key=... in the query refusal, #token=... in the fragment
// refusal, user:pass@ in scheme/host refusals, and any secret in
// a parse-failing URL (the wrapped *url.Error embeds the raw URL
// too). Config-load errors surface to log/Telegram/status, outside
// the 0600 config file. Refusals must still name the problem but
// must never contain the secret.
func TestBaseURLRefusalDoesNotEchoSecret1244(t *testing.T) {
	const secret = "SECRET1244"
	cases := []struct {
		name    string
		baseURL string
		wantSub string // "" means Validate must pass
	}{
		{"query secret", "https://example.invalid/v1?api_key=" + secret, "query"},
		{"fragment secret", "https://example.invalid/v1#token=" + secret, "fragment"},
		{"scheme with userinfo", "ftp://user:" + secret + "@example.invalid/v1", "base_url"},
		{"hostless with query secret", "https:///v1?api_key=" + secret, "host"},
		{"parse failure with userinfo", "https://user:" + secret + "%zz@example.invalid/v1", "not a valid URL"},
		{"plain", "https://example.invalid/v1", ""},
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
					t.Fatalf("Validate plain base_url: %v, want pass", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("Validate base_url case %q passed, want refusal naming %q", tc.name, tc.wantSub)
			}
			if strings.Contains(err.Error(), secret) {
				t.Fatalf("Validate error %q leaks the base_url secret", err)
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("Validate error %q, want it to name %q", err, tc.wantSub)
			}
		})
	}
}
