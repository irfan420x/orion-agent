package security

import "testing"

// r240: Authorization-family residuals after redact2 (main) and
// redact4 Digest (staging r238, not duplicated here): blob
// schemes (NTLM/Negotiate/Kerberos/SSWS/Splunk/Bot) under
// Authorization/*-Authenticate headers, and signature-class
// params (AWS SigV4 credential/signature, Hawk mac, OAuth
// oauth_signature, HTTP Signatures signature=). Probe-verified
// leaking on main c779f27f; innocent pairs byte-identical.
// All values obviously fake.

func TestRedactSecretsAuthBlob240(t *testing.T) {
	cases := []struct{ name, input, want string }{
		{"ntlm_type3",
			`Authorization: NTLM TlRMTVNTUAADAAAAGAAYAHYAAAAYABgAigAAAAAAAABYAAAAEAQQBGAFAAUgBHAEUAVABBAAAAAA==`,
			`Authorization: NTLM [REDACTED]`},
		{"negotiate_spnego_slash",
			`Authorization: Negotiate YIIGCAYGKwYBBQUCoIIG/TCCBv2gMDAuBgkqhkiG9xIBAgIGCSqGSIb3EgECAgYJKoZIhvcSAQICAwQBAQAA`,
			`Authorization: Negotiate [REDACTED]`},
		{"proxy_authenticate_negotiate",
			`Proxy-Authenticate: Negotiate YIIGCAYGKwYBBQUCoIIG/TCCBv2gMDAuBgkqhkiG9xIBAg==`,
			`Proxy-Authenticate: Negotiate [REDACTED]`},
		{"kerberos",
			`Authorization: Kerberos YIIE2AYGKwYBBQUCoIIEyTCCBMmgJDAiBgkqhkiG9xIBAgIGCSqGSIb3EgECAg==`,
			`Authorization: Kerberos [REDACTED]`},
		{"splunk_uuid",
			`Authorization: Splunk 12345678-1234-1234-1234-123456789012`,
			`Authorization: Splunk [REDACTED]`},
		{"ssws_short",
			`Authorization: SSWS 00u1a2b3c4d5e6f7g8h9`,
			`Authorization: SSWS [REDACTED]`},
		{"bot_dotted",
			`Authorization: Bot MTIz456789012345678.Gabcde.abcdefghijklmnopqrstuvwxyz0123456789ABC`,
			`Authorization: Bot [REDACTED]`},
		{"json_ntlm",
			`{"authorization": "NTLM TlRMTVNTUAADAAAAGAAYAHYAAAAYABgAigAAAAAAAABYAAAAEAQQBGAFAAUgBHAEUAVABBAAAAAA=="}`,
			`{"authorization": "NTLM [REDACTED]"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := RedactSecrets(tc.input); got != tc.want {
				t.Errorf("RedactSecrets(%q)\n got %q\nwant %q", tc.input, got, tc.want)
			}
			if n := len(ScanSecrets(tc.input)); n != 1 {
				t.Errorf("ScanSecrets(%q) = %d findings, want 1: %v", tc.input, n, ScanSecrets(tc.input))
			}
		})
	}
}

func TestRedactSecretsAuthParams240(t *testing.T) {
	cases := []struct {
		name, input, want string
		findings          int
	}{
		{"aws_sigv4_lowercase",
			`authorization: aws4-hmac-sha256 credential=AKIDEXAMPLE12345678/20261217/us-east-1/s3/aws4_request, signedheaders=host, signature=0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef`,
			// Scheme-name mangling by the r236 bare-token leg is
			// pre-existing; credential id + signature now redacted,
			// scope tail kept.
			`authorization: [REDACTED] credential=[REDACTED]/20261217/us-east-1/s3/aws4_request, signedheaders=host, signature=[REDACTED]`,
			3},
		{"hawk_mac",
			`Authorization: Hawk id="dh37fgj492je", ts="1353832234", nonce="j4h3g2", mac="6R4rV5iE+NPoym+WwjeHzjAGXU="`,
			`Authorization: Hawk id="dh37fgj492je", ts="1353832234", nonce="j4h3g2", mac="[REDACTED]"`,
			1},
		{"oauth_signature",
			`Authorization: OAuth oauth_consumer_key="dpf43f3p2l4k3l03", oauth_signature="tR3%2BTy81lMeYAr%2FFid0kMTYa%2FWM%3D", oauth_signature_method="HMAC-SHA1", oauth_version="1.0"`,
			`Authorization: OAuth [REDACTED]"dpf43f3p2l4k3l03", oauth_signature="[REDACTED]", oauth_signature_method="HMAC-SHA1", oauth_version="1.0"`,
			3},
		{"signature_header",
			`Signature: keyId="rsa-key-1",algorithm="rsa-sha256",headers="(request-target) host date",signature="base64sigvalue0123456789ABCDEF+/xyz=="`,
			`Signature: keyId="rsa-key-1",algorithm="rsa-sha256",headers="(request-target) host date",signature="[REDACTED]"`,
			1},
		{"authorization_signature_params",
			`Authorization: Signature keyId="k1", signature="aGVsbG8td29ybGQtc2lnbmF0dXJl"`,
			`Authorization: Signature keyId="k1", signature="[REDACTED]"`,
			1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := RedactSecrets(tc.input); got != tc.want {
				t.Errorf("RedactSecrets(%q)\n got %q\nwant %q", tc.input, got, tc.want)
			}
			if n := len(ScanSecrets(tc.input)); n != tc.findings {
				t.Errorf("ScanSecrets(%q) = %d findings, want %d: %v", tc.input, n, tc.findings, ScanSecrets(tc.input))
			}
		})
	}
}

func TestRedactSecretsAuthInnocent240(t *testing.T) {
	cases := []string{
		`Authorization: required for this endpoint`,
		`Authorization: Negotiate with the server first`,
		`Authorization: Kerberos authentication is required here`,
		`Authorization: Negotiate internationalization support`,
		`Authorization: Bot commands list follows`,
		`Authorization: Bot well-known-commands-here`,
		`Authorization: Basic training materials are ready`,
		`WWW-Authenticate: Negotiate`,
		`WWW-Authenticate: NTLM`,
		`Signature: required on delivery`,
		`signature="0123456789abcdef" in prose about fields`,
		`The mac="aabbccddeeff" field is documented`,
		`Authorization: Digest realm="example", algorithm=MD5, qop="auth"`,
	}
	for _, input := range cases {
		if got := RedactSecrets(input); got != input {
			t.Errorf("RedactSecrets(%q) = %q, want byte-identical", input, got)
		}
		if n := len(ScanSecrets(input)); n != 0 {
			t.Errorf("ScanSecrets(%q) = %d findings, want 0: %v", input, n, ScanSecrets(input))
		}
	}
}
