package config

import (
	"strings"
	"testing"
)

// baseport1242: url.Parse only requires the port to be digits, it
// does not range-check, so base_url ports 0, 65536, 99999 (or a
// 20-digit overflow) passed Validate and failed only mid-turn at
// dial time ("dial tcp: address 99999: invalid port", and port 0
// as a misleading "connection refused"). Validate must refuse
// out-of-range ports at load time; 1-65535, no port and the empty
// port (scheme default) pass. Non-numeric/negative ports already
// fail url.Parse and stay refused.
func TestBaseURLPortRangeRefused1242(t *testing.T) {
	cases := []struct {
		name    string
		baseURL string
		wantSub string // "" means Validate must pass
	}{
		{"port zero", "http://127.0.0.1:0/v1", "port"},
		{"port zero padded", "http://127.0.0.1:0000/v1", "port"},
		{"port just above max", "http://127.0.0.1:65536/v1", "port"},
		{"port way above max", "https://example.invalid:99999/v1", "port"},
		{"port overflow digits", "http://127.0.0.1:99999999999999999999/v1", "port"},
		{"ipv6 port above max", "https://[::1]:99999/v1", "port"},
		{"non-numeric port", "http://127.0.0.1:abc/v1", "port"},
		{"negative port", "http://127.0.0.1:-1/v1", "port"},
		{"max port", "http://127.0.0.1:65535/v1", ""},
		{"min port", "http://127.0.0.1:1/v1", ""},
		{"local aggregator port", "http://127.0.0.1:8791/v1", ""},
		{"no port", "https://example.invalid/v1", ""},
		{"empty port", "http://127.0.0.1:/v1", ""},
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
