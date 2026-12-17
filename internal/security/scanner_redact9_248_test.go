package security

import "testing"

// r248: secret-redaction residuals after redact8 (main
// 204fbfed): bare session=/sid= assignments, pgpass lines,
// sshpass/mysql-glued/curl -u password forms, JSON
// \u-escaped credential keys, PEM BEGIN without END.
// Census/root-cause note on staging upgrade before code.
// All values fake. Pure-alpha mfa. tail <84 remains the
// identifier tradeoff and is deliberately not claimed here.

func TestRedactSecretsSessionSid248(t *testing.T) {
	cases := []struct {
		name, in, want string
		findings       int
	}{
		{"session_eq", "session=abc123def456ghi789", "session=[REDACTED]", 1},
		{"sid_eq", "sid=abc123def456ghi789", "sid=[REDACTED]", 1},
		{"session_colon", "session: abc123def456ghi789", "session: [REDACTED]", 1},
		{"session_json", `{"session":"abc123def456ghi789"}`, `{"session":"[REDACTED]"}`, 1},
		{"my_session", "my_session=abc123def456ghi789", "my_session=[REDACTED]", 1},
		{"session_single_quoted", "session='abc123def456'", "session='[REDACTED]'", 1},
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

func TestRedactSecretsPgpass248(t *testing.T) {
	cases := []struct {
		name, in, want string
		findings       int
	}{
		{"basic", "localhost:5432:mydb:myuser:s3cr3tP4ssw0rd",
			"localhost:5432:mydb:myuser:[REDACTED]", 1},
		{"wildcard", "*:*:*:*:s3cr3tP4ssw0rd", "*:*:*:*:[REDACTED]", 1},
		{"escaped_colon", `db.example.com:5432:app:svc:p\:a\:ssw0rd99`,
			`db.example.com:5432:app:svc:[REDACTED]`, 1},
		{"ip_host", "127.0.0.1:5432:app:svc:s3cr3tP4ssw0rd",
			"127.0.0.1:5432:app:svc:[REDACTED]", 1},
		{"in_file", "# comment\nlocalhost:5432:mydb:myuser:s3cr3tP4ssw0rd\nother:5432:db2:user2:an0therPass99\n",
			"# comment\nlocalhost:5432:mydb:myuser:[REDACTED]\nother:5432:db2:user2:[REDACTED]\n", 2},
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

func TestRedactSecretsCLIPasswordForms248(t *testing.T) {
	cases := []struct {
		name, in, want string
		findings       int
	}{
		{"sshpass_space_sq", "sshpass -p 'hunter2secret' ssh user@host",
			"sshpass -p '[REDACTED]' ssh user@host", 1},
		{"sshpass_glued", "sshpass -phunter2secret ssh user@host",
			"sshpass -p[REDACTED] ssh user@host", 1},
		{"sshpass_space_dq", `sshpass -p "hunter2secret" ssh user@host`,
			`sshpass -p "[REDACTED]" ssh user@host`, 1},
		{"sshpass_verbose", "sshpass -v -p hunter2secret ssh user@host",
			"sshpass -v -p [REDACTED] ssh user@host", 1},
		{"mysql_glued", "mysql -u root -phunter2secret mydb",
			"mysql -u root -p[REDACTED] mydb", 1},
		{"mysqldump_glued", "mysqldump -u root -phunter2secret mydb > dump.sql",
			"mysqldump -u root -p[REDACTED] mydb > dump.sql", 1},
		{"curl_u", "curl -u admin:hunter2secret https://example.com",
			"curl -u admin:[REDACTED] https://example.com", 1},
		{"curl_u_quoted", `curl -u "admin:hunter2secret" https://example.com`,
			`curl -u "admin:[REDACTED]" https://example.com`, 1},
		{"curl_user", "curl --user admin:hunter2secret https://example.com",
			"curl --user admin:[REDACTED] https://example.com", 1},
		{"curl_user_eq", "curl --user=admin:hunter2secret https://example.com",
			"curl --user=admin:[REDACTED] https://example.com", 1},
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

func TestRedactSecretsJSONUnicodeKeys248(t *testing.T) {
	cases := []struct {
		name, in, want string
		findings       int
	}{
		{"password_mid", `{"pass\u0077ord":"hunter2secret"}`,
			`{"pass\u0077ord":"[REDACTED]"}`, 1},
		{"password_first", `{"\u0070assword":"hunter2secret"}`,
			`{"\u0070assword":"[REDACTED]"}`, 1},
		{"api_key_underscore", `{"api\u005fkey":"abcd1234efgh5678"}`,
			`{"api\u005fkey":"[REDACTED]"}`, 1},
		{"token_mid", `{"tok\u0065n":"abcd1234efgh5678"}`,
			`{"tok\u0065n":"[REDACTED]"}`, 1},
		{"session_escaped", `{"sess\u0069on":"abc123def456ghi789"}`,
			`{"sess\u0069on":"[REDACTED]"}`, 1},
		{"with_innocent_sibling", `{"user\u006eame":"irfanahmed","pass\u0077ord":"hunter2secret"}`,
			`{"user\u006eame":"irfanahmed","pass\u0077ord":"[REDACTED]"}`, 1},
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

func TestRedactSecretsTruncatedPEM248(t *testing.T) {
	cases := []struct {
		name, in, want string
		findings       int
	}{
		{"truncated",
			"-----BEGIN RSA PRIVATE KEY-----\nMIIEowIBAAKCAQEA7a9f3k2m8xQpLzR4tYwVbN6cHdS1eFgJ5kLmNoPqRsTuVwXyZ0123456789abcd\nEFghIJklMNopQRstUVwxYZ0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnop\n",
			"[REDACTED]\n", 1},
		{"truncated_prose_after",
			"-----BEGIN PRIVATE KEY-----\nMIIEowIBAAKCAQEA7a9f3k2m8xQpLzR4tYwVbN6cHdS1eFgJ5kLmNoPqRsTuVwXyZ0123456789abcd\nsome following prose line here\n",
			"[REDACTED]\nsome following prose line here\n", 1},
		{"truncated_short_tail",
			"-----BEGIN PRIVATE KEY-----\nMIIEowIBAAKCAQEA7a9f3k2m8xQpLzR4tYwVbN6cHdS1eFgJ5kLmNoPqRsTuVwXyZ0123456789abcd\nAb3dEf7h\n",
			"[REDACTED]\n", 1},
		{"complete_still_one",
			"-----BEGIN RSA PRIVATE KEY-----\nMIIEowIBAAKCAQEA7a9f3k2m8xQpLz\n-----END RSA PRIVATE KEY-----\n",
			"[REDACTED]\n", 1},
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

func TestRedactSecretsInnocents248(t *testing.T) {
	cases := []string{
		"session=42",
		"sessions=12345",
		"sid: the kid next door",
		"session: morning-workout",
		"session: 2026-12-17",
		"consider=12345678",
		"localhost:8080:/var/log/app",
		"12:30:45:meeting:notes",
		"fe80:0:0:0:1ff:fe23:4567:890a",
		"ssh -p 2222 user@host",
		"ls -p /tmp",
		"mysql -u root -p mydb",
		"sshpass -e ssh user@host",
		"curl -u admin https://example.com",
		"curl -u admin:x https://example.com",
		"docker run -u 1000:1000 alpine",
		`{"user\u006eame":"irfanahmed"}`,
		`{"max\u005ftokens":12345}`,
		"-----BEGIN CERTIFICATE-----\nMIIBszCCAVmgAwIBAgIUabc123\n-----END CERTIFICATE-----\n",
		"-----BEGIN PRIVATE KEY----- is how a key starts\n",
		"mfa.enabledForAllUsersInProductionEnvironmentNow",
	}
	for _, in := range cases {
		if got := RedactSecrets(in); got != in {
			t.Fatalf("RedactSecrets(%q) = %q, want byte-identical", in, got)
		}
		if got := ScanSecrets(in); len(got) != 0 {
			t.Fatalf("ScanSecrets(%q) = %v, want 0 findings", in, got)
		}
	}
}
