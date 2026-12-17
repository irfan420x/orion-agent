package security

import (
	"strings"
	"testing"
)

// r232 residuals named in r228: api_keys array shape, Discord
// mfa. shape, camelCase keys. All values obviously fake.

func TestRedactSecretsAPIKeysArray232(t *testing.T) {
	cases := []struct {
		name, input string
		secrets     []string
	}{
		{"json_api_keys", `{"api_keys": ["opaquefakeone123", "opaquefaketwo456"], "model": "x"}`,
			[]string{"opaquefakeone123", "opaquefaketwo456"}},
		{"json_api_keys_multiline", "{\n  \"api_keys\": [\n    \"opaquefakeone123\",\n    \"opaquefaketwo456\"\n  ]\n}",
			[]string{"opaquefakeone123", "opaquefaketwo456"}},
		{"singular_key_array", `{"api_key": ["opaquefakeone123"]}`,
			[]string{"opaquefakeone123"}},
		{"camel_api_keys", `apiKeys = ["opaquefakeone123", 'opaquefaketwo456']`,
			[]string{"opaquefakeone123", "opaquefaketwo456"}},
		{"tokens_array", `{"tokens": ["opaquefakeone123"]}`,
			[]string{"opaquefakeone123"}},
		{"client_secrets_array", `client_secrets: ["opaquefakeone123"]`,
			[]string{"opaquefakeone123"}},
		{"telegram_tokens_camel_array", `telegramTokens: ["opaquefakeone123"]`,
			[]string{"opaquefakeone123"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := RedactSecrets(tc.input)
			for _, s := range tc.secrets {
				if strings.Contains(got, s) {
					t.Errorf("RedactSecrets(%q) = %q, secret %q survived", tc.input, got, s)
				}
			}
			if !strings.Contains(got, Redacted) {
				t.Errorf("RedactSecrets(%q) = %q, no marker", tc.input, got)
			}
			if n := len(ScanSecrets(tc.input)); n != len(tc.secrets) {
				t.Errorf("ScanSecrets(%q) = %d findings, want %d (one per element)", tc.input, n, len(tc.secrets))
			}
		})
	}
	// Structure and innocent neighbours survive.
	got := RedactSecrets(`{"api_keys": ["opaquefakeone123", "opaquefaketwo456"], "model": "x"}`)
	if !strings.Contains(got, `"model": "x"`) || strings.Count(got, Redacted) != 2 {
		t.Errorf("array structure/neighbour damaged: %q", got)
	}
}

func TestRedactSecretsDiscordMFA232(t *testing.T) {
	// Same-case tail: the generic high-entropy leg cannot catch
	// this (no upper+lower+digit mix), so only an explicit mfa.
	// shape detector redacts it.
	tok := "mfa." + strings.Repeat("A", 84)
	got := RedactSecrets("user " + tok + " end")
	if strings.Contains(got, tok) {
		t.Errorf("RedactSecrets mfa token survived: %q", got)
	}
	findings := ScanSecrets("user " + tok + " end")
	if len(findings) != 1 || findings[0].Type != "discord" {
		t.Errorf("ScanSecrets(mfa) = %v, want exactly one discord finding", findings)
	}
	// Mixed-entropy tail: exactly one discord finding, no
	// generic_token double-report of the tail.
	mixed := "mfa." + strings.Repeat("aB3_-xY9", 11) // 88 chars
	findings = ScanSecrets("user " + mixed + " end")
	if len(findings) != 1 || findings[0].Type != "discord" {
		t.Errorf("ScanSecrets(mfa mixed) = %v, want exactly one discord finding", findings)
	}
	if got := RedactSecrets("user " + mixed + " end"); strings.Contains(got, mixed) {
		t.Errorf("RedactSecrets mixed mfa token survived: %q", got)
	}
}

func TestRedactSecretsCamelCase232(t *testing.T) {
	// Digitless secret on purpose: with digits, `key=value`
	// forms one >=32 generic high-entropy run (camel capital
	// supplies the uppercase) and the generic leg masks the
	// assignment-leg leak this test pins.
	cases := []struct{ name, input, secret string }{
		{"client_secret_camel", `{"clientSecret":"opaquefakevalue"}`, "opaquefakevalue"},
		{"telegram_token_camel", `telegramToken=opaquefakevalue`, "opaquefakevalue"},
		{"access_token_camel", `accessToken: opaquefakevalue`, "opaquefakevalue"},
		{"user_password_camel", `userPassword=opaquefakevalue`, "opaquefakevalue"},
		{"pascal_token", `TelegramToken=opaquefakevalue`, "opaquefakevalue"},
		// Already matched assignmentRe on base, but the marker
		// gate lacked accesskey/privatekey so Redact skipped.
		{"access_key_camel", `accessKey=opaquefakevalue`, "opaquefakevalue"},
		{"private_key_camel", `privateKey=opaquefakevalue`, "opaquefakevalue"},
		// Already covered on base; pinned so it stays covered.
		{"api_key_camel", `apiKey=opaquefakevalue`, "opaquefakevalue"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := RedactSecrets(tc.input)
			if strings.Contains(got, tc.secret) {
				t.Errorf("RedactSecrets(%q) = %q, secret survived", tc.input, got)
			}
			if len(ScanSecrets(tc.input)) == 0 {
				t.Errorf("ScanSecrets(%q) found nothing, want a finding", tc.input)
			}
		})
	}
}

// FP guards: counters, counts and non-final credential words
// stay byte-identical, scalar and array forms alike.
func TestRedactSecretsResidInnocents232(t *testing.T) {
	clean := []string{
		`{"max_tokens": 4096, "total_tokens": 12345}`,
		`{"max_tokens": [4096, 8192], "total_tokens": [100, 200]}`,
		`maxTokens=4096 totalTokens: 12345`,
		`tokenBudget=100000 tokenCount: 42`,
		`api_keys=2 tokens: 12345 secrets: 3`,
		`mytoken=opaquefakevalue123456`,
		`secretQuestion: opaquefakevalue123456`,
		`passwordHint: opaquefakevalue123456`,
		`mfa.enabled=true mfa.required: yes`,
		`mfa.shortrun123`,
		`version 1.2.3 and host api.example.com`,
		`{"models": ["deepseek-flash", "gpt-fake"], "temperature": 0.7}`,
	}
	for _, in := range clean {
		if got := RedactSecrets(in); got != in {
			t.Errorf("RedactSecrets(%q) = %q, want unchanged", in, got)
		}
		if n := len(ScanSecrets(in)); n != 0 {
			t.Errorf("ScanSecrets(%q) = %d findings, want none", in, n)
		}
	}
}
