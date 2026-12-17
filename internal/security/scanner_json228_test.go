package security

import (
	"strings"
	"testing"
)

// r228 P1-4: JSON-labeled / compound-name assignments and the
// Discord bot-token shape slipped past the scanner, so a
// config.json-shaped excerpt leaked through tool output, logs
// and audit. All values below are obviously fake.

func fakeDiscordToken228() string {
	return strings.Repeat("A", 24) + "." + strings.Repeat("b", 6) + "." + strings.Repeat("C", 27)
}

func TestRedactSecretsJSONAndCompoundAssignments228(t *testing.T) {
	cases := []struct{ name, input, secret string }{
		{"json_token", `{"token":"opaquefakevalue123456"}`, "opaquefakevalue123456"},
		{"json_api_key_opaque", `{"api_key": "opaquefakevalue123456", "model": "x"}`, "opaquefakevalue123456"},
		{"json_telegram_token", `{"telegram_token":"opaquefakevalue123456"}`, "opaquefakevalue123456"},
		{"compound_equals", `telegram_token=opaquefakevalue123456`, "opaquefakevalue123456"},
		{"compound_colon", `client_secret: opaquefakevalue123456`, "opaquefakevalue123456"},
		{"compound_hyphen", `discord-token=opaquefakevalue123456`, "opaquefakevalue123456"},
		{"secret_key", `secret_key = opaquefakevalue123456`, "opaquefakevalue123456"},
		{"private_key_assign", `private_key: opaquefakevalue123456`, "opaquefakevalue123456"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := RedactSecrets(tc.input)
			if strings.Contains(got, tc.secret) {
				t.Errorf("RedactSecrets(%q) = %q, secret survived", tc.input, got)
			}
			if !strings.Contains(got, Redacted) {
				t.Errorf("RedactSecrets(%q) = %q, no %q marker", tc.input, got, Redacted)
			}
			if len(ScanSecrets(tc.input)) == 0 {
				t.Errorf("ScanSecrets(%q) found nothing, want a finding", tc.input)
			}
		})
	}
	// Neighbouring innocent JSON fields survive.
	got := RedactSecrets(`{"api_key": "opaquefakevalue123456", "model": "x"}`)
	if !strings.Contains(got, `"model": "x"`) {
		t.Errorf("innocent neighbour damaged: %q", got)
	}
}

func TestRedactSecretsDiscordToken228(t *testing.T) {
	tok := fakeDiscordToken228()
	for _, in := range []string{"bot " + tok + " end", `{"token":"` + tok + `"}`} {
		got := RedactSecrets(in)
		if strings.Contains(got, tok) {
			t.Errorf("RedactSecrets(%q) = %q, Discord token survived", in, got)
		}
		if !strings.Contains(got, Redacted) {
			t.Errorf("RedactSecrets(%q) = %q, no marker", in, got)
		}
	}
	findings := ScanSecrets("bot " + tok + " end")
	if len(findings) != 1 || findings[0].Type != "discord" {
		t.Errorf("ScanSecrets(discord) = %v, want exactly one discord finding", findings)
	}
}

// Innocent pairs: usage counters and prose shapes that share a
// credential word as a non-final component, or no separator,
// must stay byte-identical (FP guard).
func TestRedactSecretsCompoundInnocents228(t *testing.T) {
	clean := []string{
		`{"max_tokens": 4096, "total_tokens": 12345}`,
		`token_budget=100000 budget_tokens: 5000`,
		`per_chat_daily_token_budget: 200000`,
		`mytoken=opaquefakevalue123456`,
		`the token is opaquefakevalue123456 today`,
		`version 1.2.3 and host api.example.com`,
		`id abcdefghij.klmnop.qrstuvwxyz0123456789`,
		`{"model": "deepseek-flash", "temperature": 0.7}`,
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
