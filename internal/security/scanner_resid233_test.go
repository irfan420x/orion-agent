package security

import (
	"strings"
	"testing"
)

// r233 residuals of the r228/r232 shapes: quoted scalar values
// with spaces/escapes, *_key credential compounds, unquoted
// YAML flow/block array elements. All values obviously fake.

func TestRedactSecretsQuotedScalar233(t *testing.T) {
	cases := []struct{ name, input, want string }{
		{"json_passphrase", `{"password": "correct horse battery staple"}`,
			`{"password": "[REDACTED]"}`},
		{"single_quoted_passphrase", `password = 'correct horse battery'`,
			`password = '[REDACTED]'`},
		{"escaped_quote", `{"client_secret": "abc\"defghij klm"}`,
			`{"client_secret": "[REDACTED]"}`},
		{"camel_quoted_spaces", `clientSecret: "two word secret"`,
			`clientSecret: "[REDACTED]"`},
		{"neighbour_kept", `{"token": "two words here", "model": "x"}`,
			`{"token": "[REDACTED]", "model": "x"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := RedactSecrets(tc.input); got != tc.want {
				t.Errorf("RedactSecrets(%q) = %q, want %q", tc.input, got, tc.want)
			}
			if n := len(ScanSecrets(tc.input)); n != 1 {
				t.Errorf("ScanSecrets(%q) = %d findings, want 1", tc.input, n)
			}
		})
	}
}

func TestRedactSecretsKeyCompounds233(t *testing.T) {
	cases := []struct{ name, input string }{
		{"encryption_key", `encryption_key: opaqueeee555`},
		{"encryptionKey_camel", `encryptionKey: opaquefff666`},
		{"signing_key", `signing_key=opaqueggg777`},
		{"sessionKey_camel", `sessionKey: opaquehhh888`},
		{"master_key", `master_key: opaqueiii999`},
		{"consumerKey_camel", `consumerKey: opaquejjj000`},
		{"auth_key", `auth_key: opaquekkk111`},
		{"licenseKey_camel", `licenseKey: opaquelll222`},
		{"prefixed_encryption_key", `app_encryption_key: opaquemmm333`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := RedactSecrets(tc.input)
			if !strings.HasSuffix(got, Redacted) || strings.Contains(got, "opaque") {
				t.Errorf("RedactSecrets(%q) = %q, want value redacted", tc.input, got)
			}
			if n := len(ScanSecrets(tc.input)); n != 1 {
				t.Errorf("ScanSecrets(%q) = %d findings, want 1", tc.input, n)
			}
		})
	}
	// Plural *_keys array form.
	got := RedactSecrets(`{"encryption_keys": ["opaquekkk111", "opaquelll222"]}`)
	if strings.Contains(got, "opaque") || strings.Count(got, Redacted) != 2 {
		t.Errorf("encryption_keys array not fully redacted: %q", got)
	}
	if n := len(ScanSecrets(`{"encryption_keys": ["opaquekkk111", "opaquelll222"]}`)); n != 2 {
		t.Errorf("encryption_keys array ScanSecrets = %d, want 2", n)
	}
}

func TestRedactSecretsUnquotedArray233(t *testing.T) {
	cases := []struct {
		name, input, want string
		findings          int
	}{
		{"yaml_flow_plural", `api_keys: [opaqueaaa111, opaquebbb222]`,
			`api_keys: [[REDACTED], [REDACTED]]`, 2},
		{"yaml_flow_singular", `api_key: [opaqueaaa111, opaquebbb222]`,
			`api_key: [[REDACTED], [REDACTED]]`, 2},
		{"yaml_block", "api_keys:\n  - opaqueaaa111\n  - opaquebbb222\nnext: 1",
			"api_keys:\n  - [REDACTED]\n  - [REDACTED]\nnext: 1", 2},
		{"yaml_block_quoted", "tokens:\n  - \"opaqueaaa111\"\n  - 'opaquebbb222'",
			"tokens:\n  - \"[REDACTED]\"\n  - '[REDACTED]'", 2},
		{"mixed_flow", `api_keys: ["opaqueaaa111", opaquebbb222]`,
			`api_keys: ["[REDACTED]", [REDACTED]]`, 2},
		{"escaped_quote_element", `{"api_keys": ["abc\"defghij111", "opaquebbb222"]}`,
			`{"api_keys": ["[REDACTED]", "[REDACTED]"]}`, 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := RedactSecrets(tc.input); got != tc.want {
				t.Errorf("RedactSecrets(%q) = %q, want %q", tc.input, got, tc.want)
			}
			if n := len(ScanSecrets(tc.input)); n != tc.findings {
				t.Errorf("ScanSecrets(%q) = %d findings, want %d", tc.input, n, tc.findings)
			}
		})
	}
}

func TestRedactSecretsInnocents233(t *testing.T) {
	innocents := []string{
		`{"max_tokens": 4096, "token_budget": 100, "total_tokens": 7}`,
		`max_tokens: [4096, 8192]`,
		"max_tokens:\n  - 4096\n  - 8192",
		`maxTokens: [4096, 8192]`,
		`{"primary_key": "user_id", "foreign_key": "orders_id", "sort_key": "created_at", "cache_key": "home-page-v2", "public_key": "ssh-ed25519-AAAA"}`,
		`{"password_hint": "first pet name", "secret_question": "mother maiden name"}`,
		`api_keys: [2, 3]`,
		`api_keys: [true, false, null]`,
		`models: [llama-3, qwen-2]`,
		"models:\n  - llama-3\n  - qwen-2",
		`encryption: aes-256-gcm`,
		`key: some-value-here`,
		`tokenCount: 12345`,
	}
	for _, in := range innocents {
		if got := RedactSecrets(in); got != in {
			t.Errorf("innocent changed: RedactSecrets(%q) = %q", in, got)
		}
		if n := len(ScanSecrets(in)); n != 0 {
			t.Errorf("innocent ScanSecrets(%q) = %d findings, want 0", in, n)
		}
	}
}
