package security

import (
	"strings"
	"testing"
)

// r236: the r228 trio (api_keys array, Discord mfa., camelCase
// keys) is closed on main (secres2). Next verified residual in
// the same seam: transport/connection-string shapes — non-HTTP
// DSN userinfo, Authorization Token/ApiKey/bare, Cookie pairs.
// All values obviously fake.

func TestRedactSecretsDSNUserinfo236(t *testing.T) {
	cases := []struct{ name, input, secret string }{
		{"postgres", "DATABASE_URL=postgres://appuser:opaquefakevalue1@db.internal:5432/app", "opaquefakevalue1"},
		{"mongodb_srv", "mongodb+srv://appuser:opaquefakevalue1@cluster.example.net/db", "opaquefakevalue1"},
		{"redis", "redis://default:opaquefakevalue1@cache.internal:6379/0", "opaquefakevalue1"},
		{"amqp", "amqp://guest:opaquefakevalue1@mq.internal/vhost", "opaquefakevalue1"},
		{"mysql", "mysql://root:opaquefakevalue1@localhost/app", "opaquefakevalue1"},
		{"ftp", "ftp://user:opaquefakevalue1@files.example.com/pub", "opaquefakevalue1"},
		{"https_still", "https://user:opaquefakevalue1@example.com/x", "opaquefakevalue1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := RedactSecrets(tc.input)
			if strings.Contains(got, tc.secret) || !strings.Contains(got, Redacted+"@") {
				t.Errorf("RedactSecrets(%q) = %q, DSN password survived or structure lost", tc.input, got)
			}
			found := false
			for _, f := range ScanSecrets(tc.input) {
				if f.Type == "url_password" {
					found = true
				}
			}
			if !found {
				t.Errorf("ScanSecrets(%q) has no url_password finding: %v", tc.input, ScanSecrets(tc.input))
			}
		})
	}
}

func TestRedactSecretsAuthorization236(t *testing.T) {
	cases := []struct{ name, input, secret string }{
		{"token_scheme", "Authorization: Token opaquefakevalue123456", "opaquefakevalue123456"},
		{"apikey_scheme", "Authorization: ApiKey opaquefakevalue123456", "opaquefakevalue123456"},
		{"api_key_scheme", "authorization: API-Key opaquefakevalue123456", "opaquefakevalue123456"},
		{"bare", "Authorization: opaquefakevalue123456", "opaquefakevalue123456"},
		{"json", `{"authorization": "Token opaquefakevalue123456"}`, "opaquefakevalue123456"},
		{"long_alpha_bare", "Authorization: opaquefakevalueonlyalpha", "opaquefakevalueonlyalpha"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := RedactSecrets(tc.input)
			if strings.Contains(got, tc.secret) || !strings.Contains(got, Redacted) {
				t.Errorf("RedactSecrets(%q) = %q, credential survived", tc.input, got)
			}
			if n := len(ScanSecrets(tc.input)); n != 1 {
				t.Errorf("ScanSecrets(%q) = %d findings, want 1: %v", tc.input, n, ScanSecrets(tc.input))
			}
		})
	}
	// Scheme word and header name survive.
	if got := RedactSecrets("Authorization: Token opaquefakevalue123456"); got != "Authorization: Token "+Redacted {
		t.Errorf("structure damaged: %q", got)
	}
	// Bearer stays exactly one finding (no double-report).
	if n := len(ScanSecrets("Authorization: Bearer opaquefakevalue123456")); n != 1 {
		t.Errorf("bearer findings = %d, want 1", n)
	}
}

func TestRedactSecretsCookie236(t *testing.T) {
	input := "Cookie: sessionid=opaquefakevalue123456; csrftoken=opaquefakevalue654321; theme=dark"
	got := RedactSecrets(input)
	for _, s := range []string{"opaquefakevalue123456", "opaquefakevalue654321"} {
		if strings.Contains(got, s) {
			t.Errorf("cookie secret %q survived: %q", s, got)
		}
	}
	if !strings.Contains(got, "theme=dark") || strings.Count(got, Redacted) != 2 {
		t.Errorf("innocent cookie/structure damaged: %q", got)
	}
	if n := len(ScanSecrets(input)); n != 2 {
		t.Errorf("ScanSecrets cookie = %d findings, want 2: %v", n, ScanSecrets(input))
	}

	set := "Set-Cookie: session=opaquefakevalue123456; Path=/; HttpOnly; SameSite=Lax"
	got = RedactSecrets(set)
	if strings.Contains(got, "opaquefakevalue123456") ||
		!strings.Contains(got, "Path=/; HttpOnly; SameSite=Lax") {
		t.Errorf("Set-Cookie redaction/attributes damaged: %q", got)
	}

	for _, in := range []string{
		"Cookie: connect.sid=s%3Aopaquefakevalue123456.signaturepart; theme=dark",
		"Cookie: PHPSESSID=opaquefakevalue123456; JSESSIONID=opaquefakevalue654321",
		"session_id=opaquefakevalue123456",
		"sessionid: opaquefakevalue123456",
	} {
		if got := RedactSecrets(in); strings.Contains(got, "opaquefakevalue") {
			t.Errorf("RedactSecrets(%q) = %q, session value survived", in, got)
		}
	}
}

func TestRedactSecretsInnocents236(t *testing.T) {
	innocents := []string{
		"see https://example.com/docs/page for details",
		"https://example.com:8080/@username",
		"git clone ssh://git@github.com/example/repo.git",
		"postgres://db.internal:5432/app",
		"Authorization: required",
		"authorization: none",
		"Authorization: authentication",
		"Authorization: enabled for administrators",
		"Cookie: theme=dark; lang=en; cart_items=3",
		"Set-Cookie: theme=dark; Path=/; Max-Age=3600",
		"session_count=42 total_sessions=100",
		"the session_id column is indexed",
	}
	for _, in := range innocents {
		if got := RedactSecrets(in); got != in {
			t.Errorf("innocent changed:\n in: %q\nout: %q", in, got)
		}
		if n := len(ScanSecrets(in)); n != 0 {
			t.Errorf("ScanSecrets(%q) = %d findings, want 0: %v", in, n, ScanSecrets(in))
		}
	}
}
