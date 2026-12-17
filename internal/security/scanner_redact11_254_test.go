package security

import "testing"

// r254: secret-redaction residuals after redact10 (main
// 6ad07885): twins of the r249 program-anchored legs that the
// r249 census missed (curl -u basic auth vs -U proxy, sshpass
// flag vs SSHPASS=, rar vs 7z, podman/helm/twine login vs
// docker), plus mysql -p glued, ldap -w, smbclient -U user%pass,
// doctl -t, plink -pw, nuget -ApiKey, snyk auth positional,
// mc alias set positional secret, and empty-user URL creds
// (redis://:pass@host; urlCredsRe required a non-empty user).
// Census/root-cause note muse-notes/redact11-254-rootcause.md
// on staging upgrade before code. All values fake.

func TestRedactSecretsProgramCLITwins254(t *testing.T) {
	cases := []struct {
		name, in, want string
		findings       int
	}{
		{"curl_u_userpass",
			"curl -u irfan:hunter2secret https://example.com/api",
			"curl -u irfan:[REDACTED] https://example.com/api", 1},
		{"curl_user_long",
			"curl --user irfan:hunter2secret https://example.com",
			"curl --user irfan:[REDACTED] https://example.com", 1},
		{"curl_user_eq",
			"curl --user=irfan:hunter2secret https://example.com",
			"curl --user=irfan:[REDACTED] https://example.com", 1},
		{"sshpass_p_space",
			"sshpass -p hunter2secret ssh irfan@host",
			"sshpass -p [REDACTED] ssh irfan@host", 1},
		{"sshpass_p_glued",
			"sshpass -phunter2secret ssh irfan@host",
			"sshpass -p[REDACTED] ssh irfan@host", 1},
		{"mysql_p_glued",
			`mysql -u root -phunter2secret -e "select 1"`,
			`mysql -u root -p[REDACTED] -e "select 1"`, 1},
		{"mysqldump_p_glued",
			"mysqldump -u root -phunter2secret appdb > dump.sql",
			"mysqldump -u root -p[REDACTED] appdb > dump.sql", 1},
		{"redis_empty_user_url",
			"redis-cli -u redis://:hunter2secret@cache.example.com:6379 ping",
			"redis-cli -u redis://:[REDACTED]@cache.example.com:6379 ping", 1},
		{"rediss_empty_user_url",
			"rediss://:hunter2secret@cache.example.com:6380/0",
			"rediss://:[REDACTED]@cache.example.com:6380/0", 1},
		{"ldapsearch_w",
			`ldapsearch -x -w hunter2secret -D "cn=admin,dc=example,dc=com"`,
			`ldapsearch -x -w [REDACTED] -D "cn=admin,dc=example,dc=com"`, 1},
		{"ldapmodify_w_quoted",
			`ldapmodify -x -w "correct horse battery" -f change.ldif`,
			`ldapmodify -x -w "[REDACTED]" -f change.ldif`, 1},
		{"smbclient_U_percent",
			"smbclient //server/share -U irfan%hunter2secret",
			"smbclient //server/share -U irfan%[REDACTED]", 1},
		{"rar_p_glued",
			"rar a -phunter2secret archive.rar file.txt",
			"rar a -p[REDACTED] archive.rar file.txt", 1},
		{"unrar_p_glued",
			"unrar x -phunter2secret archive.rar",
			"unrar x -p[REDACTED] archive.rar", 1},
		{"podman_login_p",
			"podman login -u irfan -p hunter2secret registry.example.com",
			"podman login -u irfan -p [REDACTED] registry.example.com", 1},
		{"nerdctl_login_p",
			"nerdctl login -p hunter2secret registry.example.com",
			"nerdctl login -p [REDACTED] registry.example.com", 1},
		{"helm_registry_login_p",
			"helm registry login registry.example.com -u irfan -p hunter2secret",
			"helm registry login registry.example.com -u irfan -p [REDACTED]", 1},
		{"twine_upload_p",
			"twine upload -u irfan -p hunter2secret dist/*",
			"twine upload -u irfan -p [REDACTED] dist/*", 1},
		{"doctl_auth_init_t",
			"doctl auth init -t hunter2secretToken",
			"doctl auth init -t [REDACTED]", 1},
		{"doctl_access_token",
			"doctl auth init --access-token hunter2secretToken",
			"doctl auth init --access-token [REDACTED]", 1},
		{"plink_pw",
			"plink -pw hunter2secret irfan@host",
			"plink -pw [REDACTED] irfan@host", 1},
		{"nuget_apikey",
			"nuget push pkg.nupkg -ApiKey hunter2secretKey",
			"nuget push pkg.nupkg -ApiKey [REDACTED]", 1},
		{"snyk_auth_positional",
			"snyk auth hunter2secretToken",
			"snyk auth [REDACTED]", 1},
		{"mc_alias_set_secret",
			"mc alias set myminio https://minio.example.com AKIAEXAMPLE hunter2secretKey",
			"mc alias set myminio https://minio.example.com AKIAEXAMPLE [REDACTED]", 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := RedactSecrets(tc.in); got != tc.want {
				t.Errorf("RedactSecrets(%q) = %q, want %q", tc.in, got, tc.want)
			}
			if got := len(ScanSecrets(tc.in)); got != tc.findings {
				t.Errorf("ScanSecrets(%q) findings = %d, want %d", tc.in, got, tc.findings)
			}
			if got := RedactSecrets(tc.want); got != tc.want {
				t.Errorf("not idempotent: RedactSecrets(%q) = %q", tc.want, got)
			}
		})
	}
}

func TestRedactSecretsProgramCLITwins254Innocents(t *testing.T) {
	innocents := []string{
		"curl -u irfan https://example.com",
		"curl --user irfan https://example.com",
		"curl -u irfan:abc https://example.com",
		"sshpass -f /home/irfan/.pwfile ssh irfan@host",
		"sshpass -e ssh irfan@host",
		`mysql -u root -p -e "select 1"`,
		"mysql -u root -P 3306 appdb",
		"https://example.com:8080/@irfan",
		"ssh://git@github.com/x/y.git",
		"redis-cli -u redis://cache.example.com:6379 ping",
		"ldapsearch -x -W -D cn=admin,dc=example,dc=com",
		"ldapsearch -x -y /home/irfan/.ldappw -b dc=example,dc=com",
		"smbclient //server/share -U irfan",
		"rar a archive.rar file.txt",
		"rar a -p archive.rar file.txt",
		"podman login registry.example.com",
		"podman login -u irfan registry.example.com",
		"helm registry login registry.example.com",
		"twine upload dist/*",
		"doctl auth list",
		"plink irfan@host",
		"nuget push pkg.nupkg",
		"snyk auth",
		"snyk test",
		"mc alias ls",
		"mc alias set myminio https://minio.example.com",
		"sshpass -p required ssh irfan@host",
		"mkdir -p /tmp/build/output",
		"ssh -p 2222 irfan@example.com",
	}
	for _, in := range innocents {
		if got := RedactSecrets(in); got != in {
			t.Errorf("innocent changed: RedactSecrets(%q) = %q", in, got)
		}
		if got := len(ScanSecrets(in)); got != 0 {
			t.Errorf("innocent findings: ScanSecrets(%q) = %d, want 0", in, got)
		}
	}
}
