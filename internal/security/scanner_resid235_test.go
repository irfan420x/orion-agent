package security

import "testing"

// r235 residual: XML element text under a credential tag
// (<apiKey>...</apiKey>) had no detector — the assignment leg
// needs ':' or '=', and a same-case opaque value slips past the
// generic high-entropy leg. All values obviously fake.

func TestRedactSecretsXMLElement235(t *testing.T) {
	cases := []struct{ name, input, want string }{
		{"apiKey", `<apiKey>opaquevalue123</apiKey>`,
			`<apiKey>[REDACTED]</apiKey>`},
		{"password", `<password>hunter2secret</password>`,
			`<password>[REDACTED]</password>`},
		{"clientSecret", `<clientSecret>opaquevalue123</clientSecret>`,
			`<clientSecret>[REDACTED]</clientSecret>`},
		{"api_key", `<api_key>opaquevalue123</api_key>`,
			`<api_key>[REDACTED]</api_key>`},
		{"prefixed", `<telegram_token>opaquevalue123</telegram_token>`,
			`<telegram_token>[REDACTED]</telegram_token>`},
		{"namespace", `<ns:apiKey>opaquevalue123</ns:apiKey>`,
			`<ns:apiKey>[REDACTED]</ns:apiKey>`},
		{"attributes", `<password type="plain">hunter2secret</password>`,
			`<password type="plain">[REDACTED]</password>`},
		{"cdata", `<password><![CDATA[hunter2secret]]></password>`,
			`<password><![CDATA[[REDACTED]]]></password>`},
		{"multiline_passphrase", "<password>\n  correct horse battery\n</password>",
			"<password>\n  [REDACTED]\n</password>"},
		{"encryptionKey", `<encryptionKey>opaquevalue123</encryptionKey>`,
			`<encryptionKey>[REDACTED]</encryptionKey>`},
		{"plural_tokens", `<tokens>opaquevalue123</tokens>`,
			`<tokens>[REDACTED]</tokens>`},
		{"neighbour_kept", `<config><model>gpt-example-1</model><apiKey>opaquevalue123</apiKey></config>`,
			`<config><model>gpt-example-1</model><apiKey>[REDACTED]</apiKey></config>`},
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

func TestRedactSecretsXMLElementInnocents235(t *testing.T) {
	cases := []struct{ name, input string }{
		{"maxTokens", `<maxTokens>4096</maxTokens>`},
		{"tokenBudget", `<tokenBudget>100000</tokenBudget>`},
		{"totalTokens", `<totalTokens>12345</totalTokens>`},
		{"total_tokens", `<total_tokens>12345</total_tokens>`},
		{"max_tokens", `<max_tokens>4096</max_tokens>`},
		{"publicKey", `<publicKey>opaquevalue123</publicKey>`},
		{"primaryKey", `<primaryKey>42</primaryKey>`},
		{"secretQuestion", `<secretQuestion>first pet name</secretQuestion>`},
		{"passwordHint", `<passwordHint>blue sky</passwordHint>`},
		{"tokenCount", `<tokenCount>12345</tokenCount>`},
		{"self_closing", `<apiKey/>`},
		{"empty", `<apiKey></apiKey>`},
		{"short_value", `<password>abc</password>`},
		{"mismatched_close", `<apiKey>opaquevalue123</other>`},
		{"models", `<models>gpt-example-1</models>`},
		{"nested_innocent", `<config><model>gpt-example-1</model><maxTokens>4096</maxTokens></config>`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := RedactSecrets(tc.input); got != tc.input {
				t.Errorf("RedactSecrets(%q) = %q, want byte-identical", tc.input, got)
			}
			if n := len(ScanSecrets(tc.input)); n != 0 {
				t.Errorf("ScanSecrets(%q) = %d findings, want 0", tc.input, n)
			}
		})
	}
}
