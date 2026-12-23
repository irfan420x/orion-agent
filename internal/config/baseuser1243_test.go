package config

import (
	"strings"
	"testing"
)

// baseuser1243: validateBaseURL accepted userinfo, so
// https://user:pass@host/v1 passed Validate. Consumers join the
// endpoint path by concatenation and transport errors embed the
// raw URL (model/provider.go doWithRetryPool/doStreamRequestPool
// "request to %s failed" plus the wrapped *url.Error), so any
// dial/status failure leaks the password to log/Telegram/history;
// validateBaseURL's own errors echo the raw base_url too. With an
// api_key set the Bearer header suppresses Go's userinfo Basic
// auth, so the credential does not even work as auth. Validate
// must refuse userinfo at load, and the refusal must not echo the
// password. Plain and percent-encoded bases pass.
func TestBaseURLUserinfoRefused1243(t *testing.T) {
	cases := []struct {
		name    string
		baseURL string
		wantSub string // "" means Validate must pass
		secret  string // must never appear in the error
	}{
		{"user and password", "https://alice:s3cr3tpass@example.invalid/v1", "userinfo", "s3cr3tpass"},
		{"user only", "https://alice@example.invalid/v1", "userinfo", ""},
		{"empty userinfo", "https://@example.invalid/v1", "userinfo", ""},
		{"userinfo with query", "https://alice:s3cr3tpass@example.invalid/v1?x=1", "userinfo", "s3cr3tpass"},
		{"userinfo wrong scheme", "ftp://alice:s3cr3tpass@example.invalid/v1", "userinfo", "s3cr3tpass"},
		{"plain", "https://example.invalid/v1", "", ""},
		{"percent-encoded at in path", "https://example.invalid/v1%40x", "", ""},
		{"at in path segment", "https://example.invalid/@alice/v1", "", ""},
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
			if tc.secret != "" && strings.Contains(err.Error(), tc.secret) {
				t.Fatalf("Validate error %q leaks the userinfo password", err)
			}
		})
	}
}
