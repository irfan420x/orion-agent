package security

import "testing"

// r249: secret-redaction residuals after redact8 (main
// 34a4abc5; redact9 pending on staging, no overlap):
// program-anchored CLI password flags whose meaning exists
// only per-program (gpg --passphrase, zip/unzip -P, 7z -p
// glued, docker login -p, redis-cli -a/--pass, keytool/
// jarsigner -storepass/-keypass, ssh-keygen -P/-N, htpasswd
// -b positional, curl --proxy-user/-U user:pass), the
// SSHPASS= assignment (no separator/camel boundary for
// assignmentRe), and Ansible Vault blocks. Census/root-cause
// note muse-notes/redact10-249-rootcause.md on staging
// upgrade before code. All values fake.

func TestRedactSecretsProgramCLIFlags249(t *testing.T) {
	cases := []struct {
		name, in, want string
		findings       int
	}{
		{"gpg_passphrase_space",
			"gpg --batch --passphrase hunter2secret -c file.txt",
			"gpg --batch --passphrase [REDACTED] -c file.txt", 1},
		{"gpg_passphrase_eq",
			"gpg --passphrase=hunter2secret -c file.txt",
			"gpg --passphrase=[REDACTED] -c file.txt", 1},
		{"gpg_passphrase_quoted",
			`gpg --passphrase "correct horse battery" -c file.txt`,
			`gpg --passphrase "[REDACTED]" -c file.txt`, 1},
		{"gpg2_passphrase",
			"gpg2 --passphrase hunter2secret -d file.gpg",
			"gpg2 --passphrase [REDACTED] -d file.gpg", 1},
		{"zip_P_space",
			"zip -P hunter2secret archive.zip file.txt",
			"zip -P [REDACTED] archive.zip file.txt", 1},
		{"zip_P_glued",
			"zip -Phunter2secret archive.zip file.txt",
			"zip -P[REDACTED] archive.zip file.txt", 1},
		{"unzip_P_space",
			"unzip -P hunter2secret archive.zip",
			"unzip -P [REDACTED] archive.zip", 1},
		{"sevenz_p_glued",
			"7z a -phunter2secret archive.7z file.txt",
			"7z a -p[REDACTED] archive.7z file.txt", 1},
		{"docker_login_p",
			"docker login -u irfan -p hunter2secret registry.example.com",
			"docker login -u irfan -p [REDACTED] registry.example.com", 1},
		{"docker_login_p_first",
			"docker login -p hunter2secret -u irfan",
			"docker login -p [REDACTED] -u irfan", 1},
		{"redis_cli_a",
			"redis-cli -a hunter2secret ping",
			"redis-cli -a [REDACTED] ping", 1},
		{"redis_cli_pass_space",
			"redis-cli --user irfan --pass hunter2secret ping",
			"redis-cli --user irfan --pass [REDACTED] ping", 1},
		{"redis_cli_pass_eq",
			"redis-cli --pass=hunter2secret ping",
			"redis-cli --pass=[REDACTED] ping", 1},
		{"keytool_store_key_pass",
			"keytool -genkeypair -storepass hunter2secret -keypass othersecret99 -alias app",
			"keytool -genkeypair -storepass [REDACTED] -keypass [REDACTED] -alias app", 2},
		{"jarsigner_storepass",
			"jarsigner -storepass hunter2secret app.jar mykey",
			"jarsigner -storepass [REDACTED] app.jar mykey", 1},
		{"ssh_keygen_P",
			"ssh-keygen -t ed25519 -P hunter2secret -f ~/.ssh/id_test",
			"ssh-keygen -t ed25519 -P [REDACTED] -f ~/.ssh/id_test", 1},
		{"ssh_keygen_change_P_N",
			"ssh-keygen -p -P oldpass123 -N hunter2secret -f ~/.ssh/id_test",
			"ssh-keygen -p -P [REDACTED] -N [REDACTED] -f ~/.ssh/id_test", 2},
		{"htpasswd_b",
			"htpasswd -b /etc/apache2/.htpasswd irfan hunter2secret",
			"htpasswd -b /etc/apache2/.htpasswd irfan [REDACTED]", 1},
		{"htpasswd_nb",
			"htpasswd -nb irfan hunter2secret",
			"htpasswd -nb irfan [REDACTED]", 1},
		{"curl_proxy_user",
			"curl --proxy-user irfan:hunter2secret https://example.com",
			"curl --proxy-user irfan:[REDACTED] https://example.com", 1},
		{"curl_proxy_user_eq",
			"curl --proxy-user=irfan:hunter2secret https://example.com",
			"curl --proxy-user=irfan:[REDACTED] https://example.com", 1},
		{"curl_U",
			"curl -U irfan:hunter2secret -x http://proxy:8080 https://example.com",
			"curl -U irfan:[REDACTED] -x http://proxy:8080 https://example.com", 1},
		{"sshpass_env",
			"export SSHPASS=hunter2secret",
			"export SSHPASS=[REDACTED]", 1},
		{"sshpass_yaml",
			"SSHPASS: hunter2secret",
			"SSHPASS: [REDACTED]", 1},
		{"ansible_vault",
			"$ANSIBLE_VAULT;1.1;AES256\n6138643964393966623230303738386331653835663436646232396439376439663236313562336439\n66336438653964343964393065393838393865646630633065323134353935613663376462323936",
			"$ANSIBLE_VAULT;1.1;AES256\n[REDACTED]", 1},
		{"ansible_vault_id",
			"$ANSIBLE_VAULT;1.2;AES256;prod\n6138643964393966623230303738386331653835663436646232396439376439663236313562336439",
			"$ANSIBLE_VAULT;1.2;AES256;prod\n[REDACTED]", 1},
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

func TestRedactSecretsProgramCLIFlags249Innocents(t *testing.T) {
	innocents := []string{
		"gpg --passphrase-fd 0 -c file.txt",
		"gpg --passphrase-file /home/irfan/.gnupg/pass.txt -c file.txt",
		"gpg --passphrase required for this key",
		"zip -r archive.zip dir",
		"unzip -l archive.zip",
		"7z a -p archive.7z file.txt",
		"7z x archive.7z",
		"docker login registry.example.com",
		"docker login -u irfan registry.example.com",
		"docker ps -a",
		"redis-cli -h localhost ping",
		"redis-cli --user irfan ping",
		"curl --proxy-user irfan https://example.com",
		"curl --proxy-user irfan:abc https://example.com",
		"ssh-keygen -t ed25519 -f ~/.ssh/id_test",
		"ssh-keygen -p -f ~/.ssh/id_test",
		`ssh-keygen -N "" -f ~/.ssh/id_test`,
		"htpasswd /etc/apache2/.htpasswd irfan",
		"htpasswd -n irfan",
		"keytool -list -keystore ~/.keystore",
		"SSHPASS_FILE=/home/irfan/.sshpass",
		"$ANSIBLE_VAULT;1.1;AES256 is the vault header format",
		"the password policy requires rotation every 90 days",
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
