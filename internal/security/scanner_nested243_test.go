package security

import "testing"

// r243: Vega secres3fix verdict residual (note 4e181fa9) —
// nested flow array `tokens: [[nested12345], [other123456]]`
// leaked other123456 whole (findings=1) and broke structure,
// because arrayAssignmentRe's body could not cross the first
// inner "]". Nested elements are judged recursively so the
// brackets survive. All values obviously fake.

func TestRedactSecretsNestedArray243(t *testing.T) {
	cases := []struct {
		name, input, want string
		findings          int
	}{
		{"flow_pair", `tokens: [[nested12345], [other123456]]`,
			`tokens: [[[REDACTED]], [[REDACTED]]]`, 2},
		{"deep", `tokens: [[[deep123456]]]`,
			`tokens: [[[[REDACTED]]]]`, 1},
		{"multi_element_inner", `tokens: [[aaa11111, bbb22222], ccc33333]`,
			`tokens: [[[REDACTED], [REDACTED]], [REDACTED]]`, 3},
		{"quoted_inner", `tokens: [["quotedaaa111"], ['quotedbbb222']]`,
			`tokens: [["[REDACTED]"], ['[REDACTED]']]`, 2},
		{"short_inner_r241", `tokens: [[abc123], [def456]]`,
			`tokens: [[[REDACTED]], [[REDACTED]]]`, 2},
		{"already_redacted_nested", `tokens: [[[REDACTED]], [other123456]]`,
			`tokens: [[[REDACTED]], [[REDACTED]]]`, 1},
		{"mixed_innocent_inner", `tokens: [[alpha], [abc123]]`,
			`tokens: [[alpha], [[REDACTED]]]`, 1},
		{"block_nested", "tokens:\n  - [nested12345]\n  - [other123456]",
			"tokens:\n  - [[REDACTED]]\n  - [[REDACTED]]", 2},
		{"trailing_text_kept", `tokens: [[nested12345], [other123456]] note: keepme`,
			`tokens: [[[REDACTED]], [[REDACTED]]] note: keepme`, 2},
		{"two_arrays_one_line", `tokens: [[nested12345]] api_keys: [[other123456]]`,
			`tokens: [[[REDACTED]]] api_keys: [[[REDACTED]]]`, 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := RedactSecrets(tc.input); got != tc.want {
				t.Errorf("RedactSecrets(%q) = %q, want %q", tc.input, got, tc.want)
			}
			if n := len(ScanSecrets(tc.input)); n != tc.findings {
				t.Errorf("ScanSecrets(%q) = %d findings, want %d", tc.input, n, tc.findings)
			}
			if got := RedactSecrets(tc.want); got != tc.want {
				t.Errorf("not idempotent: RedactSecrets(%q) = %q", tc.want, got)
			}
		})
	}
}

func TestRedactSecretsNestedInnocents243(t *testing.T) {
	innocents := []string{
		`tokens: [[alpha], [prod]]`,
		`tokens: [[123456], [true]]`,
		`max_tokens: [[4096], [8192]]`,
		`models: [[gpt-4o-mini], [claude-sonnet-4]]`,
		"tokens:\n  - [alpha]\n  - [prod]",
		`tokens: [[alpha, beta], [prod]]`,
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
