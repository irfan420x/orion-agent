// Package security — secret scanner.
//
// RedactSecrets replaces detected secrets with "[REDACTED]"; ScanSecrets
// reports one Finding per distinct secret value found. The scanner never
// executes anything and never logs or stores the secret values it finds —
// findings carry only the secret type and the literal "[REDACTED]" marker.
package security

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// Redacted is the placeholder substituted for every detected secret.
const Redacted = "[REDACTED]"

// Finding describes one distinct secret value found by ScanSecrets.
// Redacted is always the literal "[REDACTED]" marker — the real secret
// value is never retained.
type Finding struct {
	Type     string
	Redacted string
}

var (
	// Private-key blocks first: they can span lines and may contain
	// material that other patterns would match inside them.
	privateKeyRe = regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY(?: BLOCK)?-----.*?-----END [A-Z ]*PRIVATE KEY(?: BLOCK)?-----`) // BLOCK: PGP form (r238)
	// Truncated private-key block (r248): BEGIN with no END
	// (log cut, partial paste). The header survived and body
	// lines were redacted only incidentally by the generic
	// leg, so a short final line leaked whole and ScanSecrets
	// never reported private_key. Guard: newline after the
	// header, optional PEM header lines (Proc-Type: ...),
	// then base64 body — first line 20+ charset, later lines
	// 8+ (short tail). Prose after BEGIN and CERTIFICATE
	// blocks never match; a complete block is claimed by
	// privateKeyRe first (containment dedup in ScanSecrets).
	privateKeyTruncRe = regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY(?: BLOCK)?-----[ \t]*\r?\n(?:[A-Za-z][A-Za-z0-9-]*: [^\n]*\n)*\r?\n?[A-Za-z0-9+/=]{20,}(?:\r?\n[A-Za-z0-9+/=]{8,})*`)

	// Anthropic keys must be matched before OpenAI keys: "sk-ant-..."
	// would otherwise also match the generic "sk-" pattern.
	anthropicRe = regexp.MustCompile(`sk-ant-[A-Za-z0-9_-]{8,}`)
	// OpenAI keys include hyphens/underscores after the prefix:
	// "sk-proj-...", "sk-svcacct-...", "sk-test...". The character class
	// must therefore admit "-" and "_", not just alphanumerics.
	openAIRe = regexp.MustCompile(`sk-[A-Za-z0-9_-]{8,}`)
	// Groq keys are "gsk_" plus alphanumerics. A lowercase+digits
	// tail slips past the generic high-entropy guard (which
	// requires an uppercase letter), and the JSON form
	// {"api_key":"gsk_..."} slips past assignmentRe (no quote
	// allowed before its colon), so Groq needs its own detector
	// like the other prefixed provider keys. Hyphens/underscores
	// are admitted for future key shapes, as with OpenAI.
	groqRe   = regexp.MustCompile(`gsk_[A-Za-z0-9_-]{8,}`)
	stripeRe = regexp.MustCompile(`(?i)(?:sk|rk)_(?:live|test)_[A-Za-z0-9]{8,}`)
	slackRe  = regexp.MustCompile(`xox[baprse]-[A-Za-z0-9-]{10,}`)
	// Slack incoming-webhook URLs: the whole path after /services/
	// is the secret.
	slackWebhookRe = regexp.MustCompile(`(https://hooks\.slack\.com/services/)[A-Za-z0-9_-]+/[A-Za-z0-9_-]+/[A-Za-z0-9_-]{16,}`)
	githubRe       = regexp.MustCompile(`(?:ghp_|gho_|ghu_|ghs_|ghr_)[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}`)
	awsRe          = regexp.MustCompile(`(?:AKIA|ASIA)[0-9A-Z]{16}`)
	// Telegram bot tokens are 8-10 digits, a colon, then a token of
	// (currently) 35 characters. The tail is a length range with an
	// open upper end, not an exact length, so future token shapes
	// are not rejected.
	telegramRe = regexp.MustCompile(`\b\d{8,10}:[A-Za-z0-9_-]{30,}\b`)
	bearerRe   = regexp.MustCompile(`(?i)Bearer\s+[A-Za-z0-9._~-]{8,}`)
	basicRe    = regexp.MustCompile(`(?i)Basic\s+[A-Za-z0-9+/]{8,}={0,2}`)
	// Bare JWTs: header is always base64url of {"alg":...}, so it starts
	// with "eyJ"; each segment must be long enough to avoid matching
	// ordinary dotted words.
	jwtRe = regexp.MustCompile(`eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}`)
	// Credentials embedded in a URL: group 1 is "scheme://user:" (kept),
	// group 2 is the password (redacted). Any scheme (r236): DB/cache/
	// queue DSNs (postgres://, mongodb+srv://, redis://, amqp://) carry
	// the same userinfo password as https and leaked whole when the
	// scheme was https?-only. FP guard unchanged: a userinfo colon and
	// "@" are required, so port URLs (https://host:8080/@user) and
	// password-less ssh://git@host stay byte-identical. The user
	// may be empty (r849: redis://:pass@host leaked whole when a
	// non-empty user was required); the colon+"@" requirement
	// still excludes port URLs and password-less userinfo.
	urlCredsRe = regexp.MustCompile(`(?i)([a-z][a-z0-9+.-]*://(?:[^\s/@:]+)?:)([^\s/@]+)@`)

	// Discord bot tokens: three base64url segments
	// (24-28 . 6 . 27-38). No prefix identifies them, and each
	// segment alone falls under the generic-token floor, so the
	// dotted shape itself is the detector (P1-4, r228). Strict
	// segment lengths keep versions, hostnames and short dotted
	// ids untouched; listed after jwtRe so a JWT-shaped value is
	// reported as jwt, not discord. User (MFA) tokens are the
	// second shape (r232): "mfa." plus 84 base64url characters
	// (open upper end, as with telegramRe). r241 lowers the
	// regex floor to 40: a shorter-than-84 tail (truncated or
	// variant shape) still redacts when qualifiesDiscordMatch
	// sees a digit or -/_ in the tail; a pure-alpha tail under
	// 84 stays byte-identical (config-path identifier shape,
	// e.g. mfa.enabledForAllUsers...). The generic
	// high-entropy leg catches a mixed-case+digit tail by
	// accident, but a tail without that mix leaked whole and
	// ScanSecrets never reported the discord type.
	discordRe = regexp.MustCompile(`\b(?:[A-Za-z0-9_-]{24,28}\.[A-Za-z0-9_-]{6}\.[A-Za-z0-9_-]{27,38}|mfa\.[A-Za-z0-9_-]{40,})\b`)

	// Provider-prefixed tokens (r238): GitLab PATs, Shopify
	// access tokens, Discord webhook URLs (group 1 kept, token
	// redacted, as with Slack webhooks), and Unix crypt
	// password hashes (md5/sha256/sha512/apr1/bcrypt full span;
	// the generic-token leg only ate the tail, leaving
	// prefix+salt).
	gitlabRe         = regexp.MustCompile(`glpat-[A-Za-z0-9_-]{20,}`)
	shopifyRe        = regexp.MustCompile(`shp(?:at|ss|ca|pa)_[A-Fa-f0-9]{32,}`)
	discordWebhookRe = regexp.MustCompile(`(https://discord(?:app)?\.com/api/webhooks/\d+/)[A-Za-z0-9_-]{20,}`)
	cryptRe          = regexp.MustCompile(`\$(?:apr1|1|5|6)\$(?:rounds=\d+\$)?[A-Za-z0-9./]{1,16}\$[A-Za-z0-9./]{16,}|\$2[aby]\$\d{2}\$[A-Za-z0-9./]{53}|\$y\$[A-Za-z0-9./]+\$[A-Za-z0-9./]{1,64}\$[A-Za-z0-9./]{16,}|\$7\$[A-Za-z0-9./]+\$[A-Za-z0-9./]{16,}|\$argon2(?:id|i|d)\$(?:v=\d+\$)?m=\d+,t=\d+,p=\d+\$[A-Za-z0-9+/]{8,}={0,2}\$[A-Za-z0-9+/]{16,}={0,2}`)

	// Provider-prefixed tokens (r244): exact prefix plus a
	// length floor is the FP guard, as with gitlab/shopify
	// (r238). These leaked whole when the tail was lower-case,
	// hex or dot-segmented, slipping the generic leg's
	// upper+lower+digit guard. Open upper ends, as with
	// telegramRe. Short/prose forms (npm_install, hf_model,
	// xai-grok-...) stay byte-identical.
	sendgridRe      = regexp.MustCompile(`\bSG\.[A-Za-z0-9_-]{22,}\.[A-Za-z0-9_-]{43,}`)
	digitalOceanRe  = regexp.MustCompile(`\bdop_v[12]_[a-f0-9]{64,}`)
	stripeWebhookRe = regexp.MustCompile(`\bwhsec_[A-Za-z0-9]{24,}`)
	npmTokenRe      = regexp.MustCompile(`\bnpm_[A-Za-z0-9]{36,}`)
	huggingFaceRe   = regexp.MustCompile(`\bhf_[A-Za-z0-9]{30,}`)
	xaiRe           = regexp.MustCompile(`\bxai-[A-Za-z0-9]{40,}`)
	dockerPatRe     = regexp.MustCompile(`\bdckr_pat_[A-Za-z0-9_-]{20,}`)
	supabaseRe      = regexp.MustCompile(`\bsbp_[a-f0-9]{40,}`)
	ageKeyRe        = regexp.MustCompile(`\bAGE-SECRET-KEY-1[QPZRY9X8GF2TVDW0S3JN54KHCE6MUA7L]{58,}`)
	vaultTokenRe    = regexp.MustCompile(`\bhv[bs]\.[A-Za-z0-9_-]{24,}`)
	mailgunRe       = regexp.MustCompile(`\bkey-[a-f0-9]{32,}`)

	// Digest auth (r238): header name, separator and scheme in
	// groups 1-2 (kept), the name=value parameter list in
	// group 3. Only response/nonce/cnonce/opaque values are
	// redacted (redactDigestParams); realm/username/uri/qop/
	// algorithm stay byte-identical, and a bare response=
	// outside a Digest header never matches.
	digestRe      = regexp.MustCompile(`(?i)\b((?:Proxy-)?Authorization|WWW-Authenticate)(["']?\s*[:=]\s*["']?Digest\s+)((?:[a-z][a-z0-9_-]*=(?:"[^"\n]*"|[^\s,]+)(?:\s*,\s*)?)+)`)
	digestParamRe = regexp.MustCompile(`(?i)\b(response|nonce|cnonce|opaque)=("[^"\n]{4,}"|[^\s,]{4,})`)

	// CLI flag space form (r238): --password <v>, --api-key <v>
	// (the --token=<v> form already matches assignmentRe).
	// Exact credential flag names are the FP guard
	// (--max-tokens/--token-budget never match); the value must
	// be quoted 4+ or unquoted 8+, not a following flag, and
	// not prose (qualifiesCLIFlagValue stopwords:
	// "--password required" stays byte-identical).
	cliFlagRe = regexp.MustCompile(`(?i)(--(?:password|passwd|api[_-]?key|access[_-]?key|client[_-]?secret|auth[_-]?token|private[_-]?key|secret|token)[ \t]+)("[^"\n]{4,}"|'[^'\n]{4,}'|[^\s'"]{8,})`)

	// netrc (r238): machine/default + login + password, space
	// separated. Group 1 kept, group 2 the password.
	netrcRe = regexp.MustCompile(`(?i)\b((?:machine\s+\S+|default)\s+login\s+\S+\s+password\s+)(\S{4,})`)

	// Docker config auth (r238): {"auth":"<base64>"} — "auth"
	// is deliberately absent from assignmentRe (prose FP), so
	// this leg requires JSON form plus a base64-looking value
	// (qualifiesDockerAuth: digit, '+'/'/' or '=' padding;
	// {"auth":"required"} stays byte-identical).
	dockerAuthRe = regexp.MustCompile(`("auth"\s*:\s*")([A-Za-z0-9+/]{8,}={0,2})(")`)

	// npmrc (r238): _authToken=<v> — the leading underscore
	// defeats assignmentRe's word-boundary camel leg.
	npmrcRe = regexp.MustCompile(`(?i)(_authToken\s*=\s*)([^\s'"]{4,})`)

	// Bare session/sid assignment (r248): session=<id>, sid=<id>
	// leaked whole (assignmentRe has session_id but not bare
	// session/sid). Separate guarded leg, not a widening of
	// assignmentRe: qualifiesSessionValue requires 8+ with a
	// digit, so session=42, session: morning-workout and
	// session: 2026-12-17 stay byte-identical. Final-component
	// guard as with assignmentRe (sessions=, consider= never
	// match; session_id= stays with assignmentRe).
	sessionAssignRe = regexp.MustCompile(`(?i)\b((?:[a-z0-9]+[_-])*(?:session|sid))(["']?\s*[:=]\s*)("[^"\n]{8,}"|'[^'\n]{8,}'|[A-Za-z0-9._~+/=-]{8,})`)

	// pgpass (r248): host:port:db:user:password whole-line
	// form leaked (netrc leg is the space form). Group 1 is
	// the start/whitespace prefix, group 2 host..user: kept,
	// group 3 the password, group 4 the trailing space/EOL.
	// Guards: exactly five fields, port digits-or-*, host
	// *-or-letter/dot-bearing (12:30:45:meeting:notes stays),
	// password 4+ with no unescaped colon and a space/EOL
	// after it (IPv6 stays; pgpass spec requires escaping
	// colons in the password, so p\:a\:ss still redacts).
	pgpassRe = regexp.MustCompile(`(?m)(^|[ \t])((?:\*|[A-Za-z0-9.-]*[A-Za-z.][A-Za-z0-9.-]*):(?:\*|\d{1,5}):(?:\*|[^:\s]+):(?:\*|[^:\s]+):)((?:\\.|[^:\\\s]){4,})([ \t\r]|$)`)

	// CLI password forms (r248): sshpass -p <v> / -p<v>,
	// mysql-family glued -p<v>, and -u/--user user:pass all
	// leaked whole. Program-anchored where -p is ambiguous
	// (ssh -p is a port, ls -p a flag; mysql -p <word> space
	// form is prompt+dbname and stays byte-identical).
	// qualifiesCLIFlagValue stopwords apply to sshpass;
	// mysql/curl values must carry a letter, so a numeric
	// port/uid:gid stays byte-identical.
	sshpassRe   = regexp.MustCompile(`(?i)\b(sshpass(?:[ \t]+-\w+)*[ \t]+-p(?:[ \t]+|))("[^"\n]{4,}"|'[^'\n]{4,}'|[^\s'"]{4,})`)
	mysqlPassRe = regexp.MustCompile(`(?i)\b((?:mysql|mariadb|mysqldump|mysqladmin)\b[^\n]*?[ \t]-p)([^\s'"]{4,})`)
	curlUserRe  = regexp.MustCompile(`(^|[ \t])(-u[ \t]*|--user(?:=|[ \t]+))("?)([^\s:'"]+):([^\s'"]{4,})`)

	// JSON string pair (r248): used only when the raw key
	// carries a \u escape ({"pass\u0077ord":"..."} leaked —
	// assignmentRe sees the escape, never the decoded key).
	// redactJSONUnicodeKeys decodes and judges the key;
	// plain keys stay with the assignment leg.
	jsonPairRe = regexp.MustCompile(`"((?:\\.|[^"\\])*)"\s*:\s*"((?:\\.|[^"\\])*)"`)

	// Program-anchored CLI password flags (r249): short flags
	// whose meaning exists only per-program, plus distinctive
	// long flags absent from cliFlagRe. Group 1 kept, group 2
	// the value (quoted 4+ or unquoted 4+; qualifiesCLIFlagValue
	// stopword guard, so "--passphrase required" and
	// "zip -P password" stay byte-identical). Anchors are the
	// FP guard: scp -P <port>, ssh -p <port>, mkdir -p <dir>
	// never match. 7z is glued-only (-p <archive> is the
	// prompt form). ssh-keygen -P and -N are separate regexes
	// so a change-passphrase command redacts both values.
	// htpasswd only with b in the flag cluster (batch mode;
	// interactive htpasswd <file> <user> stays), -n+b shape
	// (no file) before the file shape, whose cluster must not
	// contain n. curl --proxy-user/-U keep the user, redact
	// only the password after the colon.
	cliProgramRes = []struct {
		markers []string
		re      *regexp.Regexp
	}{
		{[]string{"passphrase", "storepass", "keypass"}, regexp.MustCompile(`(?i)((?:--passphrase|-(?:storepass|keypass))(?:=|[ \t]+))("[^"\n]{4,}"|'[^'\n]{4,}'|[^\s'"]{4,})`)},
		{[]string{"zip"}, regexp.MustCompile(`(\b(?:un)?zip\b[^\n]*?[ \t]-[A-Za-z]*P[ \t]*)("[^"\n]{4,}"|'[^'\n]{4,}'|[^\s'"]{4,})`)},
		{[]string{"7z"}, regexp.MustCompile(`(\b7z[ar]?\b[^\n]*?[ \t]-p)([^\s'"]{4,})`)},
		{[]string{"docker"}, regexp.MustCompile(`(\bdocker[ \t]+login\b[^\n]*?[ \t]-p[ \t]*)("[^"\n]{4,}"|'[^'\n]{4,}'|[^\s'"]{4,})`)},
		{[]string{"redis-cli"}, regexp.MustCompile(`(\bredis-cli\b[^\n]*?(?:[ \t]-a[ \t]*|[ \t]--pass(?:=|[ \t]+)))("[^"\n]{4,}"|'[^'\n]{4,}'|[^\s'"]{4,})`)},
		{[]string{"ssh-keygen"}, regexp.MustCompile(`(\bssh-keygen\b[^\n]*?[ \t]-P[ \t]*)("[^"\n]{4,}"|'[^'\n]{4,}'|[^\s'"]{4,})`)},
		{[]string{"ssh-keygen"}, regexp.MustCompile(`(\bssh-keygen\b[^\n]*?[ \t]-N[ \t]*)("[^"\n]{4,}"|'[^'\n]{4,}'|[^\s'"]{4,})`)},
		{[]string{"htpasswd"}, regexp.MustCompile(`(\bhtpasswd\b[ \t]+-[A-Za-z]*(?:n[A-Za-z]*b|b[A-Za-z]*n)[A-Za-z]*[ \t]+\S+[ \t]+)("[^"\n]{4,}"|'[^'\n]{4,}'|[^\s'"]{4,})`)},
		{[]string{"htpasswd"}, regexp.MustCompile(`(\bhtpasswd\b[ \t]+-[A-Za-mo-z]*b[A-Za-mo-z]*[ \t]+\S+[ \t]+\S+[ \t]+)("[^"\n]{4,}"|'[^'\n]{4,}'|[^\s'"]{4,})`)},
		{[]string{"proxy-user"}, regexp.MustCompile(`(?i)(--proxy-user(?:=|[ \t]+)["']?[^\s:'"]+:)([^\s'"]{4,})`)},
		{[]string{"curl"}, regexp.MustCompile(`(\bcurl\b[^\n]*?[ \t]-U[ \t]*["']?[^\s:'"]+:)([^\s'"]{4,})`)},
		{[]string{"sshpass"}, regexp.MustCompile(`(?i)(\bSSHPASS[ \t]*[:=][ \t]*)("[^"\n]{4,}"|'[^'\n]{4,}'|[^\s'"]{4,})`)},
		// Twins of the r249 legs (r254 tests, legs landed r849):
		// ldap -w (capital -W is the prompt form and stays),
		// smbclient -U user%pass, rar/unrar glued -p only (the
		// space form is the prompt), podman/nerdctl/helm/twine
		// login -p (docker's twins), doctl auth init -t /
		// --access-token, plink -pw, nuget -ApiKey, and the
		// positional secrets snyk auth <token> and mc alias set
		// <name> <url> <access> <secret>.
		{[]string{"ldap"}, regexp.MustCompile(`(\bldap(?:search|modify|add|delete|whoami|compare|modrdn|passwd)\b[^\n]*?[ \t]-w[ \t]*)("[^"\n]{4,}"|'[^'\n]{4,}'|[^\s'"]{4,})`)},
		{[]string{"smbclient"}, regexp.MustCompile(`(\bsmbclient\b[^\n]*?[ \t]-U[ \t]*[^\s%'"]+%)([^\s'"]{4,})`)},
		{[]string{"rar"}, regexp.MustCompile(`(\b(?:un)?rar\b[^\n]*?[ \t]-p)([^\s'"]{4,})`)},
		{[]string{"podman", "nerdctl"}, regexp.MustCompile(`(\b(?:podman|nerdctl)[ \t]+login\b[^\n]*?[ \t]-p[ \t]*)("[^"\n]{4,}"|'[^'\n]{4,}'|[^\s'"]{4,})`)},
		{[]string{"helm"}, regexp.MustCompile(`(\bhelm[ \t]+registry[ \t]+login\b[^\n]*?[ \t]-p[ \t]*)("[^"\n]{4,}"|'[^'\n]{4,}'|[^\s'"]{4,})`)},
		{[]string{"twine"}, regexp.MustCompile(`(\btwine[ \t]+upload\b[^\n]*?[ \t]-p[ \t]*)("[^"\n]{4,}"|'[^'\n]{4,}'|[^\s'"]{4,})`)},
		{[]string{"doctl"}, regexp.MustCompile(`(\bdoctl[ \t]+auth[ \t]+init\b[^\n]*?(?:[ \t]-t[ \t]*|[ \t]--access-token(?:=|[ \t]+)))("[^"\n]{4,}"|'[^'\n]{4,}'|[^\s'"]{4,})`)},
		{[]string{"plink"}, regexp.MustCompile(`(\bplink\b[^\n]*?[ \t]-pw[ \t]*)("[^"\n]{4,}"|'[^'\n]{4,}'|[^\s'"]{4,})`)},
		{[]string{"nuget"}, regexp.MustCompile(`(?i)(\bnuget\b[^\n]*?[ \t]-apikey[ \t]*)("[^"\n]{4,}"|'[^'\n]{4,}'|[^\s'"]{4,})`)},
		{[]string{"snyk"}, regexp.MustCompile(`(\bsnyk[ \t]+auth[ \t]+)("[^"\n]{4,}"|'[^'\n]{4,}'|[^\s'"]{4,})`)},
		{[]string{"mc alias"}, regexp.MustCompile(`(\bmc[ \t]+alias[ \t]+set[ \t]+\S+[ \t]+\S+[ \t]+\S+[ \t]+)("[^"\n]{4,}"|'[^'\n]{4,}'|[^\s'"]{4,})`)},
	}

	// Ansible Vault (r249): header kept, hex body redacted
	// whole. The hex-line body requirement is the FP guard:
	// prose naming the header format stays byte-identical.
	ansibleVaultRe = regexp.MustCompile(`(\$ANSIBLE_VAULT;\d+\.\d+;AES256(?:;[^\s\n]+)?[ \t]*\n)((?:[ \t]*[0-9a-fA-F]{32,}[ \t]*\n)*[ \t]*[0-9a-fA-F]{32,})`)

	// Generic credential assignments. Group 1 is the key name, group 2 is
	// the separator (kept verbatim), group 3 is the secret value.
	// The (?i) flag makes key names case-insensitive. "auth" is
	// deliberately absent: "auth: <word>" is common prose and would be
	// redacted by mistake. The credential word must be the FINAL
	// component of the key name, optionally preceded by prefix
	// components (telegram_token, client_secret, x-api-key) and
	// optionally quoted (the JSON form {"token":"..."} — P1-4,
	// r228; config.json's own shape). Final-component is the
	// false-positive guard: max_tokens, total_tokens,
	// token_budget and mytoken never match, so usage counters in
	// logs stay byte-identical. Values of 4+ characters are
	// redacted: short passwords are still secrets, and the
	// key/separator context means ordinary prose ("password is
	// hard to remember") never matches, because it has no ":"
	// or "=" separator. The camelCase leg (r232) is
	// case-sensitive on purpose: a capitalised final component
	// (clientSecret, telegramToken, userPassword) is the
	// credential marker, so mytoken stays innocent and
	// maxTokens/totalTokens (plural), tokenBudget and
	// secretQuestion (credential non-final) never match.
	// apiKey/secretKey already match the first leg. The *_key
	// allowlist (r233: encryption/signing/master/session/
	// consumer/license/auth/shared + key) is deliberately not
	// generic *_key: primary_key, foreign_key, sort_key,
	// cache_key and public_key stay byte-identical. The
	// case-insensitive leg covers camelCase encryptionKey.
	// Bare pass/pwd final components (r239): db_pass, mysql_pass,
	// pwd= leaked whole; final-component guard keeps compass,
	// bypass, pass_rate innocent, value floor keeps "pass: 42".
	// Triple-quoted values (r241, Python/TOML shape) match
	// first, multiline included, lazy to the first closing
	// triple; content floor 4 as with single-quoted values.
	// Quoted values (r233) match whole, spaces and backslash
	// escapes included, so a passphrase
	// {"password": "correct horse ..."} does not leak its
	// tail; group 3 keeps the quotes, callers preserve them.
	assignmentRe = regexp.MustCompile(`(?i)\b((?:[a-z0-9]+[_-])*(?:api[_-]?key|apikey|access[_-]?key|secret[_-]?key|private[_-]?key|(?:encryption|signing|master|session|consumer|license|licence|auth|shared)[_-]?key|session[_-]?id|phpsessid|jsessionid|token|password|passwd|pass|pwd|secret)|(?-i:[A-Za-z][A-Za-z0-9]*(?:Token|Secret|Password|Passwd))|(?-i:[A-Z][A-Z0-9]*(?:PASSWORD|PASSWD|SECRET|TOKEN)))(["']?\s*[:=]\s*)("""[\s\S]{4,}?"""|\'\'\'[\s\S]{4,}?\'\'\'|"(?:\\.|[^"\\\n]){4,}"|'(?:\\.|[^'\\\n]){4,}'|[^'"\s]{4,})`)

	// Credential arrays (r232): Orion's own provider-pool shape
	// {"api_keys": ["...", "..."]} (config.go APIKeys), and the
	// same shape under singular/plural/camel credential keys.
	// arrayHeaderRe group 1 is the key, group 2 the separator
	// including "["; the body is found by findFlowArrays, a
	// quote/triple/bracket-aware matching-bracket scan (r246:
	// the old bounded-depth body regex was quote-blind, so a
	// quoted element containing "]" truncated the whole array
	// and nesting past its depth cap leaked later elements).
	// Brackets are required, so scalar counts (api_keys=2,
	// tokens: 12345) never match; counter keys
	// (max_tokens/totalTokens) are skipped by isCounterArrayKey
	// even in array form. Elements are judged by
	// arrayElementSpans under the length/letter guards.
	arrayHeaderRe = regexp.MustCompile(`(?i)\b((?:[a-z0-9]+[_-])*(?:api[_-]?keys?|access[_-]?keys?|secret[_-]?keys?|private[_-]?keys?|(?:encryption|signing|master|session|consumer|license|licence|auth|shared)[_-]?keys?|tokens?|passwords?|passwd|secrets?)|(?-i:[A-Za-z][A-Za-z0-9]*(?:Tokens?|Secrets?|Passwords?|Passwd)))((?:["']?\s*:\s*(?:(?:&[A-Za-z0-9_-]+|!!?[A-Za-z][A-Za-z0-9]*)[ \t]+)?\[|["']?\s*=\s*\[))`)

	// Credential arrays in YAML block form (r233):
	//   api_keys:
	//     - opaque...
	// blockHeaderRe matches one header line (group 1 prefix,
	// group 2 key); the item block is collected by
	// processCredentialBlockArrays (r246: mapping continuation
	// lines, block-scalar and multiline triple-quoted items
	// included, where the old dash-lines-only regex leaked
	// non-credential mapping values whole). Same key set and
	// counter guard as the flow form. Blank/comment lines
	// before or between items (r241) do not end a YAML block
	// sequence; a dedented sibling key line still ends it.
	blockHeaderRe = regexp.MustCompile(`(?i)^([ \t]*(?:-[ \t]+)?)((?:[a-z0-9]+[_-])*(?:api[_-]?keys?|access[_-]?keys?|secret[_-]?keys?|private[_-]?keys?|(?:encryption|signing|master|session|consumer|license|licence|auth|shared)[_-]?keys?|tokens?|passwords?|passwd|secrets?)|(?-i:[A-Za-z][A-Za-z0-9]*(?:Tokens?|Secrets?|Passwords?|Passwd)))["']?[ \t]*:[ \t]*(?:(?:&[A-Za-z0-9_-]+|!!?[A-Za-z][A-Za-z0-9]*)[ \t]*)?(?:#[^\n]*)?$`)

	// YAML block-scalar and anchor/tag credential values
	// (r244): "password: |\n  <v>", "api_key: >-\n  <v>",
	// "password: &a <v>", "password: !!str <v>" leaked whole
	// (the block indicator is under the assignment value
	// floor and indented lines are never scanned; the
	// anchor/tag token itself was redacted instead of the
	// value). Same credential key set as assignmentRe.
	// yamlBlockHeaderRe matches one header line; the
	// indented body is judged by redactYAMLBlockScalars
	// (indent-aware, so a dedented sibling key survives).
	// yamlAnchorRe group 3 is the rest of the line, judged
	// by redactYAMLAnchorValues (quoted/plain/comment).
	yamlBlockHeaderRe = regexp.MustCompile(`(?i)^([ \t]*)(?:-[ \t]+)?["']?(?:(?:[a-z0-9]+[_-])*(?:api[_-]?key|access[_-]?key|secret[_-]?key|private[_-]?key|(?:encryption|signing|master|session|consumer|license|licence|auth|shared)[_-]?key|session[_-]?id|token|password|passwd|pass|pwd|secret)|(?-i:[A-Za-z][A-Za-z0-9]*(?:Token|Secret|Password|Passwd)))["']?[ \t]*:[ \t]*(?:(?:&[A-Za-z0-9_-]+|!!?[A-Za-z][A-Za-z0-9]*)[ \t]+)?[|>](?:[+-][0-9]?|[0-9][+-]?)?[ \t]*(?:#[^\n]*)?$`)
	yamlAnchorRe      = regexp.MustCompile(`(?i)\b((?:(?:[a-z0-9]+[_-])*(?:api[_-]?key|access[_-]?key|secret[_-]?key|private[_-]?key|(?:encryption|signing|master|session|consumer|license|licence|auth|shared)[_-]?key|session[_-]?id|token|password|passwd|pass|pwd|secret)|(?-i:[A-Za-z][A-Za-z0-9]*(?:Token|Secret|Password|Passwd))))(["']?[ \t]*:[ \t]*(?:&[A-Za-z0-9_-]+|!!?[A-Za-z][A-Za-z0-9]*)[ \t]+)([^\n]+)`)

	// Credential XML elements (r235, restored r238: lost in
	// redact2 promotion to main 38856bca): <apiKey>...</apiKey>,
	// <ns:password type="plain">...</ns:password>, CDATA and
	// multiline passphrase forms. XML config/SOAP dumps have
	// no ':'/'=' separator, so the assignment leg never sees
	// the value. Group 1 is the full tag name (namespace
	// included), group 2 the attributes plus '>', group 3 the
	// element text, group 4 the closing tag name. RE2 has no
	// backreferences, so callers compare groups 1 and 4
	// exactly (XML names are case-sensitive) and apply the
	// same counter guard as the array legs, so
	// <total_tokens>12345</total_tokens> stays byte-identical.
	// Same credential key set as the array leg; nested
	// elements never match as content (only the inner
	// credential element does).
	xmlElementRe = regexp.MustCompile(`(?i)<((?:[a-z_][a-z0-9_.-]*:)?(?:(?:[a-z0-9]+[_-])*(?:api[_-]?keys?|access[_-]?keys?|secret[_-]?keys?|private[_-]?keys?|(?:encryption|signing|master|session|consumer|license|licence|auth|shared)[_-]?keys?|tokens?|passwords?|passwd|secrets?)|(?-i:[A-Za-z][A-Za-z0-9]*(?:Tokens?|Secrets?|Passwords?|Passwd))))((?:\s[^>]*)?>)((?:<!\[CDATA\[[\s\S]*?\]\]>|[^<])*)</([A-Za-z_][A-Za-z0-9_.:-]*)>`)

	// Credentials carried in a URL query/fragment parameter
	// (F-24): ?api_key=..., &access_token=..., #access_token=...
	// (OAuth implicit flow), ?key=..., ?sig=... . Group 1 is the
	// delimiter, exact parameter name and "=" (kept); group 2 is
	// the value (redacted), terminated by the next parameter or
	// by whitespace/quote/bracket so innocent neighbouring
	// parameters survive. A trailing "#fragment" is consumed
	// with the value: fragments can themselves carry credentials
	// or sensitive state, and the egress-card hygiene contract
	// treats them as non-displayable. Exact-name matching with "=" adjacency
	// is the false-positive guard: ?monkey=, ?keyboard=,
	// ?author=, ?signal= and ?tokenize= never match, and a
	// credential-less URL is left byte-identical. The ";" delimiter
	// also covers path parameters (;jsessionid=...) and the
	// HTML-escaped form (&amp;api_key=...).
	urlQueryCredRe = regexp.MustCompile(`(?i)([?&#;](?:x[_-])?(?:api[_-]?key|access[_-]?token|auth[_-]?token|refresh[_-]?token|id[_-]?token|client[_-]?secret|private[_-]?key|session[_-]?key|access[_-]?key|session[_-]?id|jsessionid|credentials?|authorization|password|passwd|signature|token|secret|auth|sig|key)=)([^&;\s'"<>]+)`)

	// Authorization header, non-Bearer/Basic schemes and bare
	// form (r236): "Authorization: Token <v>", "ApiKey <v>", or a
	// bare token. Bearer/Basic have their own legs above and run
	// first ([REDACTED] cannot re-match this token class).
	// Group 1 is header name, separator, optional opening quote
	// and scheme (kept); group 2 is the token. The guard in
	// qualifiesAuthToken keeps prose ("Authorization: required",
	// ": authentication") byte-identical. Digest params are
	// the r238 leg; blob schemes/signature params are r240.
	authHeaderRe = regexp.MustCompile(`(?i)\b(Authorization["']?\s*[:=]\s*["']?(?:(?:Token|ApiKey|API-Key|HMAC|OAuth|JWT|Signature)\s+)?)([A-Za-z0-9._~+/=-]{8,})`)

	// Cookie / Set-Cookie header (r236): group 1 is the header
	// name and separator, group 2 the pair list to end of line
	// (or closing quote in JSON form). Pairs are scanned by
	// redactCookiePairs; only credential-named cookies
	// (session/token/auth/csrf-class) lose their value, so
	// theme/lang and Set-Cookie attributes stay byte-identical.
	cookieHeaderRe = regexp.MustCompile(`(?i)\b((?:Set-)?Cookie["']?\s*[:=]\s*["']?)([^\n\r"]*)`)

	// Authorization blob schemes (r240): NTLM/Negotiate
	// (SPNEGO)/Kerberos carry a base64 blob, SSWS/Splunk/Bot a
	// bare token, under Authorization or the *-Authenticate
	// challenge headers. authHeaderRe's scheme allowlist does
	// not claim them and the generic leg needs a 32+ mixed-case
	// run with no "/", so all-upper NTLM, slash-bearing SPNEGO,
	// UUID and short tokens leaked whole. Group 1 is header,
	// separator and scheme (kept); group 2 is the blob.
	// qualifiesAuthBlob keeps long innocent words
	// ("Negotiate internationalization") byte-identical.
	// Digest params are the r238 leg, not claimed here.
	authBlobRe = regexp.MustCompile(`(?i)\b((?:(?:Proxy-)?Authorization|WWW-Authenticate|Proxy-Authenticate)["']?\s*[:=]\s*["']?(?:NTLM|Negotiate|Kerberos|SSWS|Splunk|Bot)\s+)([A-Za-z0-9._~+/=-]{16,})`)

	// Signature-class auth params (r240): AWS SigV4
	// credential=/signature=, Hawk mac=, OAuth
	// oauth_signature= and HTTP-Signatures signature= inside
	// an Authorization/Signature header line. None of these
	// names is a credential key for assignmentRe, and a
	// lower-hex signature slips the generic leg, so they
	// leaked whole. Group 1 is header and separator (kept),
	// group 2 the rest of the line, scanned by
	// redactAuthParams. The Signature header requires ":"
	// so prose signature="..." stays byte-identical;
	// oauth_signature_method= never matches (the "=" must
	// follow the param name directly).
	authParamHeaderRe = regexp.MustCompile(`(?i)\b((?:(?:Proxy-)?Authorization["']?\s*[:=]|Signature["']?\s*:)\s*["']?)([^\n\r]*)`)
	authParamRe       = regexp.MustCompile(`(?i)\b(oauth_signature|signature|mac|credential)(\s*=\s*)("[^"\n]{8,}"|[^,\s"';]{8,})`)

	// Generic high-entropy tokens: a long run of token characters.
	// Matching is deliberately conservative and the guard in
	// looksLikeHighEntropyToken does the real work: the run must mix
	// upper- and lowercase letters and digits, so hex digests (git
	// SHAs), UUIDs and ordinary long words are never matched. The
	// guard also skips runs that are a URL path segment (preceded by
	// "/"), so long document IDs in links survive. "/" is excluded
	// from the class so a URL can never merge host and path into one
	// long run; a standard-base64 token containing "/" still matches
	// on either side of the slash.
	genericTokenRe = regexp.MustCompile(`\b[A-Za-z0-9+=_-]{32,}\b`)
)

// secretPattern pairs a finding type with its detector.
type secretPattern struct {
	typ string
	re  *regexp.Regexp
}

var secretPatterns = []secretPattern{
	{"private_key", privateKeyRe},
	{"private_key_trunc", privateKeyTruncRe},
	{"anthropic", anthropicRe},
	{"stripe", stripeRe},
	{"openai", openAIRe},
	{"groq", groqRe},
	{"github", githubRe},
	{"aws", awsRe},
	{"telegram", telegramRe},
	{"slack", slackRe},
	{"bearer", bearerRe},
	{"basic", basicRe},
	{"jwt", jwtRe},
	{"discord", discordRe},
	{"url_password", urlCredsRe},
	{"slack", slackWebhookRe},
	{"gitlab", gitlabRe},
	{"shopify", shopifyRe},
	{"discord", discordWebhookRe},
	{"password_hash", cryptRe},
	{"sendgrid", sendgridRe},
	{"digitalocean", digitalOceanRe},
	{"stripe", stripeWebhookRe},
	{"npm", npmTokenRe},
	{"huggingface", huggingFaceRe},
	{"xai", xaiRe},
	{"docker", dockerPatRe},
	{"supabase", supabaseRe},
	{"age", ageKeyRe},
	{"vault", vaultTokenRe},
	{"mailgun", mailgunRe},
	{"generic_token", genericTokenRe},
}

// looksLikeToken reports whether s looks like a real credential token
// rather than an ordinary English word. Bearer/Basic schemes are common
// prose ("Bearer authentication", "Basic training"), so the token after
// the scheme must be long enough and contain a digit, a base64 /
// punctuation character, or at least two uppercase letters. Random
// tokens essentially always satisfy this; ordinary words do not.
func looksLikeToken(s string) bool {
	if len(s) < 12 {
		return false
	}
	upper := 0
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
			return true
		case r == '+' || r == '/' || r == '=' || r == '.' || r == '_' || r == '-' || r == '~':
			return true
		case r >= 'A' && r <= 'Z':
			upper++
		}
	}
	return upper >= 2
}

// looksLikeHighEntropyToken reports whether s looks like a bare
// high-entropy credential rather than an ordinary long word, hash or
// identifier. It must be long and mix upper- and lowercase letters
// with digits: random tokens essentially always satisfy this, while
// hex digests (no uppercase), UUIDs (no uppercase) and long English
// words (no digits) do not.
func looksLikeHighEntropyToken(s string) bool {
	if len(s) < 32 {
		return false
	}
	var hasUpper, hasLower, hasDigit bool
	for _, r := range s {
		switch {
		case r >= 'A' && r <= 'Z':
			hasUpper = true
		case r >= 'a' && r <= 'z':
			hasLower = true
		case r >= '0' && r <= '9':
			hasDigit = true
		}
	}
	return hasUpper && hasLower && hasDigit
}

// redactGenericTokens redacts bare high-entropy tokens in s. Runs
// that are a URL path segment (preceded by "/") are left alone, so
// long document IDs in links are not redacted.
func redactGenericTokens(s string) string {
	locs := genericTokenRe.FindAllStringIndex(s, -1)
	if len(locs) == 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	last := 0
	for _, loc := range locs {
		m := s[loc[0]:loc[1]]
		if !looksLikeHighEntropyToken(m) || (loc[0] > 0 && s[loc[0]-1] == '/') {
			continue
		}
		b.WriteString(s[last:loc[0]])
		b.WriteString(Redacted)
		last = loc[1]
	}
	b.WriteString(s[last:])
	return b.String()
}

// redactSchemeToken redacts a "Scheme <token>" match: the scheme is
// kept, the token is replaced only when it looks like a real token;
// otherwise the match is returned unchanged (ordinary prose).
func redactSchemeToken(scheme, m string) string {
	if idx := strings.IndexFunc(m, unicode.IsSpace); idx >= 0 {
		if looksLikeToken(strings.TrimSpace(m[idx+1:])) {
			return scheme + " " + Redacted
		}
	}
	return m
}

// qualifiesDiscordMatch applies the r241 mfa-tail guard: the
// known shape is mfa. + 84, which always qualifies; a 40-83
// tail qualifies only with a digit or -/_ (token-shaped), so
// a pure-alpha config-path identifier after mfa. survives.
// Bot-token matches (no mfa. prefix) always qualify.
func qualifiesDiscordMatch(m string) bool {
	tail, ok := strings.CutPrefix(m, "mfa.")
	if !ok || len(tail) >= 84 {
		return true
	}
	return strings.ContainsAny(tail, "0123456789-_")
}

// isCounterArrayKey reports whether an array-assignment key is a
// usage counter (max_tokens, totalTokens, budget_tokens) rather
// than a credential pool. Such keys stay byte-identical even in
// array form (r232 FP guard).
func isCounterArrayKey(key string) bool {
	var norm strings.Builder
	for _, r := range strings.ToLower(key) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			norm.WriteRune(r)
		}
	}
	n := norm.String()
	if !strings.HasSuffix(n, "tokens") {
		return false
	}
	return strings.HasPrefix(n, "max") || strings.HasPrefix(n, "total") ||
		strings.HasPrefix(n, "budget")
}

// qualifiesUnquotedElement reports whether a whole unquoted
// array element (r239: judged on comma/line boundaries, not
// token fragments) looks like a credential rather than a
// count, boolean or short name (r233 FP guard): 8+ characters
// with at least one letter, or (r241) 4-7 characters mixing
// letters and digits (abc123, hunter2 — short passwords in a
// credential pool); pure-alpha short names (alpha, prod) and
// pure counts stay byte-identical. Not a YAML boolean/null
// literal or the redaction marker itself.
func qualifiesUnquotedElement(tok string) bool {
	if len(tok) < 4 {
		return false
	}
	// The [REDACTED] marker itself (with or without its
	// brackets): re-redacting it would double the brackets
	// and ScanSecrets would report a phantom finding.
	if strings.EqualFold(strings.Trim(tok, "[]"), "redacted") {
		return false
	}
	switch strings.ToLower(tok) {
	case "true", "false", "null", "none", "yes", "no", "on", "off":
		return false
	}
	var hasLetter, hasDigit bool
	for i := 0; i < len(tok); i++ {
		switch {
		case tok[i] >= 'a' && tok[i] <= 'z' || tok[i] >= 'A' && tok[i] <= 'Z':
			hasLetter = true
		case tok[i] >= '0' && tok[i] <= '9':
			hasDigit = true
		}
	}
	if len(tok) < 8 {
		return hasLetter && hasDigit
	}
	return hasLetter
}

// elementValueEnd returns the end of the value part of an
// unquoted element: a " #..." suffix is a YAML comment, not
// part of the secret, and is kept verbatim (r239). A "#"
// without a preceding space is part of the value.
func elementValueEnd(elem string) int {
	end := len(elem)
	if i := strings.Index(elem, " #"); i >= 0 {
		end = i
	}
	for end > 0 && (elem[end-1] == ' ' || elem[end-1] == '\t') {
		end--
	}
	return end
}

// quotedSpan scans a quoted string starting at s[i] (a quote),
// honouring backslash escapes (r233: an escaped quote inside
// an element no longer ends it early). It returns the content
// span and the index just past the closing quote.
func quotedSpan(s string, i int) (start, end, next int, ok bool) {
	q := s[i]
	for j := i + 1; j < len(s); j++ {
		if s[j] == '\\' {
			j++
			continue
		}
		if s[j] == q {
			return i + 1, j, j + 1, true
		}
		if s[j] == '\n' {
			break
		}
	}
	return 0, 0, len(s), false
}

// tripleSpan scans a triple-quoted string starting at s[i]
// (r244: array/block elements keep their triple quotes, as
// assignment values do since r241). Returns the content span
// and the index just past the closing triple.
func tripleSpan(s string, i int) (start, end, next int, ok bool) {
	if i+3 > len(s) || (s[i:i+3] != `"""` && s[i:i+3] != "'''") {
		return 0, 0, i, false
	}
	q := s[i : i+3]
	if j := strings.Index(s[i+3:], q); j >= 0 {
		return i + 3, i + 3 + j, i + 3 + j + 3, true
	}
	return 0, 0, len(s), false
}

// isYAMLAnchorToken reports whether an assignment value is a
// YAML anchor/tag/alias token rather than the secret itself
// (r244): "password: &anchor [REDACTED]" must keep the
// anchor, and "password: *shared" is an alias reference, not
// a value. Colon separator only, so an env value that merely
// starts with & or * (password=&hunter2) still redacts.
func isYAMLAnchorToken(sep, value string) bool {
	if !strings.Contains(sep, ":") || len(value) < 2 {
		return false
	}
	switch value[0] {
	case '&', '*':
		for i := 1; i < len(value); i++ {
			c := value[i]
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
				return false
			}
		}
		return true
	case '!':
		return true
	}
	return false
}

// redactYAMLBlockScalars redacts the indented body of a YAML
// block scalar under a credential key (r244), returning the
// rewritten text and the values removed (for ScanSecrets).
// The first non-blank body line sets the content indent;
// blank lines and lines at or past it are body, a dedented
// line (sibling key) ends the block and survives verbatim.
// A header with no indented body is left byte-identical.
func redactYAMLBlockScalars(text string) (string, []string) {
	lines := blockItemLines(text)
	var values []string
	changed := false
	for i := 0; i < len(lines); i++ {
		m := yamlBlockHeaderRe.FindStringSubmatch(strings.TrimRight(lines[i], "\r\n"))
		if m == nil {
			continue
		}
		keyIndent := len(m[1])
		contentIndent := -1
		var body []int
		for j := i + 1; j < len(lines); j++ {
			line := strings.TrimRight(lines[j], "\r\n")
			trimmed := strings.TrimLeft(line, " \t")
			if trimmed == "" {
				if contentIndent >= 0 {
					body = append(body, j)
				}
				continue
			}
			indent := len(line) - len(trimmed)
			if contentIndent < 0 {
				if indent <= keyIndent {
					break
				}
				contentIndent = indent
			}
			if indent < contentIndent {
				break
			}
			body = append(body, j)
		}
		var cores []string
		for _, j := range body {
			core := strings.TrimSpace(lines[j])
			if core != "" && core != Redacted {
				cores = append(cores, core)
			}
		}
		if len(cores) == 0 || len(strings.Join(cores, "\n")) < 4 {
			continue
		}
		values = append(values, strings.Join(cores, "\n"))
		for _, j := range body {
			line := lines[j]
			lead := len(line) - len(strings.TrimLeft(line, " \t"))
			trail := len(line) - len(strings.TrimRight(line, " \t\r\n"))
			if lead+trail >= len(line) {
				continue
			}
			lines[j] = line[:lead] + Redacted + line[len(line)-trail:]
			changed = true
		}
		if len(body) > 0 {
			i = body[len(body)-1]
		}
	}
	if !changed {
		return text, nil
	}
	return strings.Join(lines, ""), values
}

// redactYAMLAnchorValues redacts a credential value carrying
// a YAML anchor or tag (r244): "password: &a <v>" /
// "password: !!str <v>". The anchor/tag is kept; a quoted
// value keeps its quotes, a plain scalar is redacted whole
// (passphrase spaces included) minus a trailing comment or
// flow closers. A block-scalar indicator as the value is
// left to redactYAMLBlockScalars.
func redactYAMLAnchorValues(text string) (string, []string) {
	var values []string
	out := yamlAnchorRe.ReplaceAllStringFunc(text, func(m string) string {
		sub := yamlAnchorRe.FindStringSubmatch(m)
		if len(sub) < 4 {
			return m
		}
		raw := strings.TrimRight(sub[3], " \t\r")
		suffix := sub[3][len(raw):]
		switch raw {
		case "|", ">", "|-", ">-", "|+", ">+":
			return m
		}
		if len(raw) >= 2 && (raw[0] == '"' || raw[0] == '\'') {
			start, end, next, ok := quotedSpan(raw, 0)
			if !ok || end-start < 4 || raw[start:end] == Redacted {
				return m
			}
			values = append(values, raw[start:end])
			return sub[1] + sub[2] + raw[:1] + Redacted + raw[:1] + raw[next:] + suffix
		}
		if i := strings.Index(raw, " #"); i >= 0 {
			suffix = raw[i:] + suffix
			raw = strings.TrimRight(raw[:i], " \t")
		}
		for len(raw) > 0 && strings.IndexByte(",}]", raw[len(raw)-1]) >= 0 {
			suffix = raw[len(raw)-1:] + suffix
			raw = raw[:len(raw)-1]
		}
		if len(raw) < 4 || raw == Redacted {
			return m
		}
		values = append(values, raw)
		return sub[1] + sub[2] + Redacted + suffix
	})
	return out, values
}

// bracketWrapped reports whether elem is one balanced "[...]"
// element (r243): the opening bracket's match is the final
// byte, quote-aware so a "]" inside quotes does not close it.
func bracketWrapped(elem string) bool {
	if len(elem) < 2 || elem[0] != '[' || elem[len(elem)-1] != ']' {
		return false
	}
	depth := 0
	var quote byte
	triple := false
	for i := 0; i < len(elem); i++ {
		c := elem[i]
		if quote != 0 {
			if triple {
				if i+3 <= len(elem) && elem[i:i+3] == strings.Repeat(string(quote), 3) {
					quote, triple = 0, false
					i += 2
				}
			} else if c == '\\' {
				i++
			} else if c == quote || c == '\n' {
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			if quoteOpens(elem, i) {
				quote = c
				if i+3 <= len(elem) && elem[i:i+3] == strings.Repeat(string(c), 3) {
					triple = true
					i += 2
				}
			}
		case '[':
			depth++
		case ']':
			depth--
			if depth == 0 && i != len(elem)-1 {
				return false
			}
		}
	}
	return depth == 0
}

// isMetadataKey reports whether a mapping key inside a
// credential array carries metadata rather than the secret
// itself (r246): {name: production, scope: readonly,
// value: <secret>} keeps name/scope and redacts value.
// Normalised (lowercase alphanumerics) exact match only, so
// value/data/key/auth and unknown keys are still judged.
func isMetadataKey(key string) bool {
	var norm strings.Builder
	for _, r := range strings.ToLower(key) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			norm.WriteRune(r)
		}
	}
	switch norm.String() {
	case "name", "id", "type", "kind", "scope", "provider",
		"model", "enabled", "disabled", "created", "createdat",
		"updated", "updatedat", "expires", "expiresat", "expiry",
		"version", "format", "algorithm", "alg", "region", "env",
		"environment", "label", "description", "owner", "user",
		"username", "account", "project", "role", "status", "url",
		"endpoint", "host", "path", "method", "priority", "weight",
		"limit", "count", "total":
		return true
	}
	return false
}

// isCredentialKeyName reports whether a mapping key is itself
// credential-named (r246), so its value gets the assignment
// floor (4+) instead of the unquoted-element guard:
// {token: alpha} redacts like token: alpha does, while
// {value: alpha} stays under the element guard.
func isCredentialKeyName(key string) bool {
	var norm strings.Builder
	for _, r := range strings.ToLower(key) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			norm.WriteRune(r)
		}
	}
	n := norm.String()
	for _, suffix := range []string{
		"apikey", "apikeys", "accesskey", "secretkey", "privatekey",
		"encryptionkey", "signingkey", "masterkey", "sessionkey",
		"consumerkey", "licensekey", "licencekey", "authkey",
		"sharedkey", "sessionid", "phpsessid", "jsessionid",
		"token", "tokens", "secret", "secrets", "password",
		"passwords", "passwd", "pass", "pwd",
	} {
		if strings.HasSuffix(n, suffix) {
			return true
		}
	}
	return false
}

// quoteOpens reports whether a quote at s[i] opens a quoted
// string rather than sitting inside an unquoted word (r246):
// an apostrophe in "don't12345" must not swallow the closing
// bracket of the surrounding array. A quote after whitespace
// or a structural opener/separator opens; one glued to a
// word character does not.
func quoteOpens(s string, i int) bool {
	if i == 0 {
		return true
	}
	switch s[i-1] {
	case ' ', '\t', '\r', '\n', '[', '{', ',', ':', '=', '(':
		return true
	}
	return false
}

// topLevelSegments splits s on top-level commas (quote/triple
// and brace/bracket-depth aware), returning raw segment bounds.
func topLevelSegments(s string) [][2]int {
	var segs [][2]int
	segStart := 0
	depth := 0
	var quote byte
	triple := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if triple {
				if i+3 <= len(s) && s[i:i+3] == strings.Repeat(string(quote), 3) {
					quote, triple = 0, false
					i += 2
				}
			} else if c == '\\' {
				i++
			} else if c == quote || c == '\n' {
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			if quoteOpens(s, i) {
				quote = c
				if i+3 <= len(s) && s[i:i+3] == strings.Repeat(string(c), 3) {
					triple = true
					i += 2
				}
			}
		case '{', '[':
			depth++
		case '}', ']':
			if depth > 0 {
				depth--
			}
		case ',':
			if depth == 0 {
				segs = append(segs, [2]int{segStart, i})
				segStart = i + 1
			}
		}
	}
	segs = append(segs, [2]int{segStart, len(s)})
	return segs
}

// wrappedBy reports whether elem is one balanced open...close
// element, quote/triple aware so a closer inside quotes does
// not end it (r246, mapping analogue of bracketWrapped).
func wrappedBy(elem string, open, close byte) bool {
	if len(elem) < 2 || elem[0] != open || elem[len(elem)-1] != close {
		return false
	}
	depth := 0
	var quote byte
	triple := false
	for i := 0; i < len(elem); i++ {
		c := elem[i]
		if quote != 0 {
			if triple {
				if i+3 <= len(elem) && elem[i:i+3] == strings.Repeat(string(quote), 3) {
					quote, triple = 0, false
					i += 2
				}
			} else if c == '\\' {
				i++
			} else if c == quote || c == '\n' {
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			if quoteOpens(elem, i) {
				quote = c
				if i+3 <= len(elem) && elem[i:i+3] == strings.Repeat(string(c), 3) {
					triple = true
					i += 2
				}
			}
		case open:
			depth++
		case close:
			depth--
			if depth == 0 && i != len(elem)-1 {
				return false
			}
		}
	}
	return depth == 0
}

// parseMappingEntry parses "key: value" (and, when allowEq,
// "key=value" / JSON-style "key":value) at the start of s,
// returning the unquoted key and the offset of the value.
// A colon only separates when followed by space, end of
// string, or (flow form) a quote/bracket, so a plain scalar
// like "https://host" is not a mapping entry.
func parseMappingEntry(s string, allowEq bool) (string, int, bool) {
	i := 0
	for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
		i++
	}
	if i >= len(s) {
		return "", 0, false
	}
	var key string
	if s[i] == '"' || s[i] == '\'' {
		start, end, next, ok := quotedSpan(s, i)
		if !ok {
			return "", 0, false
		}
		key = s[start:end]
		i = next
		for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i >= len(s) || (s[i] != ':' && !(allowEq && s[i] == '=')) {
			return "", 0, false
		}
		i++
	} else {
		sep := -1
		for j := i; j < len(s); j++ {
			c := s[j]
			if c == ':' {
				if j+1 >= len(s) || s[j+1] == ' ' || s[j+1] == '\t' ||
					allowEq && (s[j+1] == '"' || s[j+1] == '\'' || s[j+1] == '[' || s[j+1] == '{') {
					sep = j
				}
				break
			}
			if allowEq && c == '=' {
				sep = j
				break
			}
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' ||
				c >= '0' && c <= '9' || c == '_' || c == '-' ||
				c == '.' || c == ' ') {
				return "", 0, false
			}
		}
		if sep < 0 {
			return "", 0, false
		}
		key = strings.TrimSpace(s[i:sep])
		if key == "" {
			return "", 0, false
		}
		i = sep + 1
	}
	for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
		i++
	}
	return key, i, true
}

// mappingValueSpans returns the secret spans of one mapping
// value (r246), relative to v (already left-trimmed):
// quoted/triple content, nested array/mapping elements
// recursively, or an unquoted scalar under the element guard
// (assignment floor for credential-named keys). A trailing
// YAML comment is kept verbatim.
func mappingValueSpans(v string, credKey bool) [][2]int {
	if v == "" {
		return nil
	}
	// Anchor/tag value ("&a <v>"): judge the value, keep anchor.
	if strings.HasPrefix(v, "&") || strings.HasPrefix(v, "!") {
		if i := strings.IndexAny(v, " \t"); i >= 0 {
			off := i + 1
			for off < len(v) && (v[off] == ' ' || v[off] == '\t') {
				off++
			}
			var spans [][2]int
			for _, sp := range mappingValueSpans(v[off:], credKey) {
				spans = append(spans, [2]int{off + sp[0], off + sp[1]})
			}
			return spans
		}
	}
	core := v[:elementValueEnd(v)]
	if strings.HasPrefix(core, `"""`) || strings.HasPrefix(core, "'''") {
		start, end, next, ok := tripleSpan(core, 0)
		if ok && strings.TrimSpace(core[next:]) == "" {
			if end-start >= 4 && !strings.EqualFold(strings.Trim(core[start:end], "[]"), "redacted") {
				return [][2]int{{start, end}}
			}
			return nil
		}
	} else if core[0] == '"' || core[0] == '\'' {
		start, end, next, ok := quotedSpan(core, 0)
		if ok && strings.TrimSpace(core[next:]) == "" {
			if end-start >= 4 && !strings.EqualFold(strings.Trim(core[start:end], "[]"), "redacted") {
				return [][2]int{{start, end}}
			}
			return nil
		}
	} else if bracketWrapped(core) {
		var spans [][2]int
		for _, sp := range arrayElementSpans(core[1 : len(core)-1]) {
			spans = append(spans, [2]int{1 + sp[0], 1 + sp[1]})
		}
		return spans
	} else if wrappedBy(core, '{', '}') {
		if spans, ok := mappingElementSpans(core); ok {
			return spans
		}
		return nil
	}
	end := len(core)
	for end > 0 && strings.IndexByte(",}]", core[end-1]) >= 0 {
		end--
	}
	if end < 4 || strings.EqualFold(strings.Trim(core[:end], "[]"), "redacted") {
		return nil
	}
	if credKey || qualifiesUnquotedElement(core[:end]) {
		return [][2]int{{0, end}}
	}
	return nil
}

// mappingElementSpans returns the secret spans of a flow
// mapping element "{name: primary, value: <secret>}" (r246):
// metadata values and keys survive, every other value is
// judged by mappingValueSpans. ok=false when elem is not one
// balanced mapping, so callers keep their fallback.
func mappingElementSpans(elem string) ([][2]int, bool) {
	core := elem[:elementValueEnd(elem)]
	if !wrappedBy(core, '{', '}') {
		return nil, false
	}
	inner := core[1 : len(core)-1]
	var spans [][2]int
	for _, seg := range topLevelSegments(inner) {
		s, e := seg[0], seg[1]
		for s < e && (inner[s] == ' ' || inner[s] == '\t' || inner[s] == '\n' || inner[s] == '\r') {
			s++
		}
		for e > s && (inner[e-1] == ' ' || inner[e-1] == '\t' || inner[e-1] == '\n' || inner[e-1] == '\r') {
			e--
		}
		if s >= e {
			continue
		}
		text := inner[s:e]
		key, valStart, ok := parseMappingEntry(text, true)
		if !ok {
			// Set-like element: judge the whole segment.
			for _, sp := range mappingValueSpans(text, false) {
				spans = append(spans, [2]int{1 + s + sp[0], 1 + s + sp[1]})
			}
			continue
		}
		if isMetadataKey(key) {
			continue
		}
		for _, sp := range mappingValueSpans(text[valStart:], isCredentialKeyName(key)) {
			spans = append(spans, [2]int{1 + s + valStart + sp[0], 1 + s + valStart + sp[1]})
		}
	}
	return spans, true
}

// flowArrayMatch is one credential flow array found by
// findFlowArrays: key, whole span, and body span.
type flowArrayMatch struct {
	key                string
	start, end         int
	bodyStart, bodyEnd int
}

// findFlowArrays locates credential flow arrays by header
// regex plus a quote/triple/bracket-aware matching-bracket
// scan (r246), so quoted "]" and arbitrary nesting depth
// cannot truncate the body. An unclosed array is not a
// match (the assignment leg still sees its first chunk, as
// before). Matches never overlap: an outer array consumes
// any credential header inside its body.
func findFlowArrays(text string) []flowArrayMatch {
	var matches []flowArrayMatch
	lastEnd := 0
	for _, loc := range arrayHeaderRe.FindAllStringSubmatchIndex(text, -1) {
		if len(loc) < 4 || loc[0] < lastEnd {
			continue
		}
		bodyStart := loc[1]
		depth := 1
		var quote byte
		triple := false
		bodyEnd := -1
		for i := bodyStart; i < len(text); i++ {
			c := text[i]
			if quote != 0 {
				if triple {
					if i+3 <= len(text) && text[i:i+3] == strings.Repeat(string(quote), 3) {
						quote, triple = 0, false
						i += 2
					}
				} else if c == '\\' {
					i++
				} else if c == quote || c == '\n' {
					quote = 0
				}
				continue
			}
			switch c {
			case '"', '\'':
				if quoteOpens(text, i) {
					quote = c
					if i+3 <= len(text) && text[i:i+3] == strings.Repeat(string(c), 3) {
						triple = true
						i += 2
					}
				}
			case '[':
				depth++
			case ']':
				depth--
				if depth == 0 {
					bodyEnd = i
				}
			}
			if bodyEnd >= 0 {
				break
			}
		}
		if bodyEnd < 0 {
			continue
		}
		matches = append(matches, flowArrayMatch{
			key: text[loc[2]:loc[3]], start: loc[0], end: bodyEnd + 1,
			bodyStart: bodyStart, bodyEnd: bodyEnd,
		})
		lastEnd = bodyEnd + 1
	}
	return matches
}

// redactFlowArrays redacts each element of every credential
// flow array in text, keeping structure verbatim. Counter
// keys are consumed but left byte-identical.
func redactFlowArrays(text string) string {
	matches := findFlowArrays(text)
	if len(matches) == 0 {
		return text
	}
	var b strings.Builder
	b.Grow(len(text))
	last := 0
	for _, m := range matches {
		b.WriteString(text[last:m.bodyStart])
		if isCounterArrayKey(m.key) {
			b.WriteString(text[m.bodyStart:m.bodyEnd])
		} else {
			b.WriteString(redactArrayBody(text[m.bodyStart:m.bodyEnd]))
		}
		last = m.bodyEnd
	}
	b.WriteString(text[last:])
	return b.String()
}

// arrayElementSpans returns the value spans of elements in an
// array body (r239): the body is split on top-level commas
// (quote/escape and brace/bracket-depth aware) and each whole
// element is judged, so symbols (%, @, !, #...) and plain
// scalars with spaces no longer fragment under the guards.
// Quoted elements of 4+ characters keep their quotes; a
// mapping element ("{name: x, token: y}") keeps the old
// quoted-span behaviour inside it and leaves its unquoted
// values to the assignment leg.
func arrayElementSpans(body string) [][2]int {
	var spans [][2]int
	flush := func(segStart, segEnd int) {
		s, e := segStart, segEnd
		for s < e && (body[s] == ' ' || body[s] == '\t' || body[s] == '\n' || body[s] == '\r') {
			s++
		}
		for e > s && (body[e-1] == ' ' || body[e-1] == '\t' || body[e-1] == '\n' || body[e-1] == '\r') {
			e--
		}
		if s >= e {
			return
		}
		elem := body[s:e]
		switch {
		case bracketWrapped(elem[:elementValueEnd(elem)]):
			// Nested element (r243): judge the inner body
			// recursively so brackets survive; an inner body
			// with no qualifying element (nested innocents,
			// "[REDACTED]") stays byte-identical.
			core := elem[:elementValueEnd(elem)]
			for _, sp := range arrayElementSpans(core[1 : len(core)-1]) {
				spans = append(spans, [2]int{s + 1 + sp[0], s + 1 + sp[1]})
			}
		case strings.HasPrefix(elem, `"""`) || strings.HasPrefix(elem, "'''"):
			start, end, next, ok := tripleSpan(elem, 0)
			if ok && strings.TrimSpace(elem[next:]) == "" {
				if end-start >= 4 && !strings.EqualFold(strings.Trim(elem[start:end], "[]"), "redacted") {
					spans = append(spans, [2]int{s + start, s + end})
				}
			} else if qualifiesUnquotedElement(elem) {
				spans = append(spans, [2]int{s, e})
			}
		case strings.Contains(elem, "{"):
			if mspans, ok := mappingElementSpans(elem); ok {
				for _, sp := range mspans {
					spans = append(spans, [2]int{s + sp[0], s + sp[1]})
				}
				return
			}
			for i := 0; i < len(elem); {
				if elem[i] == '"' || elem[i] == '\'' {
					start, end, next, ok := quotedSpan(elem, i)
					if !ok {
						return
					}
					if end-start >= 4 && !strings.EqualFold(strings.Trim(elem[start:end], "[]"), "redacted") {
						spans = append(spans, [2]int{s + start, s + end})
					}
					i = next
				} else {
					i++
				}
			}
			// Unquoted credential values inside the mapping
			// ("{name: x, token: y}"): span the value here,
			// trimming structural closers, so the assignment
			// leg later sees "[REDACTED]}]" and keeps it
			// instead of consuming the closers into the value.
			for _, idx := range assignmentRe.FindAllStringSubmatchIndex(elem, -1) {
				if len(idx) < 8 || idx[6] < 0 {
					continue
				}
				vs, ve := idx[6], idx[7]
				if elem[vs] == '"' || elem[vs] == '\'' {
					continue // quoted span above covers it
				}
				for ve > vs && strings.IndexByte(",}]", elem[ve-1]) >= 0 {
					ve--
				}
				if ve-vs < 4 || strings.EqualFold(strings.Trim(elem[vs:ve], "[]"), "redacted") {
					continue
				}
				overlap := false
				for _, sp := range spans {
					if s+vs < sp[1] && sp[0] < s+ve {
						overlap = true
					}
				}
				if !overlap {
					spans = append(spans, [2]int{s + vs, s + ve})
				}
			}
		case elem[0] == '"' || elem[0] == '\'':
			start, end, next, ok := quotedSpan(elem, 0)
			if ok && strings.TrimSpace(elem[next:]) == "" {
				if end-start >= 4 && !strings.EqualFold(strings.Trim(elem[start:end], "[]"), "redacted") {
					spans = append(spans, [2]int{s + start, s + end})
				}
			} else if qualifiesUnquotedElement(elem) {
				// Quoted head with a plain tail, or an
				// unterminated quote: the whole element
				// is the value.
				spans = append(spans, [2]int{s, e})
			}
		default:
			if vEnd := elementValueEnd(elem); qualifiesUnquotedElement(elem[:vEnd]) {
				spans = append(spans, [2]int{s, s + vEnd})
			}
		}
	}
	for _, seg := range topLevelSegments(body) {
		flush(seg[0], seg[1])
	}
	slices.SortFunc(spans, func(a, b [2]int) int { return a[0] - b[0] })
	return spans
}

// blockItemSpan returns the value span of one YAML block item
// value (the text after "- "), or ok=false when the item is a
// mapping entry ("- name: x", whose inner credential keys the
// assignment leg handles itself) or fails the element guards.
func blockItemSpan(value string) (int, int, bool) {
	if value == "" {
		return 0, 0, false
	}
	if strings.HasPrefix(value, `"""`) || strings.HasPrefix(value, "'''") {
		start, end, next, ok := tripleSpan(value, 0)
		if ok && strings.TrimSpace(value[next:]) == "" {
			return start, end, end-start >= 4 && !strings.EqualFold(strings.Trim(value[start:end], "[]"), "redacted")
		}
		if qualifiesUnquotedElement(value) {
			return 0, len(value), true
		}
		return 0, 0, false
	}
	if value[0] == '"' || value[0] == '\'' {
		start, end, next, ok := quotedSpan(value, 0)
		if ok && strings.TrimSpace(value[next:]) == "" {
			return start, end, end-start >= 4 && !strings.EqualFold(strings.Trim(value[start:end], "[]"), "redacted")
		}
		if qualifiesUnquotedElement(value) {
			return 0, len(value), true
		}
		return 0, 0, false
	}
	if core := value[:elementValueEnd(value)]; bracketWrapped(core) {
		// Nested block item (r243): "- [nested12345]" redacts
		// the inner element, brackets kept. Several inner
		// spans collapse to the whole item (single-span
		// return); no inner span stays byte-identical.
		inner := arrayElementSpans(core[1 : len(core)-1])
		switch len(inner) {
		case 0:
			return 0, 0, false
		case 1:
			return 1 + inner[0][0], 1 + inner[0][1], true
		default:
			return 0, len(core), true
		}
	}
	if strings.Contains(value, ": ") || strings.HasSuffix(strings.TrimSpace(value), ":") {
		return 0, 0, false
	}
	// Whole item value (r239): plain scalars with spaces and
	// symbol-bearing values are judged whole, minus a YAML
	// trailing comment, which is kept verbatim.
	if vEnd := elementValueEnd(value); qualifiesUnquotedElement(value[:vEnd]) {
		return 0, vEnd, true
	}
	return 0, 0, false
}

// blockItemLines splits block-array item text into lines,
// keeping each line's trailing newline attached.
func blockItemLines(items string) []string {
	var lines []string
	for len(items) > 0 {
		if i := strings.IndexByte(items, '\n'); i >= 0 {
			lines = append(lines, items[:i+1])
			items = items[i+1:]
		} else {
			lines = append(lines, items)
			break
		}
	}
	return lines
}

// blockLineInfo is one physical line with its offset and
// YAML shape (indent, dash item) for the block-array scanner.
type blockLineInfo struct {
	start        int
	raw          string
	text         string
	indent       int
	trimmed      string
	dash         bool
	dashValueCol int
}

func blockLinesOf(text string) []blockLineInfo {
	rawLines := blockItemLines(text)
	lines := make([]blockLineInfo, 0, len(rawLines))
	start := 0
	for _, raw := range rawLines {
		lineText := strings.TrimRight(raw, "\r\n")
		trimmed := strings.TrimLeft(lineText, " \t")
		ln := blockLineInfo{
			start: start, raw: raw, text: lineText,
			indent: len(lineText) - len(trimmed), trimmed: trimmed,
		}
		if trimmed == "-" || strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "-\t") {
			ln.dash = true
			col := ln.indent + 1
			for col < len(lineText) && (lineText[col] == ' ' || lineText[col] == '\t') {
				col++
			}
			ln.dashValueCol = col
		}
		lines = append(lines, ln)
		start += len(raw)
	}
	return lines
}

// unclosedTriple returns the quote byte of a triple-quoted
// string opened but not closed in s, or 0.
func unclosedTriple(s string) byte {
	for len(s) > 0 {
		di := strings.Index(s, `"""`)
		si := strings.Index(s, "'''")
		idx := -1
		switch {
		case di >= 0 && (si < 0 || di < si):
			idx = di
		case si >= 0:
			idx = si
		default:
			return 0
		}
		q := s[idx : idx+3]
		rest := s[idx+3:]
		j := strings.Index(rest, q)
		if j < 0 {
			return s[idx]
		}
		s = rest[j+3:]
	}
	return 0
}

// lineOpensTriple reports the quote byte when a block line's
// value (dash element or mapping value) opens an unclosed
// triple-quoted string (r246). A triple quote buried in a
// plain scalar does not consume following lines.
func lineOpensTriple(ln blockLineInfo) byte {
	entry := ln.trimmed
	if ln.dash {
		entry = strings.TrimRight(ln.text[ln.dashValueCol:], " \t\r")
	}
	if _, valStart, ok := parseMappingEntry(entry, false); ok {
		entry = entry[valStart:]
	}
	if strings.HasPrefix(entry, `"""`) || strings.HasPrefix(entry, "'''") {
		return unclosedTriple(entry)
	}
	return 0
}

// isBlockScalarIndicator reports whether v is a YAML block
// scalar header value ("|", ">-", "&a |+", "!!str >" ...),
// optionally with a trailing comment.
func isBlockScalarIndicator(v string) bool {
	v = strings.TrimSpace(v)
	if i := strings.Index(v, " #"); i >= 0 {
		v = strings.TrimSpace(v[:i])
	}
	if strings.HasPrefix(v, "&") || strings.HasPrefix(v, "!") {
		if i := strings.IndexAny(v, " \t"); i >= 0 {
			v = strings.TrimSpace(v[i+1:])
		} else {
			return false
		}
	}
	if len(v) == 0 || (v[0] != '|' && v[0] != '>') {
		return false
	}
	rest := v[1:]
	if len(rest) > 0 && (rest[0] == '+' || rest[0] == '-') {
		rest = rest[1:]
	}
	if len(rest) > 0 && rest[0] >= '0' && rest[0] <= '9' {
		rest = rest[1:]
	}
	if len(rest) > 0 && (rest[0] == '+' || rest[0] == '-') {
		rest = rest[1:]
	}
	return rest == ""
}

// redactScalarBodyLines spans each non-blank body line core
// of a YAML block scalar (r246 element/entry form, mirroring
// redactYAMLBlockScalars): one joined value for ScanSecrets,
// indent and blank lines kept, already-redacted cores left
// alone so re-redaction is idempotent and finding-free.
func redactScalarBodyLines(lines []blockLineInfo, idxs []int, keyIndent int, spans *[][2]int, values *[]string) {
	var cores []string
	var body []int
	for _, lj := range idxs {
		ln := lines[lj]
		if ln.trimmed == "" || ln.indent <= keyIndent {
			continue
		}
		core := strings.TrimSpace(ln.text)
		if core != Redacted {
			cores = append(cores, core)
			body = append(body, lj)
		}
	}
	if len(cores) == 0 || len(strings.Join(cores, "\n")) < 4 {
		return
	}
	*values = append(*values, strings.Join(cores, "\n"))
	for _, lj := range body {
		ln := lines[lj]
		end := ln.indent + len(strings.TrimRight(ln.trimmed, " \t\r"))
		*spans = append(*spans, [2]int{ln.start + ln.indent, ln.start + end})
	}
}

// processBlockItem judges one YAML block-array item (dash
// line plus its collected continuation lines) under a
// credential array (r246): plain/quoted/flow elements as
// before, mapping entries with non-metadata values, nested
// mapping/dash structure, block-scalar and multiline
// triple-quoted values. Spans are global offsets into text.
func processBlockItem(text string, lines []blockLineInfo, item []int, tripleContent map[int]bool, spans *[][2]int, values *[]string) {
	dashLine := lines[item[0]]
	valueCol := dashLine.dashValueCol
	value := strings.TrimRight(dashLine.text[valueCol:], " \t\r")
	rest := item[1:]
	itemEnd := lines[item[len(item)-1]].start + len(lines[item[len(item)-1]].raw)

	addSpans := func(base int, sps [][2]int) {
		for _, sp := range sps {
			*spans = append(*spans, [2]int{base + sp[0], base + sp[1]})
			*values = append(*values, text[base+sp[0]:base+sp[1]])
		}
	}
	// Block-scalar element: "- |\n    <v>".
	if isBlockScalarIndicator(value) {
		redactScalarBodyLines(lines, rest, dashLine.indent, spans, values)
		return
	}
	// Triple-quoted element, possibly multiline: content
	// span across lines, triple quotes kept, sibling items
	// are separate items and still judged.
	if strings.HasPrefix(value, `"""`) || strings.HasPrefix(value, "'''") {
		base := dashLine.start + valueCol
		itemText := text[base:itemEnd]
		start, end, _, ok := tripleSpan(itemText, 0)
		if !ok {
			start, end = 3, len(strings.TrimRight(itemText, " \t\r\n"))
		}
		if end-start >= 4 && !strings.EqualFold(strings.Trim(itemText[start:end], "[]"), "redacted") {
			*spans = append(*spans, [2]int{base + start, base + end})
			*values = append(*values, itemText[start:end])
		}
		return
	}

	type parent struct {
		indent int
		meta   bool
	}
	var parents []parent
	consumed := make(map[int]bool)
	scalarActive := false
	scalarMeta := false
	scalarKeyIndent := 0
	var scalarBody []int
	flushScalar := func() {
		if scalarActive && !scalarMeta {
			redactScalarBodyLines(lines, scalarBody, scalarKeyIndent, spans, values)
		}
		scalarActive = false
		scalarBody = nil
	}

	for pos, lj := range item {
		ln := lines[lj]
		if consumed[lj] || tripleContent[lj] {
			continue
		}
		if pos > 0 && (ln.trimmed == "" || strings.HasPrefix(ln.trimmed, "#")) && !scalarActive {
			continue
		}
		if scalarActive {
			if ln.trimmed == "" || ln.indent > scalarKeyIndent {
				scalarBody = append(scalarBody, lj)
				continue
			}
			flushScalar()
		}
		var col, entryIndent int
		var entryText string
		if pos == 0 {
			col, entryIndent, entryText = valueCol, valueCol, value
		} else if ln.dash {
			col = ln.dashValueCol
			entryIndent = col
			entryText = strings.TrimRight(ln.text[col:], " \t\r")
		} else {
			col, entryIndent = ln.indent, ln.indent
			entryText = strings.TrimRight(ln.trimmed, " \t\r")
		}
		for len(parents) > 0 && parents[len(parents)-1].indent >= entryIndent {
			parents = parents[:len(parents)-1]
		}
		ancestorMeta := false
		for _, par := range parents {
			if par.meta {
				ancestorMeta = true
			}
		}
		if entryText == "" {
			continue
		}
		// Nested dash block-scalar / triple element.
		if pos > 0 && ln.dash && isBlockScalarIndicator(entryText) {
			scalarActive, scalarMeta, scalarKeyIndent = true, ancestorMeta, ln.indent
			continue
		}
		if pos > 0 && ln.dash && (strings.HasPrefix(entryText, `"""`) || strings.HasPrefix(entryText, "'''")) {
			base := ln.start + col
			itemText := text[base:itemEnd]
			start, end, next, ok := tripleSpan(itemText, 0)
			if !ok {
				start, end, next = 3, len(strings.TrimRight(itemText, " \t\r\n")), len(itemText)
			}
			if !ancestorMeta && end-start >= 4 &&
				!strings.EqualFold(strings.Trim(itemText[start:end], "[]"), "redacted") {
				*spans = append(*spans, [2]int{base + start, base + end})
				*values = append(*values, itemText[start:end])
			}
			for _, other := range item[pos+1:] {
				if lines[other].start < base+next {
					consumed[other] = true
				}
			}
			continue
		}
		key, valStart, isEntry := parseMappingEntry(entryText, false)
		if !isEntry {
			if ancestorMeta {
				continue
			}
			// Anchor/tag element: "- &a <v>" keeps the anchor.
			off := 0
			plain := entryText
			if strings.HasPrefix(plain, "&") || strings.HasPrefix(plain, "!") {
				if i := strings.IndexAny(plain, " \t"); i >= 0 {
					off = i + 1
					for off < len(plain) && (plain[off] == ' ' || plain[off] == '\t') {
						off++
					}
					plain = plain[off:]
				}
			}
			if wrappedBy(plain[:elementValueEnd(plain)], '{', '}') {
				if mspans, ok := mappingElementSpans(plain); ok {
					addSpans(ln.start+col+off, mspans)
					continue
				}
			}
			if pos == 0 || ln.dash {
				if start, end, ok := blockItemSpan(plain); ok {
					addSpans(ln.start+col+off, [][2]int{{start, end}})
				}
			} else {
				addSpans(ln.start+col+off, mappingValueSpans(plain, false))
			}
			continue
		}
		meta := isMetadataKey(key) || ancestorMeta
		v := entryText[valStart:]
		if v == "" || strings.HasPrefix(v, "#") {
			parents = append(parents, parent{entryIndent, meta})
			continue
		}
		if isBlockScalarIndicator(v) {
			scalarActive, scalarMeta, scalarKeyIndent = true, meta, entryIndent
			continue
		}
		if strings.HasPrefix(v, `"""`) || strings.HasPrefix(v, "'''") {
			base := ln.start + col + valStart
			itemText := text[base:itemEnd]
			start, end, next, ok := tripleSpan(itemText, 0)
			if !ok {
				start, end, next = 3, len(strings.TrimRight(itemText, " \t\r\n")), len(itemText)
			}
			if !meta && end-start >= 4 &&
				!strings.EqualFold(strings.Trim(itemText[start:end], "[]"), "redacted") {
				*spans = append(*spans, [2]int{base + start, base + end})
				*values = append(*values, itemText[start:end])
			}
			for _, other := range item[pos+1:] {
				if lines[other].start < base+next {
					consumed[other] = true
				}
			}
			continue
		}
		if meta {
			continue
		}
		// Anchor/tag value: "value: &a <v>" keeps the anchor.
		if strings.HasPrefix(v, "&") || strings.HasPrefix(v, "!") {
			if i := strings.IndexAny(v, " \t"); i >= 0 {
				off := i + 1
				for off < len(v) && (v[off] == ' ' || v[off] == '\t') {
					off++
				}
				if isBlockScalarIndicator(v[off:]) {
					scalarActive, scalarMeta, scalarKeyIndent = true, meta, entryIndent
					continue
				}
				valStart += off
				v = v[off:]
			}
		}
		addSpans(ln.start+col+valStart, mappingValueSpans(v, isCredentialKeyName(key)))
	}
	flushScalar()
}

// processCredentialBlockArrays redacts YAML block-array items
// under credential keys (r233 form, r246 scanner): item
// blocks include mapping continuation, nested, block-scalar
// and multiline triple lines; a dedented sibling key ends
// the block and survives. Returns rewritten text and the
// values removed (for ScanSecrets). Counter keys are left
// byte-identical.
func processCredentialBlockArrays(text string) (string, []string) {
	lines := blockLinesOf(text)
	var spans [][2]int
	var values []string
	for i := 0; i < len(lines); {
		ln := lines[i]
		if !strings.Contains(ln.text, ":") {
			i++
			continue
		}
		m := blockHeaderRe.FindStringSubmatch(ln.text)
		if m == nil || isCounterArrayKey(m[2]) {
			i++
			continue
		}
		firstDash := -1
		var collected []int
		tripleContent := make(map[int]bool)
		var inTriple byte
		j := i + 1
		for j < len(lines) {
			cur := lines[j]
			if inTriple != 0 {
				collected = append(collected, j)
				tripleContent[j] = true
				if strings.Contains(cur.text, strings.Repeat(string(inTriple), 3)) {
					inTriple = 0
				}
				j++
				continue
			}
			if cur.trimmed == "" || strings.HasPrefix(cur.trimmed, "#") {
				collected = append(collected, j)
				j++
				continue
			}
			if firstDash < 0 {
				if !cur.dash {
					break
				}
				firstDash = cur.indent
			} else if !(cur.dash && cur.indent == firstDash) && cur.indent <= firstDash {
				break
			}
			collected = append(collected, j)
			if q := lineOpensTriple(cur); q != 0 {
				inTriple = q
			}
			j++
		}
		if firstDash < 0 {
			i++
			continue
		}
		var itemStarts []int
		for idx, lj := range collected {
			if lines[lj].dash && lines[lj].indent == firstDash && !tripleContent[lj] {
				itemStarts = append(itemStarts, idx)
			}
		}
		for k, idx := range itemStarts {
			endIdx := len(collected)
			if k+1 < len(itemStarts) {
				endIdx = itemStarts[k+1]
			}
			processBlockItem(text, lines, collected[idx:endIdx], tripleContent, &spans, &values)
		}
		i = collected[len(collected)-1] + 1
	}
	if len(spans) == 0 {
		return text, nil
	}
	slices.SortFunc(spans, func(a, b [2]int) int { return a[0] - b[0] })
	var b strings.Builder
	b.Grow(len(text))
	last := 0
	for _, sp := range spans {
		if sp[0] < last {
			continue
		}
		b.WriteString(text[last:sp[0]])
		b.WriteString(Redacted)
		last = sp[1]
	}
	b.WriteString(text[last:])
	return b.String(), values
}

// redactArrayBody redacts each element in an array body,
// keeping quotes, commas and whitespace verbatim.
func redactArrayBody(body string) string {
	spans := arrayElementSpans(body)
	if len(spans) == 0 {
		return body
	}
	var b strings.Builder
	b.Grow(len(body))
	last := 0
	for _, sp := range spans {
		b.WriteString(body[last:sp[0]])
		b.WriteString(Redacted)
		last = sp[1]
	}
	b.WriteString(body[last:])
	return b.String()
}

// "[REDACTED]". Generic assignments keep the key name and separator and
// redact only the value (e.g. `api_key = hunter2secret` becomes
// `api_key = [REDACTED]`). Bearer/Basic keep the auth scheme and redact
// only the token; URL credentials keep the user and redact only the
// password; URL query/fragment credentials (F-24) keep "?api_key="
// and redact only the parameter value. Ordinary words and URLs
// without credentials are left unchanged.
// redactMarkers: Go's regexp engine is slow on large inputs — a
// single ReplaceAllString over 1 MiB costs 50–400 ms per pattern, so
// the ~16 detectors in RedactSecrets cost ~1.5 s per MiB (and ~30 s
// under -race), paid on EVERY tool result the loop handles. Each
// detector below therefore has a literal marker that MUST be present
// for the detector to match at all; the regex only runs when its
// marker is present. A marker is a necessary condition, never a
// sufficient one: a present marker just runs the regex as before, so
// redaction behaviour is unchanged — an absent marker proves no
// match exists, so skipping the regex is safe. The markers are
// checked against the original text (replacements only ever remove
// text, and "[REDACTED]" introduces no marker), and the generic
// detectors use cheap byte scans instead of regexes. (Audit 3,
// Workstream 1: a 3 MiB file_read was eating the agent step budget
// in redaction alone.)
// qualifiesAuthToken reports whether an Authorization-header
// token looks like a credential rather than prose (r236): the
// Bearer/Basic looksLikeToken guard, or 20+ characters (a bare
// long alpha token is a credential in this header context,
// while "authentication"/"administrators" prose stays clean).
func qualifiesAuthToken(tok string) bool {
	return len(tok) >= 20 || looksLikeToken(tok)
}

// isCredentialCookieName reports whether a cookie name is a
// session/auth-class name whose value is a credential (r236).
// Normalised-name substring checks for the unambiguous stems;
// "auth"/"sid" only as a whole component or suffix, so author=
// and consider= cookies stay byte-identical. Counter names
// (session_count) are excluded.
func isCredentialCookieName(name string) bool {
	var norm strings.Builder
	for _, r := range strings.ToLower(name) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			norm.WriteRune(r)
		}
	}
	n := norm.String()
	if strings.Contains(n, "count") || strings.Contains(n, "total") {
		return false
	}
	for _, stem := range []string{"session", "sessid", "token", "csrf", "xsrf", "jwt"} {
		if strings.Contains(n, stem) {
			return true
		}
	}
	// auth_token/authkey already match via the token stem or
	// assignment leg; bare auth/authid only here, so author=
	// stays innocent.
	if n == "auth" || n == "authid" || n == "sid" || strings.HasSuffix(n, "sid") {
		return true
	}
	return false
}

// redactCookiePairs redacts credential-cookie values in a
// Cookie/Set-Cookie pair list, returning the rewritten list
// and the values removed (for ScanSecrets). Structure,
// innocent pairs and attributes are preserved verbatim.
func redactCookiePairs(pairs string) (string, []string) {
	var values []string
	segs := strings.Split(pairs, ";")
	for i, seg := range segs {
		eq := strings.IndexByte(seg, '=')
		if eq < 0 || !isCredentialCookieName(strings.TrimSpace(seg[:eq])) {
			continue
		}
		raw := seg[eq+1:]
		lead := len(raw) - len(strings.TrimLeft(raw, " \t"))
		trail := len(raw) - len(strings.TrimRight(raw, " \t"))
		if lead+trail >= len(raw) {
			continue
		}
		val := raw[lead : len(raw)-trail]
		quote := ""
		if len(val) >= 2 && val[0] == '\'' && val[len(val)-1] == '\'' {
			quote, val = "'", val[1:len(val)-1]
		}
		if len(val) < 4 || val == Redacted {
			continue
		}
		values = append(values, val)
		segs[i] = seg[:eq+1] + raw[:lead] + quote + Redacted + quote + raw[len(raw)-trail:]
	}
	return strings.Join(segs, ";"), values
}

// qualifiesAuthBlob reports whether an Authorization blob-
// scheme value looks like a credential blob rather than a
// long innocent word (r240 FP guard): a digit, base64
// punctuation, or 32+ characters. Hyphenated prose
// ("Bot well-known-commands-here") stays byte-identical.
func qualifiesAuthBlob(blob string) bool {
	if len(blob) >= 32 || strings.ContainsAny(blob, "+/=") {
		return true
	}
	for i := 0; i < len(blob); i++ {
		if blob[i] >= '0' && blob[i] <= '9' {
			return true
		}
	}
	return false
}

// authParamValue is one signature-class param value removed
// by redactAuthParams, for ScanSecrets.
type authParamValue struct {
	name  string
	value string
}

// redactAuthParams redacts signature/oauth_signature/mac
// param values in an Authorization/Signature header line
// (r240), keeping names, separators and quotes verbatim.
// credential= (AWS SigV4) loses only its first path segment
// (the access-key id); the /date/region/service scope tail
// is not secret and stays. Already-redacted values are left
// alone so ScanSecrets does not report the marker.
func redactAuthParams(line string) (string, []authParamValue) {
	var values []authParamValue
	out := authParamRe.ReplaceAllStringFunc(line, func(m string) string {
		sub := authParamRe.FindStringSubmatch(m)
		if len(sub) < 4 {
			return m
		}
		name, sep, raw := strings.ToLower(sub[1]), sub[2], sub[3]
		quote := ""
		val := raw
		if len(val) >= 2 && val[0] == '"' {
			quote, val = `"`, val[1:len(val)-1]
		}
		if val == Redacted {
			return m
		}
		tail := ""
		if name == "credential" {
			if i := strings.IndexByte(val, '/'); i >= 0 {
				val, tail = val[:i], val[i:]
			}
			if len(val) < 8 {
				return m
			}
		}
		values = append(values, authParamValue{name, val})
		return sub[1] + sep + quote + Redacted + tail + quote
	})
	return out, values
}

// xmlElementValue inspects credential-element text (r235):
// it returns the text with its trimmed core replaced by
// Redacted, the core value itself, and ok=false when the
// core is under 4 characters or already redacted. Surrounding
// whitespace and a CDATA wrapper are preserved verbatim.
func xmlElementValue(content string) (string, string, bool) {
	lead := len(content) - len(strings.TrimLeft(content, " \t\r\n"))
	trail := len(content) - len(strings.TrimRight(content, " \t\r\n"))
	if lead+trail >= len(content) {
		return content, "", false
	}
	core := content[lead : len(content)-trail]
	if strings.HasPrefix(core, "<![CDATA[") && strings.HasSuffix(core, "]]>") {
		inner := strings.TrimSpace(core[len("<![CDATA[") : len(core)-len("]]>")])
		if len(inner) < 4 || inner == Redacted {
			return content, "", false
		}
		return content[:lead] + "<![CDATA[" + Redacted + "]]>" + content[len(content)-trail:], inner, true
	}
	if len(core) < 4 || core == Redacted {
		return content, "", false
	}
	return content[:lead] + Redacted + content[len(content)-trail:], core, true
}

// redactDigestParams redacts response/nonce/cnonce/opaque
// values in a Digest parameter list (r238), keeping quotes
// and innocent parameters verbatim; returns removed values.
func redactDigestParams(params string) (string, []string) {
	var values []string
	out := digestParamRe.ReplaceAllStringFunc(params, func(m string) string {
		sub := digestParamRe.FindStringSubmatch(m)
		if len(sub) < 3 {
			return m
		}
		v := sub[2]
		if len(v) >= 2 && v[0] == '"' {
			values = append(values, v[1:len(v)-1])
			return sub[1] + `="` + Redacted + `"`
		}
		values = append(values, v)
		return sub[1] + "=" + Redacted
	})
	return out, values
}

// qualifiesCLIFlagValue guards the CLI-flag leg (r238)
// against prose and following flags.
func qualifiesCLIFlagValue(v string) bool {
	if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') {
		return true
	}
	if strings.HasPrefix(v, "-") {
		return false
	}
	switch strings.ToLower(v) {
	case "required", "optional", "missing", "provided",
		"argument", "documented", "password", "username",
		"example", "redacted":
		return false
	}
	return true
}

// qualifiesSessionValue guards the bare session/sid leg
// (r248): a session id is 8+ characters carrying a digit
// (alnum/hex shape). Counts, names and prose
// (session: morning-workout) and dates
// (session: 2026-12-17) stay byte-identical.
func qualifiesSessionValue(v string) bool {
	if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') {
		v = v[1 : len(v)-1]
	}
	if len(v) < 8 || v == Redacted {
		return false
	}
	if len(v) == 10 && v[4] == '-' && v[7] == '-' {
		return false // date shape
	}
	return strings.ContainsAny(v, "0123456789")
}

// qualifiesCLIPassword guards the mysql-glued and
// -u/--user legs (r248): the password must carry a letter
// (numeric port / uid:gid stays) and not be a placeholder
// stopword, as with qualifiesCLIFlagValue.
func qualifiesCLIPassword(v string) bool {
	return strings.ContainsAny(v, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ") &&
		qualifiesCLIFlagValue(v)
}

// decodeJSONKey decodes the escapes in a raw JSON string
// key (r248), \uXXXX included, so an escaped credential
// key can be judged by its decoded name. Invalid escapes
// are kept verbatim; the caller only claims keys whose
// decoded form is credential-named.
func decodeJSONKey(raw string) string {
	var b strings.Builder
	for i := 0; i < len(raw); i++ {
		if raw[i] != '\\' || i+1 >= len(raw) {
			b.WriteByte(raw[i])
			continue
		}
		switch raw[i+1] {
		case 'u':
			if i+5 < len(raw) {
				n, ok := 0, true
				for _, c := range raw[i+2 : i+6] {
					n <<= 4
					switch {
					case c >= '0' && c <= '9':
						n += int(c - '0')
					case c >= 'a' && c <= 'f':
						n += int(c-'a') + 10
					case c >= 'A' && c <= 'F':
						n += int(c-'A') + 10
					default:
						ok = false
					}
				}
				if ok {
					b.WriteRune(rune(n))
					i += 5
					continue
				}
			}
			b.WriteByte(raw[i])
		case 'n':
			b.WriteByte('\n')
			i++
		case 't':
			b.WriteByte('\t')
			i++
		case 'r':
			b.WriteByte('\r')
			i++
		default:
			b.WriteByte(raw[i+1])
			i++
		}
	}
	return b.String()
}

// redactJSONUnicodeKeys redacts JSON string values whose
// raw key carries a \u escape decoding to a credential
// name (r248). Plain keys are left to the assignment leg;
// innocent escaped keys (user\u006eame, max\u005ftokens)
// stay byte-identical via the credential-name and counter
// guards. Returns the redacted text and the raw values.
func redactJSONUnicodeKeys(text string) (string, []string) {
	locs := jsonPairRe.FindAllStringSubmatchIndex(text, -1)
	if len(locs) == 0 {
		return text, nil
	}
	var b strings.Builder
	var values []string
	last := 0
	for _, loc := range locs {
		rawKey := text[loc[2]:loc[3]]
		if !strings.Contains(rawKey, `\u`) {
			continue
		}
		decoded := decodeJSONKey(rawKey)
		norm := strings.ToLower(decoded)
		if isCounterArrayKey(decoded) ||
			!isCredentialKeyName(decoded) &&
				!strings.HasSuffix(norm, "session") &&
				!strings.HasSuffix(norm, "sid") {
			continue
		}
		value := text[loc[4]:loc[5]]
		if len(value) < 4 || value == Redacted {
			continue
		}
		b.WriteString(text[last:loc[4]])
		b.WriteString(Redacted)
		last = loc[5]
		values = append(values, value)
	}
	if len(values) == 0 {
		return text, nil
	}
	b.WriteString(text[last:])
	return b.String(), values
}

// redactCLIProgramValue applies one r249 program-anchored
// leg: group 1 kept, group 2 redacted (quotes preserved),
// stopword/following-flag values left byte-identical.
func redactCLIProgramValue(re *regexp.Regexp, text string) string {
	return re.ReplaceAllStringFunc(text, func(m string) string {
		sub := re.FindStringSubmatch(m)
		if len(sub) < 3 || sub[2] == Redacted || !qualifiesCLIFlagValue(sub[2]) {
			return m
		}
		if len(sub[2]) >= 2 && (sub[2][0] == '"' || sub[2][0] == '\'') {
			return sub[1] + sub[2][:1] + Redacted + sub[2][:1]
		}
		return sub[1] + Redacted
	})
}

// qualifiesDockerAuth reports whether a docker "auth" value
// looks like base64 credentials rather than a prose word.
func qualifiesDockerAuth(v string) bool {
	return strings.ContainsAny(v, "0123456789+/=")
}

func hasLongTokenRun(s string) bool {
	// A generic-token match needs a run of 32+ token characters.
	run := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '+' || c == '=' || c == '_' || c == '-' {
			run++
			if run >= 32 {
				return true
			}
		} else {
			run = 0
		}
	}
	return false
}

func hasTelegramTokenShape(s string) bool {
	// A Telegram match needs a maximal digit run of 8–10 digits
	// immediately followed by ':'.
	run := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= '0' && c <= '9' {
			run++
			continue
		}
		if c == ':' && run >= 8 && run <= 10 {
			return true
		}
		run = 0
	}
	return false
}

func RedactSecrets(text string) string {
	if text == "" {
		return text
	}
	// One lowercased copy serves every case-insensitive marker
	// check; strings.ToLower over 1 MiB costs ~2 ms, against
	// ~1.5 s for the unguarded regexes.
	lower := strings.ToLower(text)
	redacted := text
	// Private-key blocks first so their contents are never re-scanned.
	if strings.Contains(text, "-----BEGIN ") {
		redacted = privateKeyRe.ReplaceAllString(redacted, Redacted)
		// Truncated block (r248, restored r255): no END for
		// privateKeyRe to claim; a complete block is already
		// [REDACTED] above and cannot re-match.
		redacted = privateKeyTruncRe.ReplaceAllString(redacted, Redacted)
	}
	// Anthropic before OpenAI: sk-ant-... must not be swallowed by sk-.
	if strings.Contains(text, "sk-ant-") {
		redacted = anthropicRe.ReplaceAllString(redacted, Redacted)
	}
	if strings.Contains(lower, "sk_") || strings.Contains(lower, "rk_") {
		redacted = stripeRe.ReplaceAllString(redacted, Redacted)
	}
	if strings.Contains(text, "sk-") {
		redacted = openAIRe.ReplaceAllString(redacted, Redacted)
	}
	if strings.Contains(text, "gsk_") {
		redacted = groqRe.ReplaceAllString(redacted, Redacted)
	}
	if strings.Contains(text, "ghp_") || strings.Contains(text, "gho_") ||
		strings.Contains(text, "ghu_") || strings.Contains(text, "ghs_") ||
		strings.Contains(text, "ghr_") || strings.Contains(text, "github_pat_") {
		redacted = githubRe.ReplaceAllString(redacted, Redacted)
	}
	if strings.Contains(text, "AKIA") || strings.Contains(text, "ASIA") {
		redacted = awsRe.ReplaceAllString(redacted, Redacted)
	}
	if hasTelegramTokenShape(text) {
		redacted = telegramRe.ReplaceAllString(redacted, Redacted)
	}
	if strings.Contains(text, "xox") {
		redacted = slackRe.ReplaceAllString(redacted, Redacted)
	}
	// Bearer/Basic tokens: keep the scheme, redact only the token — and
	// only when the token looks like a real token, so ordinary prose
	// such as "Bearer authentication" is left alone.
	if strings.Contains(lower, "bearer") {
		redacted = bearerRe.ReplaceAllStringFunc(redacted, func(m string) string {
			return redactSchemeToken("Bearer", m)
		})
	}
	if strings.Contains(lower, "basic") {
		redacted = basicRe.ReplaceAllStringFunc(redacted, func(m string) string {
			return redactSchemeToken("Basic", m)
		})
	}
	// Authorization blob schemes + signature-class params
	// (r240), before the r236 bare-token leg and the generic
	// leg so blobs are redacted whole, padding included.
	if strings.Contains(lower, "ntlm") || strings.Contains(lower, "negotiate") ||
		strings.Contains(lower, "kerberos") || strings.Contains(lower, "ssws") ||
		strings.Contains(lower, "splunk") || strings.Contains(lower, "bot") {
		redacted = authBlobRe.ReplaceAllStringFunc(redacted, func(m string) string {
			sub := authBlobRe.FindStringSubmatch(m)
			if len(sub) < 3 || !qualifiesAuthBlob(sub[2]) {
				return m
			}
			return sub[1] + Redacted
		})
	}
	if strings.Contains(lower, "signature") || strings.Contains(lower, "mac=") ||
		strings.Contains(lower, "credential") {
		redacted = authParamHeaderRe.ReplaceAllStringFunc(redacted, func(m string) string {
			sub := authParamHeaderRe.FindStringSubmatch(m)
			if len(sub) < 3 {
				return m
			}
			line, _ := redactAuthParams(sub[2])
			return sub[1] + line
		})
	}
	// Authorization Token/ApiKey/bare (r236), after Bearer/Basic.
	if strings.Contains(lower, "authorization") {
		redacted = authHeaderRe.ReplaceAllStringFunc(redacted, func(m string) string {
			sub := authHeaderRe.FindStringSubmatch(m)
			if len(sub) < 3 || !qualifiesAuthToken(sub[2]) {
				return m
			}
			return sub[1] + Redacted
		})
	}
	if strings.Contains(text, "eyJ") {
		redacted = jwtRe.ReplaceAllString(redacted, Redacted)
	}
	// Discord bot shape needs two dots and at least 59
	// characters; the mfa. user-token shape has one dot, so its
	// literal prefix is the marker. The regex validates lengths.
	if len(text) >= 59 && strings.Count(text, ".") >= 2 || strings.Contains(text, "mfa.") {
		redacted = discordRe.ReplaceAllStringFunc(redacted, func(m string) string {
			if !qualifiesDiscordMatch(m) {
				return m
			}
			return Redacted
		})
	}
	// URL credentials: keep "scheme://user:", redact only the password.
	if strings.Contains(text, "://") && strings.Contains(text, "@") {
		redacted = urlCredsRe.ReplaceAllString(redacted, "${1}"+Redacted+"@")
	}
	// Slack webhook URLs: keep the service prefix, redact the secret path.
	if strings.Contains(text, "hooks.slack.com") {
		redacted = slackWebhookRe.ReplaceAllString(redacted, "${1}"+Redacted)
	}
	if strings.Contains(text, "glpat-") {
		redacted = gitlabRe.ReplaceAllString(redacted, Redacted)
	}
	if strings.Contains(text, "shp") {
		redacted = shopifyRe.ReplaceAllString(redacted, Redacted)
	}
	if strings.Contains(text, "discord") && strings.Contains(text, "/api/webhooks/") {
		redacted = discordWebhookRe.ReplaceAllString(redacted, "${1}"+Redacted)
	}
	if strings.Contains(text, "$") {
		redacted = cryptRe.ReplaceAllString(redacted, Redacted)
	}
	// Provider-prefixed tokens (r244), marker-gated like the
	// other prefixed detectors, before the generic leg.
	if strings.Contains(text, "SG.") {
		redacted = sendgridRe.ReplaceAllString(redacted, Redacted)
	}
	if strings.Contains(text, "dop_v") {
		redacted = digitalOceanRe.ReplaceAllString(redacted, Redacted)
	}
	if strings.Contains(text, "whsec_") {
		redacted = stripeWebhookRe.ReplaceAllString(redacted, Redacted)
	}
	if strings.Contains(text, "npm_") {
		redacted = npmTokenRe.ReplaceAllString(redacted, Redacted)
	}
	if strings.Contains(text, "hf_") {
		redacted = huggingFaceRe.ReplaceAllString(redacted, Redacted)
	}
	if strings.Contains(text, "xai-") {
		redacted = xaiRe.ReplaceAllString(redacted, Redacted)
	}
	if strings.Contains(text, "dckr_pat_") {
		redacted = dockerPatRe.ReplaceAllString(redacted, Redacted)
	}
	if strings.Contains(text, "sbp_") {
		redacted = supabaseRe.ReplaceAllString(redacted, Redacted)
	}
	if strings.Contains(text, "AGE-SECRET-KEY-") {
		redacted = ageKeyRe.ReplaceAllString(redacted, Redacted)
	}
	if strings.Contains(text, "hv") {
		redacted = vaultTokenRe.ReplaceAllString(redacted, Redacted)
	}
	if strings.Contains(text, "key-") {
		redacted = mailgunRe.ReplaceAllString(redacted, Redacted)
	}
	// Bare high-entropy tokens, guarded by looksLikeHighEntropyToken.
	if hasLongTokenRun(text) {
		redacted = redactGenericTokens(redacted)
	}
	// Cookie/Set-Cookie credential pairs (r236), before the
	// query/assignment legs so pair structure is judged whole.
	if strings.Contains(lower, "cookie") {
		redacted = cookieHeaderRe.ReplaceAllStringFunc(redacted, func(m string) string {
			sub := cookieHeaderRe.FindStringSubmatch(m)
			if len(sub) < 3 {
				return m
			}
			pairs, _ := redactCookiePairs(sub[2])
			return sub[1] + pairs
		})
	}
	// URL query/fragment credentials (F-24): keep "?api_key=",
	// redact only the value, preserve innocent neighbouring
	// parameters. Runs before the generic assignment leg, whose
	// value class would otherwise gobble "&page=2" after the
	// credential. Marker: a parameter delimiter must be present.
	if strings.ContainsAny(text, "?&#;") {
		redacted = urlQueryCredRe.ReplaceAllString(redacted, "${1}"+Redacted)
	}
	// Context-form legs (r238): Digest params, CLI flag space
	// form, netrc, docker auth, npmrc _authToken.
	if strings.Contains(lower, "digest") {
		redacted = digestRe.ReplaceAllStringFunc(redacted, func(m string) string {
			sub := digestRe.FindStringSubmatch(m)
			if len(sub) < 4 {
				return m
			}
			params, _ := redactDigestParams(sub[3])
			return sub[1] + sub[2] + params
		})
	}
	if strings.Contains(text, "--") {
		redacted = cliFlagRe.ReplaceAllStringFunc(redacted, func(m string) string {
			sub := cliFlagRe.FindStringSubmatch(m)
			if len(sub) < 3 || !qualifiesCLIFlagValue(sub[2]) {
				return m
			}
			if len(sub[2]) >= 2 && (sub[2][0] == '"' || sub[2][0] == '\'') {
				return sub[1] + sub[2][:1] + Redacted + sub[2][:1]
			}
			return sub[1] + Redacted
		})
	}
	if strings.Contains(lower, "login") && strings.Contains(lower, "password") {
		redacted = netrcRe.ReplaceAllString(redacted, "${1}"+Redacted)
	}
	if strings.Contains(lower, `"auth"`) {
		redacted = dockerAuthRe.ReplaceAllStringFunc(redacted, func(m string) string {
			sub := dockerAuthRe.FindStringSubmatch(m)
			if len(sub) < 4 || !qualifiesDockerAuth(sub[2]) {
				return m
			}
			return sub[1] + Redacted + sub[3]
		})
	}
	if strings.Contains(lower, "_authtoken") {
		redacted = npmrcRe.ReplaceAllString(redacted, "${1}"+Redacted)
	}
	// Residual context forms (r248): bare session/sid, pgpass,
	// sshpass/mysql-glued/-u password forms, JSON \u-escaped
	// credential keys. Before the assignment leg so each
	// shape is judged whole.
	if strings.Contains(lower, "session") || strings.Contains(lower, "sid") {
		redacted = sessionAssignRe.ReplaceAllStringFunc(redacted, func(m string) string {
			sub := sessionAssignRe.FindStringSubmatch(m)
			if len(sub) < 4 || !qualifiesSessionValue(sub[3]) {
				return m
			}
			if sub[3][0] == '"' || sub[3][0] == '\'' {
				return sub[1] + sub[2] + sub[3][:1] + Redacted + sub[3][:1]
			}
			return sub[1] + sub[2] + Redacted
		})
	}
	if strings.Count(text, ":") >= 4 {
		redacted = pgpassRe.ReplaceAllString(redacted, "${1}${2}"+Redacted+"${4}")
	}
	if strings.Contains(lower, "sshpass") {
		redacted = sshpassRe.ReplaceAllStringFunc(redacted, func(m string) string {
			sub := sshpassRe.FindStringSubmatch(m)
			if len(sub) < 3 || !qualifiesCLIFlagValue(sub[2]) {
				return m
			}
			if sub[2][0] == '"' || sub[2][0] == '\'' {
				return sub[1] + sub[2][:1] + Redacted + sub[2][:1]
			}
			return sub[1] + Redacted
		})
	}
	if strings.Contains(lower, "mysql") || strings.Contains(lower, "mariadb") {
		redacted = mysqlPassRe.ReplaceAllStringFunc(redacted, func(m string) string {
			sub := mysqlPassRe.FindStringSubmatch(m)
			if len(sub) < 3 || !qualifiesCLIPassword(sub[2]) {
				return m
			}
			return sub[1] + Redacted
		})
	}
	if strings.Contains(text, "-u") || strings.Contains(lower, "--user") {
		redacted = curlUserRe.ReplaceAllStringFunc(redacted, func(m string) string {
			sub := curlUserRe.FindStringSubmatch(m)
			// A password starting "//" means the -u value is a
			// URL (redis-cli -u redis://host:6379), not
			// user:pass; urlCredsRe owns URL credentials (r849).
			if len(sub) < 6 || strings.HasPrefix(sub[5], "//") || !qualifiesCLIPassword(sub[5]) {
				return m
			}
			return sub[1] + sub[2] + sub[3] + sub[4] + ":" + Redacted
		})
	}
	if strings.Contains(text, `\u`) {
		redacted, _ = redactJSONUnicodeKeys(redacted)
	}
	// Program-anchored CLI password flags + SSHPASS +
	// Ansible Vault (r249), marker-gated per leg.
	for _, leg := range cliProgramRes {
		for _, marker := range leg.markers {
			if strings.Contains(lower, marker) {
				redacted = redactCLIProgramValue(leg.re, redacted)
				break
			}
		}
	}
	if strings.Contains(text, "$ANSIBLE_VAULT;") {
		redacted = ansibleVaultRe.ReplaceAllString(redacted, "${1}"+Redacted)
	}
	// Generic assignments: keep key name and separator, redact the value.
	// Values already replaced above read as "[REDACTED]" and stay redacted;
	// the func form keeps any trailing "&param=..." the query leg
	// already made safe instead of gobbling it into the value.
	if strings.Contains(lower, "api_key") || strings.Contains(lower, "api-key") ||
		strings.Contains(lower, "apikey") ||
		strings.Contains(lower, "access_key") || strings.Contains(lower, "access-key") ||
		strings.Contains(lower, "accesskey") ||
		strings.Contains(lower, "private_key") || strings.Contains(lower, "private-key") ||
		strings.Contains(lower, "privatekey") ||
		strings.Contains(lower, "encryption") || strings.Contains(lower, "signing") ||
		strings.Contains(lower, "consumer") || strings.Contains(lower, "license") ||
		strings.Contains(lower, "licence") ||
		strings.Contains(lower, "masterkey") || strings.Contains(lower, "master_key") ||
		strings.Contains(lower, "master-key") ||
		strings.Contains(lower, "sessionkey") || strings.Contains(lower, "session_key") ||
		strings.Contains(lower, "session-key") ||
		strings.Contains(lower, "authkey") || strings.Contains(lower, "auth_key") ||
		strings.Contains(lower, "auth-key") ||
		strings.Contains(lower, "sharedkey") || strings.Contains(lower, "shared_key") ||
		strings.Contains(lower, "shared-key") ||
		strings.Contains(lower, "session") ||
		strings.Contains(lower, "token") ||
		strings.Contains(lower, "password") || strings.Contains(lower, "passwd") ||
		strings.Contains(lower, "pass") || strings.Contains(lower, "pwd") ||
		strings.Contains(lower, "sessid") ||
		strings.Contains(lower, "secret") {
		// YAML block-scalar / anchor / tag values (r244)
		// before the array/assignment legs, so the anchor
		// token and block body are judged whole.
		if strings.ContainsAny(text, "|>") {
			redacted, _ = redactYAMLBlockScalars(redacted)
		}
		if strings.ContainsAny(text, "&!") {
			redacted, _ = redactYAMLAnchorValues(redacted)
		}
		// Credential XML elements (r235) before the assignment
		// leg, so an attribute assignment inside the open tag
		// is handled after the element text. Marker: a closing
		// tag must be present. Counter keys skipped, closing
		// tag must equal the opening tag exactly.
		if strings.Contains(text, "</") {
			redacted = xmlElementRe.ReplaceAllStringFunc(redacted, func(m string) string {
				sub := xmlElementRe.FindStringSubmatch(m)
				if len(sub) < 5 || sub[1] != sub[4] || isCounterArrayKey(sub[1]) {
					return m
				}
				content, _, ok := xmlElementValue(sub[3])
				if !ok {
					return m
				}
				return "<" + sub[1] + sub[2] + content + "</" + sub[4] + ">"
			})
		}
		// Credential arrays first (r232 flow, r233 YAML block):
		// redact each element, keep the structure. Counter
		// keys skipped.
		redacted = redactFlowArrays(redacted)
		redacted, _ = processCredentialBlockArrays(redacted)
		redacted = assignmentRe.ReplaceAllStringFunc(redacted, func(m string) string {
			sub := assignmentRe.FindStringSubmatch(m)
			if len(sub) < 4 {
				return m
			}
			if strings.HasPrefix(sub[3], Redacted) {
				return sub[1] + sub[2] + sub[3]
			}
			if isYAMLAnchorToken(sub[2], sub[3]) {
				return m
			}
			// An already-redacted array value (singular key,
			// r233): the array leg handled the elements, do
			// not mangle the structure into one marker.
			if strings.HasPrefix(sub[3], "[") && strings.Contains(sub[3], Redacted) {
				return m
			}
			// Triple-quoted value (r241): keep the triple quotes.
			if len(sub[3]) >= 6 && (strings.HasPrefix(sub[3], "\"\"\"") || strings.HasPrefix(sub[3], "'''")) {
				return sub[1] + sub[2] + sub[3][:3] + Redacted + sub[3][:3]
			}
			// Quoted value (r233): keep the quotes.
			if len(sub[3]) >= 2 && (sub[3][0] == '"' || sub[3][0] == '\'') {
				return sub[1] + sub[2] + sub[3][:1] + Redacted + sub[3][:1]
			}
			return sub[1] + sub[2] + Redacted
		})
	}
	return redacted
}

// ScanSecrets returns one Finding per distinct secret value found in
// text, in detector order (private_key, anthropic, stripe, openai,
// groq, github, aws, telegram, slack, bearer, basic, jwt, discord, url_password,
// generic_token, url_query_credential, generic). A value already reported under a more
// specific type is not reported again as "generic".
func ScanSecrets(text string) []Finding {
	if text == "" {
		return nil
	}
	seen := make(map[string]bool)
	var findings []Finding
	add := func(typ, value string) {
		if value == "" || seen[value] {
			return
		}
		seen[value] = true
		findings = append(findings, Finding{Type: typ, Redacted: Redacted})
	}

	for _, p := range secretPatterns {
		switch p.typ {
		case "private_key_trunc":
			// r248: a complete block already reported as
			// private_key contains the truncated span; do
			// not double-report it.
			for _, m := range p.re.FindAllString(text, -1) {
				dup := false
				for seenVal := range seen {
					if strings.Contains(seenVal, m) {
						dup = true
						break
					}
				}
				if !dup {
					add("private_key", m)
				}
			}
		case "openai":
			// The OpenAI pattern also matches the "sk-" prefix of
			// Anthropic keys; those were already reported as anthropic.
			for _, m := range p.re.FindAllString(text, -1) {
				if strings.HasPrefix(m, "sk-ant-") {
					continue
				}
				add(p.typ, m)
			}
		case "discord":
			// r241 mfa-tail guard, mirroring RedactSecrets.
			for _, m := range p.re.FindAllString(text, -1) {
				if qualifiesDiscordMatch(m) {
					add(p.typ, m)
				}
			}
		case "bearer", "basic":
			// Record the token, not the auth scheme — and only when it
			// looks like a real token (see looksLikeToken).
			for _, m := range p.re.FindAllString(text, -1) {
				token := m
				if idx := strings.IndexFunc(m, unicode.IsSpace); idx >= 0 {
					token = strings.TrimSpace(m[idx+1:])
				}
				if looksLikeToken(token) {
					add(p.typ, token)
				}
			}
		case "url_password":
			// Record the password (group 2), not the scheme/user.
			for _, m := range p.re.FindAllStringSubmatch(text, -1) {
				if len(m) < 3 {
					continue
				}
				add(p.typ, m[2])
			}
		case "generic_token":
			// Bare high-entropy tokens, guarded by
			// looksLikeHighEntropyToken — and never double-report a
			// value (or part of one) already found under a more
			// specific type, e.g. the tail of a Telegram token.
			for _, loc := range p.re.FindAllStringIndex(text, -1) {
				m := text[loc[0]:loc[1]]
				if !looksLikeHighEntropyToken(m) || (loc[0] > 0 && text[loc[0]-1] == '/') {
					continue
				}
				dup := false
				for seenVal := range seen {
					if strings.Contains(m, seenVal) || strings.Contains(seenVal, m) {
						dup = true
						break
					}
				}
				if !dup {
					add(p.typ, m)
				}
			}
		default:
			for _, m := range p.re.FindAllString(text, -1) {
				add(p.typ, m)
			}
		}
	}

	// URL query/fragment credentials (F-24): record the parameter
	// value under its own type.
	for _, m := range urlQueryCredRe.FindAllStringSubmatch(text, -1) {
		if len(m) < 3 {
			continue
		}
		value := m[2]
		if i := strings.IndexByte(value, '#'); i >= 0 {
			value = value[:i]
		}
		add("url_query_credential", value)
	}

	// Authorization header (r236): token only, same guard as
	// RedactSecrets; dedups against bearer/basic by value.
	for _, m := range authHeaderRe.FindAllStringSubmatch(text, -1) {
		if len(m) >= 3 && qualifiesAuthToken(m[2]) {
			add("authorization", m[2])
		}
	}
	// Cookie/Set-Cookie credential pairs (r236).
	for _, m := range cookieHeaderRe.FindAllStringSubmatch(text, -1) {
		if len(m) < 3 {
			continue
		}
		_, values := redactCookiePairs(m[2])
		for _, v := range values {
			add("cookie", v)
		}
	}

	// Authorization blob schemes + signature-class params
	// (r240). A value already reported by a specific/generic
	// leg (or containing one, e.g. a blob whose mixed-case
	// run the generic leg claimed) is not reported twice.
	addAuth := func(typ, value string) {
		for seenVal := range seen {
			if strings.Contains(value, seenVal) || strings.Contains(seenVal, value) {
				return
			}
		}
		add(typ, value)
	}
	for _, m := range authBlobRe.FindAllStringSubmatch(text, -1) {
		if len(m) >= 3 && qualifiesAuthBlob(m[2]) {
			addAuth("authorization", m[2])
		}
	}
	for _, m := range authParamHeaderRe.FindAllStringSubmatch(text, -1) {
		if len(m) < 3 {
			continue
		}
		_, values := redactAuthParams(m[2])
		for _, v := range values {
			typ := "signature"
			if v.name == "credential" {
				typ = "authorization"
			}
			addAuth(typ, v.value)
		}
	}
	// Context-form legs (r238), mirroring RedactSecrets.
	for _, m := range digestRe.FindAllStringSubmatch(text, -1) {
		if len(m) < 4 {
			continue
		}
		_, values := redactDigestParams(m[3])
		for _, v := range values {
			add("digest", v)
		}
	}
	for _, m := range cliFlagRe.FindAllStringSubmatch(text, -1) {
		if len(m) < 3 || !qualifiesCLIFlagValue(m[2]) {
			continue
		}
		v := m[2]
		if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') {
			v = v[1 : len(v)-1]
		}
		add("generic", v)
	}
	for _, m := range netrcRe.FindAllStringSubmatch(text, -1) {
		if len(m) >= 3 {
			add("generic", m[2])
		}
	}
	for _, m := range dockerAuthRe.FindAllStringSubmatch(text, -1) {
		if len(m) >= 4 && qualifiesDockerAuth(m[2]) {
			add("generic", m[2])
		}
	}
	for _, m := range npmrcRe.FindAllStringSubmatch(text, -1) {
		if len(m) >= 3 {
			add("generic", m[2])
		}
	}
	// Program-anchored CLI password flags + SSHPASS +
	// Ansible Vault (r249), mirroring RedactSecrets.
	for _, leg := range cliProgramRes {
		for _, m := range leg.re.FindAllStringSubmatch(text, -1) {
			if len(m) < 3 || m[2] == Redacted || !qualifiesCLIFlagValue(m[2]) {
				continue
			}
			v := m[2]
			if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') {
				v = v[1 : len(v)-1]
			}
			add("generic", v)
		}
	}
	for _, m := range ansibleVaultRe.FindAllStringSubmatch(text, -1) {
		if len(m) >= 3 {
			add("generic", strings.Join(strings.Fields(m[2]), ""))
		}
	}

	// Residual context forms (r248), mirroring RedactSecrets.
	for _, m := range sessionAssignRe.FindAllStringSubmatch(text, -1) {
		if len(m) < 4 || !qualifiesSessionValue(m[3]) {
			continue
		}
		v := m[3]
		if v[0] == '"' || v[0] == '\'' {
			v = v[1 : len(v)-1]
		}
		add("generic", v)
	}
	for _, m := range pgpassRe.FindAllStringSubmatch(text, -1) {
		if len(m) >= 4 {
			add("generic", m[3])
		}
	}
	for _, m := range sshpassRe.FindAllStringSubmatch(text, -1) {
		if len(m) < 3 || !qualifiesCLIFlagValue(m[2]) {
			continue
		}
		v := m[2]
		if v[0] == '"' || v[0] == '\'' {
			v = v[1 : len(v)-1]
		}
		add("generic", v)
	}
	for _, m := range mysqlPassRe.FindAllStringSubmatch(text, -1) {
		if len(m) >= 3 && qualifiesCLIPassword(m[2]) {
			add("generic", m[2])
		}
	}
	for _, m := range curlUserRe.FindAllStringSubmatch(text, -1) {
		if len(m) >= 6 && !strings.HasPrefix(m[5], "//") && qualifiesCLIPassword(m[5]) {
			add("generic", m[5])
		}
	}
	if _, values := redactJSONUnicodeKeys(text); len(values) > 0 {
		for _, v := range values {
			add("generic", v)
		}
	}

	// YAML block-scalar / anchor / tag values (r244).
	if _, values := redactYAMLBlockScalars(text); len(values) > 0 {
		for _, v := range values {
			add("generic", v)
		}
	}
	if _, values := redactYAMLAnchorValues(text); len(values) > 0 {
		for _, v := range values {
			add("generic", v)
		}
	}

	// Credential arrays (r232 flow, r233 YAML block): one
	// generic finding per distinct element; elements already
	// seen under a specific type (sk-... pool keys) dedup by
	// value. Counter keys skipped, matching RedactSecrets.
	for _, m := range findFlowArrays(text) {
		if isCounterArrayKey(m.key) {
			continue
		}
		body := text[m.bodyStart:m.bodyEnd]
		for _, sp := range arrayElementSpans(body) {
			add("generic", body[sp[0]:sp[1]])
		}
	}
	if _, values := processCredentialBlockArrays(text); len(values) > 0 {
		for _, v := range values {
			add("generic", v)
		}
	}

	// Credential XML elements (r235): one generic finding per
	// distinct element value, same guards as RedactSecrets.
	for _, m := range xmlElementRe.FindAllStringSubmatch(text, -1) {
		if len(m) < 5 || m[1] != m[4] || isCounterArrayKey(m[1]) {
			continue
		}
		if _, value, ok := xmlElementValue(m[3]); ok {
			add("generic", value)
		}
	}

	// Generic assignments last: values already seen under a specific
	// type (e.g. api_key = sk-...) are not double-reported. A query
	// credential's assignment value is trimmed at the next
	// parameter delimiter so it dedups against the
	// url_query_credential finding above instead of reporting
	// "value&page=2" as a second secret.
	for _, m := range assignmentRe.FindAllStringSubmatch(text, -1) {
		if len(m) < 4 {
			continue
		}
		value := m[3]
		if isYAMLAnchorToken(m[2], value) {
			continue
		}
		// Singular-key array chunk (r233): elements were
		// reported by the array leg; the joined chunk is not
		// a second secret.
		if strings.HasPrefix(value, "[") && strings.ContainsAny(value, ",]") {
			continue
		}
		if len(value) >= 6 && (strings.HasPrefix(value, "\"\"\"") || strings.HasPrefix(value, "'''")) {
			// Triple-quoted value (r241): record the content.
			value = value[3 : len(value)-3]
		} else if len(value) >= 2 && (value[0] == '"' || value[0] == '\'') {
			// Quoted value (r233): record the content so it
			// dedups against a specific-type finding.
			value = value[1 : len(value)-1]
		} else if i := strings.IndexAny(value, "&#;"); i >= 0 {
			value = value[:i]
		}
		// Structural closers are not part of the value
		// ("{token: y}]"): trim so it dedups against the
		// array-leg finding for the same element (r239).
		value = strings.TrimRight(value, ",}]")
		add("generic", value)
	}
	return findings
}

// ValueCarriesURLQueryCredential reports whether value contains a
// URL query/fragment parameter whose exact name is a known
// credential parameter (?api_key=..., &access_token=...,
// #access_token=..., ?key=..., ?sig=...) with a non-empty value.
// It is the shared F-24 detector: the child-environment scrub
// (tools.scrubEnv) drops a variable whose value carries one, and
// RedactSecrets redacts the parameter value in log/error text.
// Innocent parameters (?q=, ?page=, ?monkey=, ?author=) and
// credential-less URLs return false.
func ValueCarriesURLQueryCredential(value string) bool {
	return strings.ContainsAny(value, "?&#;") && urlQueryCredRe.MatchString(value)
}

// HasSecrets reports whether text contains any detectable secret.
func HasSecrets(text string) bool {
	return len(ScanSecrets(text)) > 0
}
