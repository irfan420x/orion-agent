package security

import (
	"strings"
	"testing"
)

// r241: triple-quoted assignment values, short unquoted array
// elements, YAML block arrays with blank/comment lines, and
// mfa. tails under 84 chars. Census/root-cause note on staging
// upgrade (f7efa17d) before code.

func TestRedact6TripleQuoted241(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"double", `api_key = """supersecretvalue123"""`,
			`api_key = """[REDACTED]"""`},
		{"single", `password = '''supersecretvalue123'''`,
			`password = '''[REDACTED]'''`},
		{"multiline", "api_key = \"\"\"\nsupersecretvalue123\n\"\"\"",
			"api_key = \"\"\"[REDACTED]\"\"\""},
		{"colon", `client_secret: """supersecretvalue123"""`,
			`client_secret: """[REDACTED]"""`},
		{"passphrase_spaces", `password = """correct horse battery"""`,
			`password = """[REDACTED]"""`},
		{"json_key", `{"token": """supersecretvalue123"""}`,
			`{"token": """[REDACTED]"""}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := RedactSecrets(c.in); got != c.want {
				t.Errorf("RedactSecrets(%q) = %q, want %q", c.in, got, c.want)
			}
			if n := len(ScanSecrets(c.in)); n != 1 {
				t.Errorf("ScanSecrets(%q) = %d findings, want 1", c.in, n)
			}
			if got := RedactSecrets(c.want); got != c.want {
				t.Errorf("not idempotent: RedactSecrets(%q) = %q", c.want, got)
			}
		})
	}
}

func TestRedact6ShortElements241(t *testing.T) {
	cases := []struct {
		name, in, want string
		findings       int
	}{
		{"flow", `tokens: [abc123, def4567, hunter2]`,
			`tokens: [[REDACTED], [REDACTED], [REDACTED]]`, 3},
		{"block", "passwords:\n  - abc123\n  - hunter2\n",
			"passwords:\n  - [REDACTED]\n  - [REDACTED]\n", 2},
		{"mixed_short_long", `api_keys: [abc123, opaqueaaa111]`,
			`api_keys: [[REDACTED], [REDACTED]]`, 2},
		{"four_char", `tokens: [a1b2]`, `tokens: [[REDACTED]]`, 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := RedactSecrets(c.in); got != c.want {
				t.Errorf("RedactSecrets(%q) = %q, want %q", c.in, got, c.want)
			}
			if n := len(ScanSecrets(c.in)); n != c.findings {
				t.Errorf("ScanSecrets(%q) = %d findings, want %d", c.in, n, c.findings)
			}
		})
	}
}

func TestRedact6YAMLBlankLines241(t *testing.T) {
	cases := []struct {
		name, in, want string
		findings       int
	}{
		{"blank_between", "tokens:\n  - aaaaaaaaaaaa1111\n\n  - bbbbbbbbbbbb2222\n",
			"tokens:\n  - [REDACTED]\n\n  - [REDACTED]\n", 2},
		{"blank_after_key", "tokens:\n\n  - aaaaaaaaaaaa1111\n  - bbbbbbbbbbbb2222\n",
			"tokens:\n\n  - [REDACTED]\n  - [REDACTED]\n", 2},
		{"comment_between", "tokens:\n  - aaaaaaaaaaaa1111\n  # rotate-me-please-soon\n  - bbbbbbbbbbbb2222\n",
			"tokens:\n  - [REDACTED]\n  # rotate-me-please-soon\n  - [REDACTED]\n", 2},
		{"blank_and_comment", "api_keys:\n  # pool\n\n  - aaaaaaaaaaaa1111\n\n  # second\n  - bbbbbbbbbbbb2222\nnext: 1\n",
			"api_keys:\n  # pool\n\n  - [REDACTED]\n\n  # second\n  - [REDACTED]\nnext: 1\n", 2},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := RedactSecrets(c.in); got != c.want {
				t.Errorf("RedactSecrets(%q) = %q, want %q", c.in, got, c.want)
			}
			if n := len(ScanSecrets(c.in)); n != c.findings {
				t.Errorf("ScanSecrets(%q) = %d findings, want %d", c.in, n, c.findings)
			}
			if got := RedactSecrets(c.want); got != c.want {
				t.Errorf("not idempotent: RedactSecrets(%q) = %q", c.want, got)
			}
		})
	}
}

func TestRedact6MFATail241(t *testing.T) {
	lowerDigit := "mfa." + strings.Repeat("abcd1234", 8)[:60]
	upperDigit := "mfa." + strings.Repeat("ABCD1234", 6)[:44]
	withUnderscore := "mfa." + strings.Repeat("abcdefghij_", 4)[:42]
	for name, in := range map[string]string{
		"lower_digit_60":  lowerDigit,
		"upper_digit_44":  upperDigit,
		"underscore_42":   withUnderscore,
		"embedded":        "token is " + lowerDigit + " ok",
		"full_84_kept":    "mfa." + strings.Repeat("a", 84),
		"mixed_now_whole": "mfa." + strings.Repeat("aB3-_", 12),
	} {
		t.Run(name, func(t *testing.T) {
			got := RedactSecrets(in)
			if strings.Contains(got, "mfa.") || !strings.Contains(got, Redacted) {
				t.Errorf("RedactSecrets(%q) = %q, want whole mfa token redacted", in, got)
			}
			f := ScanSecrets(in)
			if len(f) != 1 || f[0].Type != "discord" {
				t.Errorf("ScanSecrets(%q) = %v, want 1 discord finding", in, f)
			}
		})
	}
}

func TestRedact6Innocents241(t *testing.T) {
	innocents := []string{
		`description = """a long innocent description here"""`,
		`secret_question = """what is your favourite colour"""`,
		`api_key = """"""`,
		"api_key = \"\"\"unclosed value with no closing triple",
		`tokens: [alpha, beta, prod, 123456, true, false, null]`,
		"passwords:\n  - alpha\n  - beta\n",
		`max_tokens: [4096, 8192]`,
		"models:\n  - gpt-4o-mini\n\n  - claude-sonnet-4\n",
		"tokens:\n  - aaaaaaaaaaaa1111\n\nmodels:\n  - gpt-4o-mini-long-name\n",
		"tokens:\n  # just a comment\nmodels:\n  - gpt-4o-mini-long-name\n",
		"mfa.enabled",
		"mfa.enabledForAllUsersInProductionEnvironment",
		"mfa." + strings.Repeat("a", 60),
		"mfa.short123",
	}
	for _, in := range innocents {
		if got := RedactSecrets(in); got != in {
			// The tokens+models case redacts the token item only.
			if strings.HasPrefix(in, "tokens:\n  - aaaa") {
				want := "tokens:\n  - [REDACTED]\n\nmodels:\n  - gpt-4o-mini-long-name\n"
				if got == want {
					continue
				}
			}
			t.Errorf("innocent changed: RedactSecrets(%q) = %q", in, got)
		}
	}
	// Pure innocents (excluding the mixed tokens+models case)
	// must also produce zero findings.
	for _, in := range innocents {
		if strings.HasPrefix(in, "tokens:\n  - aaaa") {
			continue
		}
		if f := ScanSecrets(in); len(f) != 0 {
			t.Errorf("innocent findings: ScanSecrets(%q) = %v", in, f)
		}
	}
}
