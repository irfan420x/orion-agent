package security

import "testing"

// r246: secret-redaction residuals after redact7 (main
// 2ce88d03): block/flow mapping elements under a credential
// array whose value key is not credential-named, quoted or
// triple-quoted flow elements containing a literal "]"
// (whole array leaked), nesting beyond the array-body
// regex depth cap, multiline triple-quoted block items,
// and YAML block-scalar array elements. Census/root-cause
// note on staging upgrade before code. All values fake.
// Pure-alpha mfa. tail <84 remains the identifier tradeoff
// and is deliberately not claimed here.

func TestRedactSecretsMappingElements246(t *testing.T) {
	cases := []struct {
		name, in, want string
		findings       int
	}{
		{"block_map_value",
			"tokens:\n  - name: primary\n    value: supersecret12345\n  - name: backup\n    value: othersecret67890\n",
			"tokens:\n  - name: primary\n    value: [REDACTED]\n  - name: backup\n    value: [REDACTED]\n", 2},
		{"block_map_single_noncred",
			"tokens:\n  - value: supersecret12345\n",
			"tokens:\n  - value: [REDACTED]\n", 1},
		{"block_map_quoted",
			"tokens:\n  - name: \"primary\"\n    value: \"supersecret12345\"\n",
			"tokens:\n  - name: \"primary\"\n    value: \"[REDACTED]\"\n", 1},
		{"block_map_nested_noncred",
			"api_keys:\n  - config:\n      value: supersecret12345\n",
			"api_keys:\n  - config:\n      value: [REDACTED]\n", 1},
		{"block_map_meta_kept",
			"tokens:\n  - name: production\n    scope: readonly\n    value: supersecret12345\n",
			"tokens:\n  - name: production\n    scope: readonly\n    value: [REDACTED]\n", 1},
		{"flow_map_unquoted",
			`tokens: [{name: primary, value: supersecret12345}, other123456]`,
			`tokens: [{name: primary, value: [REDACTED]}, [REDACTED]]`, 2},
		{"flow_map_quoted",
			`tokens: [{"name": "primary", "value": "supersecret12345"}]`,
			`tokens: [{"name": "primary", "value": "[REDACTED]"}]`, 1},
		{"flow_map_eq",
			`tokens: [{name=primary, value=supersecret12345}]`,
			`tokens: [{name=primary, value=[REDACTED]}]`, 1},
		{"flow_map_nested_array_value",
			`tokens: [{name: primary, value: [nested12345, other123456]}]`,
			`tokens: [{name: primary, value: [[REDACTED], [REDACTED]]}]`, 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := RedactSecrets(tc.in); got != tc.want {
				t.Fatalf("RedactSecrets(%q) = %q, want %q", tc.in, got, tc.want)
			}
			if got := ScanSecrets(tc.in); len(got) != tc.findings {
				t.Fatalf("ScanSecrets(%q) = %v, want %d findings", tc.in, got, tc.findings)
			}
			if got := RedactSecrets(tc.want); got != tc.want {
				t.Fatalf("not idempotent: RedactSecrets(%q) = %q", tc.want, got)
			}
		})
	}
}

func TestRedactSecretsQuotedBracketAndDepth246(t *testing.T) {
	cases := []struct {
		name, in, want string
		findings       int
	}{
		{"quoted_bracket",
			`tokens: ["abc]def12345", other123456]`,
			`tokens: ["[REDACTED]", [REDACTED]]`, 2},
		{"quoted_bracket_single",
			`tokens: ['abc]def12345', other123456]`,
			`tokens: ['[REDACTED]', [REDACTED]]`, 2},
		{"quoted_bracket_json",
			`{"api_keys": ["abc]def12345", "other123456"]}`,
			`{"api_keys": ["[REDACTED]", "[REDACTED]"]}`, 2},
		{"triple_bracket",
			`tokens: ["""abc]def12345""", other123456]`,
			`tokens: ["""[REDACTED]""", [REDACTED]]`, 2},
		{"nest5_sibling",
			`tokens: [[[[[deep123456]]]], other123456]`,
			`tokens: [[[[[[REDACTED]]]]], [REDACTED]]`, 2},
		{"nest6_sibling",
			`tokens: [[[[[[deep123456]]]]], other123456]`,
			`tokens: [[[[[[[REDACTED]]]]]], [REDACTED]]`, 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := RedactSecrets(tc.in); got != tc.want {
				t.Fatalf("RedactSecrets(%q) = %q, want %q", tc.in, got, tc.want)
			}
			if got := ScanSecrets(tc.in); len(got) != tc.findings {
				t.Fatalf("ScanSecrets(%q) = %v, want %d findings", tc.in, got, tc.findings)
			}
			if got := RedactSecrets(tc.want); got != tc.want {
				t.Fatalf("not idempotent: RedactSecrets(%q) = %q", tc.want, got)
			}
		})
	}
}

func TestRedactSecretsBlockMultilineElements246(t *testing.T) {
	cases := []struct {
		name, in, want string
		findings       int
	}{
		{"triple_multiline_block",
			"tokens:\n  - \"\"\"lineone12345\n    linetwo67890\"\"\"\n  - other123456\n",
			"tokens:\n  - \"\"\"[REDACTED]\"\"\"\n  - [REDACTED]\n", 2},
		{"block_scalar_element",
			"tokens:\n  - |\n    supersecret12345\n  - other123456\n",
			"tokens:\n  - |\n    [REDACTED]\n  - [REDACTED]\n", 2},
		{"block_scalar_folded_element",
			"tokens:\n  - >-\n    supersecret12345\nnext: 1\n",
			"tokens:\n  - >-\n    [REDACTED]\nnext: 1\n", 1},
		{"block_scalar_multiline_element",
			"tokens:\n  - |\n    lineone12345\n    linetwo67890\n  - other123456\n",
			"tokens:\n  - |\n    [REDACTED]\n    [REDACTED]\n  - [REDACTED]\n", 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := RedactSecrets(tc.in); got != tc.want {
				t.Fatalf("RedactSecrets(%q) = %q, want %q", tc.in, got, tc.want)
			}
			if got := ScanSecrets(tc.in); len(got) != tc.findings {
				t.Fatalf("ScanSecrets(%q) = %v, want %d findings", tc.in, got, tc.findings)
			}
			if got := RedactSecrets(tc.want); got != tc.want {
				t.Fatalf("not idempotent: RedactSecrets(%q) = %q", tc.want, got)
			}
		})
	}
}

func TestRedactSecretsInnocents246(t *testing.T) {
	innocents := []string{
		"tokens:\n  - name: production\n    scope: readonly\n    type: bearer\n",
		"tokens:\n  - name: \"production\"\n    scope: \"readonly\"\n",
		`tokens: [{name: production, scope: readonly}]`,
		`tokens: [{"name": "production", "scope": "readonly"}]`,
		`tokens: [{name: production, id: abc12345}]`,
		"models:\n  - name: production\n    value: something12345\n",
		`note: ["abc]def12345", other123456]`,
		`models: [[[[gpt-4o-mini]]], claude-sonnet-4]`,
		"notes:\n  - |\n    hello world prose here\n",
		`note: ["""abc]def12345"""]`,
		"max_tokens:\n  - value: something12345\n",
		"tokens: [alpha, prod]",
	}
	for _, in := range innocents {
		if got := RedactSecrets(in); got != in {
			t.Errorf("RedactSecrets(%q) = %q, want byte-identical", in, got)
		}
		if got := ScanSecrets(in); len(got) != 0 {
			t.Errorf("ScanSecrets(%q) = %v, want no findings", in, got)
		}
	}
}
