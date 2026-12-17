package security

import (
	"strings"
	"testing"
)

// r239: snake/bare pass+pwd final-component keys leaked whole
// (assignmentRe allowlist had password|passwd but not pass|pwd).
func TestRedactSecretsSnakePass239(t *testing.T) {
	leaks := []struct{ name, in, want string }{
		{"db_pass_eq", "db_pass=hunter2secret", "db_pass=[REDACTED]"},
		{"db_pass_colon", "db_pass: hunter2secret", "db_pass: [REDACTED]"},
		{"db_pass_json", `{"db_pass":"hunter2secret"}`, `{"db_pass":"[REDACTED]"}`},
		{"mysql_pass", "mysql_pass=hunter2secret", "mysql_pass=[REDACTED]"},
		{"user_pass_space", "user_pass = hunter2secret", "user_pass = [REDACTED]"},
		{"bare_pass", "pass=hunter2secret", "pass=[REDACTED]"},
		{"bare_pwd", "pwd=hunter2secret", "pwd=[REDACTED]"},
		{"db_pwd", "db_pwd=hunter2secret", "db_pwd=[REDACTED]"},
		{"passwd_still_whole", "db_passwd=hunter2secret", "db_passwd=[REDACTED]"},
	}
	for _, tc := range leaks {
		t.Run(tc.name, func(t *testing.T) {
			if got := RedactSecrets(tc.in); got != tc.want {
				t.Errorf("RedactSecrets(%q) = %q, want %q", tc.in, got, tc.want)
			}
			if strings.Contains(RedactSecrets(tc.in), "hunter2secret") {
				t.Errorf("secret survives in %q", tc.in)
			}
			if len(ScanSecrets(tc.in)) == 0 {
				t.Errorf("ScanSecrets(%q) = no findings", tc.in)
			}
		})
	}
	innocents := []string{
		"compass=northwest", "bypass=enabled", "pass_rate=0.95",
		"passing_grade=60", "password_hint: first pet",
		"the pass: is narrow", "test pass: 42 failed: 0",
	}
	for _, in := range innocents {
		if got := RedactSecrets(in); got != in {
			t.Errorf("innocent %q changed to %q", in, got)
		}
		if n := len(ScanSecrets(in)); n != 0 {
			t.Errorf("innocent %q scan findings = %d", in, n)
		}
	}
}
