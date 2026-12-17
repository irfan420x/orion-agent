package security

import (
	"strings"
	"testing"
)

// r244: provider-prefixed tokens with low-entropy tails, crypt
// variants ($y$/$7$/argon2), YAML block-scalar/anchor/tag
// credential values, triple-quoted array/block elements,
// glued ALL-CAPS env keys, and the assignment marker-gate
// hole (bare pass/pwd/phpsessid alone never reached the leg).
// Census/root-cause note on staging upgrade before code.
// All values obviously fake.

func TestRedactSecretsProviderPrefixes244(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"sendgrid_lower", "SG." + strings.Repeat("abcd1234", 3)[:22] + "." + strings.Repeat("efgh5678", 6)[:43], Redacted},
		{"sendgrid_mixed", "key SG." + strings.Repeat("aB3-_xY9", 3)[:22] + "." + strings.Repeat("cD4-_zW8", 6)[:43] + " end", "key " + Redacted + " end"},
		{"dop_v1", "dop_v1_" + strings.Repeat("0123456789abcdef", 4), Redacted},
		{"whsec", "whsec_" + strings.Repeat("abcd1234", 4), Redacted},
		{"npm", "npm_" + strings.Repeat("abcd1234", 5)[:36], Redacted},
		{"hf", "hf_" + strings.Repeat("abcd1234", 5)[:34], Redacted},
		{"xai", "xai-" + strings.Repeat("abcd1234", 6)[:48], Redacted},
		{"dckr_pat", "dckr_pat_" + strings.Repeat("abcd1234-_", 3)[:27], Redacted},
		{"sbp", "sbp_" + strings.Repeat("0123456789abcdef", 3)[:40], Redacted},
		{"age", "AGE-SECRET-KEY-1" + strings.Repeat("QPZRY9X8GF2TVDW0S3JN54KHCE6MUA7L", 2)[:58], Redacted},
		{"vault_hvs", "hvs." + strings.Repeat("abcd1234", 4), Redacted},
		{"mailgun", "key-" + strings.Repeat("0123456789abcdef", 2), Redacted},
		{"in_assignment", "api_key = npm_" + strings.Repeat("abcd1234", 5)[:36], "api_key = " + Redacted},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := RedactSecrets(tc.in); got != tc.want {
				t.Fatalf("RedactSecrets(%q) = %q, want %q", tc.in, got, tc.want)
			}
			if got := ScanSecrets(tc.in); len(got) != 1 {
				t.Fatalf("ScanSecrets(%q) = %v, want 1 finding", tc.in, got)
			}
		})
	}
}

func TestRedactSecretsCryptVariants244(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"yescrypt", "user:$y$j9T$abcdefghijklmnopqrstuv$abcdefghijklmnopqrstuvwxyz0123456789ABCDE:19000:0:99999:7:::",
			"user:" + Redacted + ":19000:0:99999:7:::"},
		{"scrypt7", "user:$7$CU..../....abcdefghijklmnopqrstuv$abcdefghijklmnopqrstuvwxyz0123456789ABCDE",
			"user:" + Redacted},
		{"argon2id", "$argon2id$v=19$m=65536,t=3,p=4$c29tZXNhbHRzb21lc2FsdA$RdescudvJCsgt3ub+b+dWRWJTmaaJObG",
			Redacted},
		{"argon2i_no_v", "$argon2i$m=4096,t=3,p=1$c29tZXNhbHRzb21lc2FsdA$RdescudvJCsgt3ub+dWRWJTmaaJObGxyz",
			Redacted},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := RedactSecrets(tc.in); got != tc.want {
				t.Fatalf("RedactSecrets(%q) = %q, want %q", tc.in, got, tc.want)
			}
			if got := ScanSecrets(tc.in); len(got) != 1 || got[0].Type != "password_hash" {
				t.Fatalf("ScanSecrets(%q) = %v, want 1 password_hash", tc.in, got)
			}
		})
	}
}

func TestRedactSecretsYAMLForms244(t *testing.T) {
	cases := []struct {
		name, in, want string
		findings       int
	}{
		{"block_literal", "password: |\n  hunter2secretvalue\nnext: 1\n",
			"password: |\n  " + Redacted + "\nnext: 1\n", 1},
		{"block_folded_chomp", "api_key: >-\n  opaqueaaa111bbb222\nnext: 1\n",
			"api_key: >-\n  " + Redacted + "\nnext: 1\n", 1},
		{"block_multiline", "password: |+\n  lineone12345\n  linetwo67890\nnext: 1\n",
			"password: |+\n  " + Redacted + "\n  " + Redacted + "\nnext: 1\n", 1},
		{"block_indented_sibling", "  password: |\n    hunter2secretvalue\n  next: keepme\n",
			"  password: |\n    " + Redacted + "\n  next: keepme\n", 1},
		{"block_anchor", "password: &anchor |\n  hunter2secretvalue\n",
			"password: &anchor |\n  " + Redacted + "\n", 1},
		{"block_blank_inside", "password: |\n  hunter2secretvalue\n\n  secondline12345\nnext: 1\n",
			"password: |\n  " + Redacted + "\n\n  " + Redacted + "\nnext: 1\n", 1},
		{"anchor_scalar", "password: &anchor hunter2secretvalue\n",
			"password: &anchor " + Redacted + "\n", 1},
		{"tag_scalar", "password: !!str hunter2secretvalue\n",
			"password: !!str " + Redacted + "\n", 1},
		{"anchor_passphrase_comment", "password: &a correct horse battery # rotate soon\n",
			"password: &a " + Redacted + " # rotate soon\n", 1},
		{"anchor_quoted", `api_key: &a "opaqueaaa111bbb222"` + "\n",
			`api_key: &a "` + Redacted + `"` + "\n", 1},
		{"anchor_flow_array", "tokens: &pool [abc12345, def67890]\n",
			"tokens: &pool [" + Redacted + ", " + Redacted + "]\n", 2},
		{"anchor_block_array", "tokens: &pool\n  - abc12345\n  - def67890\n",
			"tokens: &pool\n  - " + Redacted + "\n  - " + Redacted + "\n", 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := RedactSecrets(tc.in); got != tc.want {
				t.Fatalf("RedactSecrets(%q) = %q, want %q", tc.in, got, tc.want)
			}
			if got := ScanSecrets(tc.in); len(got) != tc.findings {
				t.Fatalf("ScanSecrets(%q) = %v, want %d findings", tc.in, got, tc.findings)
			}
		})
	}
}

func TestRedactSecretsTripleElements244(t *testing.T) {
	cases := []struct {
		name, in, want string
		findings       int
	}{
		{"flow_double", `tokens: ["""supersecretvalue123""", abc12345]`,
			`tokens: ["""` + Redacted + `""", ` + Redacted + `]`, 2},
		{"flow_single", `tokens: ['''supersecretvalue123''']`,
			`tokens: ['''` + Redacted + `''']`, 1},
		{"flow_comma_inside", `tokens: ["""correct, horse battery""", abc12345]`,
			`tokens: ["""` + Redacted + `""", ` + Redacted + `]`, 2},
		{"block", "tokens:\n  - \"\"\"supersecretvalue123\"\"\"\n  - abc12345\n",
			"tokens:\n  - \"\"\"" + Redacted + "\"\"\"\n  - " + Redacted + "\n", 2},
		{"nested_flow", `tokens: [[ """supersecretvalue123""" ]]`,
			`tokens: [[ """` + Redacted + `""" ]]`, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := RedactSecrets(tc.in); got != tc.want {
				t.Fatalf("RedactSecrets(%q) = %q, want %q", tc.in, got, tc.want)
			}
			if got := ScanSecrets(tc.in); len(got) != tc.findings {
				t.Fatalf("ScanSecrets(%q) = %v, want %d findings", tc.in, got, tc.findings)
			}
		})
	}
}

func TestRedactSecretsGluedAndGate244(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"pgpassword", "PGPASSWORD=hunter2secretvalue", "PGPASSWORD=" + Redacted},
		{"glued_secret", "MYAPPSECRET=hunter2secretvalue", "MYAPPSECRET=" + Redacted},
		{"glued_token_colon", "APPTOKEN: opaqueaaa111bbb", "APPTOKEN: " + Redacted},
		{"bare_pwd_gate", "pwd=hunter2value123", "pwd=" + Redacted},
		{"bare_pass_gate", "pass=hunter2value123", "pass=" + Redacted},
		{"db_pass_gate", "db_pass=hunter2value123", "db_pass=" + Redacted},
		{"phpsessid_gate", "PHPSESSID=opaqueaaa111bbb222", "PHPSESSID=" + Redacted},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := RedactSecrets(tc.in); got != tc.want {
				t.Fatalf("RedactSecrets(%q) = %q, want %q", tc.in, got, tc.want)
			}
			if got := ScanSecrets(tc.in); len(got) != 1 {
				t.Fatalf("ScanSecrets(%q) = %v, want 1 finding", tc.in, got)
			}
		})
	}
}

func TestRedactSecretsInnocents244(t *testing.T) {
	innocents := []string{
		"SG. short",
		"SG." + strings.Repeat("abcd1234", 2) + ".short",
		"dop_v1_short",
		"whsec_short",
		"npm_install --save-dev",
		"hf_model_name_here",
		"xai-grok-model-name",
		"dckr_pat_short",
		"sbp_short",
		"AGE-SECRET-KEY-1SHORT",
		"hvs.short",
		"key-short",
		"pubkey-" + strings.Repeat("0123456789abcdef", 2),
		"$y$short",
		"argon2id is a password hashing function",
		"description: |\n  hello world prose here\nnext: 1\n",
		"password: |\nnext: 1\n",
		"password: *sharedanchor\n",
		"note: &anchor hello world prose\n",
		`note: ["""hello world this is prose"""]`,
		"tokens: [alpha, prod]",
		"MAXTOKENS=4096",
		"TOKENCOUNT=12345",
		"SECRETARY=alice-example",
		"PASSWORDHINT=first-pet-name",
		"mfa.enabledForAllUsersInProductionEnvironment",
		"session: morning standup notes",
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
