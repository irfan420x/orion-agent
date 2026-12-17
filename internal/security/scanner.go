// Package security — secret scanner.
//
// RedactSecrets replaces detected secrets with "[REDACTED]"; ScanSecrets
// reports one Finding per distinct secret value found. The scanner never
// executes anything and never logs or stores the secret values it finds —
// findings carry only the secret type and the literal "[REDACTED]" marker.
package security

import (
	"regexp"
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
	privateKeyRe = regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----.*?-----END [A-Z ]*PRIVATE KEY-----`)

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
	// password-less ssh://git@host stay byte-identical.
	urlCredsRe = regexp.MustCompile(`(?i)([a-z][a-z0-9+.-]*://[^\s/@:]+:)([^\s/@]+)@`)

	// Discord bot tokens: three base64url segments
	// (24-28 . 6 . 27-38). No prefix identifies them, and each
	// segment alone falls under the generic-token floor, so the
	// dotted shape itself is the detector (P1-4, r228). Strict
	// segment lengths keep versions, hostnames and short dotted
	// ids untouched; listed after jwtRe so a JWT-shaped value is
	// reported as jwt, not discord. User (MFA) tokens are the
	// second shape (r232): "mfa." plus 84 base64url characters
	// (open upper end, as with telegramRe). The generic
	// high-entropy leg catches a mixed-case+digit tail by
	// accident, but a tail without that mix leaked whole and
	// ScanSecrets never reported the discord type.
	discordRe = regexp.MustCompile(`\b(?:[A-Za-z0-9_-]{24,28}\.[A-Za-z0-9_-]{6}\.[A-Za-z0-9_-]{27,38}|mfa\.[A-Za-z0-9_-]{84,})\b`)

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
	// Quoted values (r233) match whole, spaces and backslash
	// escapes included, so a passphrase
	// {"password": "correct horse ..."} does not leak its
	// tail; group 3 keeps the quotes, callers preserve them.
	assignmentRe = regexp.MustCompile(`(?i)\b((?:[a-z0-9]+[_-])*(?:api[_-]?key|apikey|access[_-]?key|secret[_-]?key|private[_-]?key|(?:encryption|signing|master|session|consumer|license|licence|auth|shared)[_-]?key|session[_-]?id|phpsessid|jsessionid|token|password|passwd|secret)|(?-i:[A-Za-z][A-Za-z0-9]*(?:Token|Secret|Password|Passwd)))(["']?\s*[:=]\s*)("(?:\\.|[^"\\\n]){4,}"|'(?:\\.|[^'\\\n]){4,}'|[^'"\s]{4,})`)

	// Credential arrays (r232): Orion's own provider-pool shape
	// {"api_keys": ["...", "..."]} (config.go APIKeys), and the
	// same shape under singular/plural/camel credential keys.
	// Group 1 is the key, group 2 the separator including "[",
	// group 3 the array body; each quoted element of 4+
	// characters is redacted, structure kept. Brackets are
	// required, so scalar counts (api_keys=2, tokens: 12345)
	// never match; counter keys (max_tokens/totalTokens) are
	// skipped by isCounterArrayKey even in array form.
	// Unquoted YAML-flow elements (r233) are redacted by
	// arrayElementSpans under a length/letter guard.
	arrayAssignmentRe = regexp.MustCompile(`(?i)\b((?:[a-z0-9]+[_-])*(?:api[_-]?keys?|access[_-]?keys?|secret[_-]?keys?|private[_-]?keys?|(?:encryption|signing|master|session|consumer|license|licence|auth|shared)[_-]?keys?|tokens?|passwords?|passwd|secrets?)|(?-i:[A-Za-z][A-Za-z0-9]*(?:Tokens?|Secrets?|Passwords?|Passwd)))(["']?\s*[:=]\s*\[)([^\]]*)\]`)

	// Credential arrays in YAML block form (r233):
	//   api_keys:
	//     - opaque...
	// Group 1 is the line prefix, group 2 the key, group 3
	// the colon and newline, group 4 the "- item" lines.
	// Same key set and counter guard as the flow form.
	blockArrayRe = regexp.MustCompile(`(?im)^([ \t]*(?:-[ \t]+)?)((?:[a-z0-9]+[_-])*(?:api[_-]?keys?|access[_-]?keys?|secret[_-]?keys?|private[_-]?keys?|(?:encryption|signing|master|session|consumer|license|licence|auth|shared)[_-]?keys?|tokens?|passwords?|passwd|secrets?)|(?-i:[A-Za-z][A-Za-z0-9]*(?:Tokens?|Secrets?|Passwords?|Passwd)))(["']?[ \t]*:[ \t]*\n)((?:[ \t]*-[ \t]+[^\n]*(?:\n|$))+)`)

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

// qualifiesUnquotedElement reports whether an unquoted array
// element looks like a credential rather than a count, boolean
// or short name (r233 FP guard): 8+ characters, at least one
// letter, not a YAML boolean/null literal.
func qualifiesUnquotedElement(tok string) bool {
	if len(tok) < 8 {
		return false
	}
	switch strings.ToLower(tok) {
	case "true", "false", "null", "none", "yes", "no", "on", "off", "redacted":
		// "redacted": the [REDACTED] marker itself, e.g. a
		// query credential the F-24 leg already replaced
		// (?api_key=[REDACTED]&page=2) — re-redacting the
		// marker word would double the brackets.
		return false
	}
	for i := 0; i < len(tok); i++ {
		if tok[i] >= 'a' && tok[i] <= 'z' || tok[i] >= 'A' && tok[i] <= 'Z' {
			return true
		}
	}
	return false
}

func isArrayTokenChar(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' ||
		c >= '0' && c <= '9' ||
		strings.IndexByte("._~+/=:-", c) >= 0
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

// arrayElementSpans returns the value spans of elements in an
// array body: quoted elements of 4+ characters, and unquoted
// YAML-flow elements passing qualifiesUnquotedElement (r233).
// RE2 has no backreferences, so this is a manual scan.
func arrayElementSpans(body string) [][2]int {
	var spans [][2]int
	for i := 0; i < len(body); {
		c := body[i]
		switch {
		case c == '"' || c == '\'':
			start, end, next, ok := quotedSpan(body, i)
			if !ok {
				return spans
			}
			if end-start >= 4 {
				spans = append(spans, [2]int{start, end})
			}
			i = next
		case isArrayTokenChar(c):
			j := i
			for j < len(body) && isArrayTokenChar(body[j]) {
				j++
			}
			if qualifiesUnquotedElement(body[i:j]) {
				spans = append(spans, [2]int{i, j})
			}
			i = j
		default:
			i++
		}
	}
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
	if value[0] == '"' || value[0] == '\'' {
		start, end, _, ok := quotedSpan(value, 0)
		return start, end, ok && end-start >= 4
	}
	if strings.Contains(value, ": ") || strings.HasSuffix(strings.TrimSpace(value), ":") {
		return 0, 0, false
	}
	j := 0
	for j < len(value) && isArrayTokenChar(value[j]) {
		j++
	}
	if qualifiesUnquotedElement(value[:j]) {
		return 0, j, true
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

// blockItemValue locates the value span within one "- item"
// line, returning offsets into the line itself.
func blockItemValue(line string) (int, int, bool) {
	dash := strings.IndexByte(line, '-')
	if dash < 0 {
		return 0, 0, false
	}
	v := dash + 1
	for v < len(line) && (line[v] == ' ' || line[v] == '\t') {
		v++
	}
	start, end, ok := blockItemSpan(strings.TrimRight(line[v:], " \t\r\n"))
	if !ok {
		return 0, 0, false
	}
	return v + start, v + end, true
}

// redactBlockItems redacts each qualifying item value in YAML
// block-array item text, keeping dashes and structure verbatim.
func redactBlockItems(items string) string {
	var b strings.Builder
	b.Grow(len(items))
	for _, line := range blockItemLines(items) {
		if start, end, ok := blockItemValue(line); ok {
			b.WriteString(line[:start])
			b.WriteString(Redacted)
			b.WriteString(line[end:])
		} else {
			b.WriteString(line)
		}
	}
	return b.String()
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
		redacted = discordRe.ReplaceAllString(redacted, Redacted)
	}
	// URL credentials: keep "scheme://user:", redact only the password.
	if strings.Contains(text, "://") && strings.Contains(text, "@") {
		redacted = urlCredsRe.ReplaceAllString(redacted, "${1}"+Redacted+"@")
	}
	// Slack webhook URLs: keep the service prefix, redact the secret path.
	if strings.Contains(text, "hooks.slack.com") {
		redacted = slackWebhookRe.ReplaceAllString(redacted, "${1}"+Redacted)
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
		strings.Contains(lower, "secret") {
		// Credential arrays first (r232 flow, r233 YAML block):
		// redact each element, keep the structure. Counter
		// keys skipped.
		redacted = arrayAssignmentRe.ReplaceAllStringFunc(redacted, func(m string) string {
			sub := arrayAssignmentRe.FindStringSubmatch(m)
			if len(sub) < 4 || isCounterArrayKey(sub[1]) {
				return m
			}
			return sub[1] + sub[2] + redactArrayBody(sub[3]) + "]"
		})
		redacted = blockArrayRe.ReplaceAllStringFunc(redacted, func(m string) string {
			sub := blockArrayRe.FindStringSubmatch(m)
			if len(sub) < 5 || isCounterArrayKey(sub[2]) {
				return m
			}
			return sub[1] + sub[2] + sub[3] + redactBlockItems(sub[4])
		})
		redacted = assignmentRe.ReplaceAllStringFunc(redacted, func(m string) string {
			sub := assignmentRe.FindStringSubmatch(m)
			if len(sub) < 4 {
				return m
			}
			if strings.HasPrefix(sub[3], Redacted) {
				return sub[1] + sub[2] + sub[3]
			}
			// An already-redacted array value (singular key,
			// r233): the array leg handled the elements, do
			// not mangle the structure into one marker.
			if strings.HasPrefix(sub[3], "[") && strings.Contains(sub[3], Redacted) {
				return m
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
		case "openai":
			// The OpenAI pattern also matches the "sk-" prefix of
			// Anthropic keys; those were already reported as anthropic.
			for _, m := range p.re.FindAllString(text, -1) {
				if strings.HasPrefix(m, "sk-ant-") {
					continue
				}
				add(p.typ, m)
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

	// Credential arrays (r232 flow, r233 YAML block): one
	// generic finding per distinct element; elements already
	// seen under a specific type (sk-... pool keys) dedup by
	// value. Counter keys skipped, matching RedactSecrets.
	for _, m := range arrayAssignmentRe.FindAllStringSubmatch(text, -1) {
		if len(m) < 4 || isCounterArrayKey(m[1]) {
			continue
		}
		for _, sp := range arrayElementSpans(m[3]) {
			add("generic", m[3][sp[0]:sp[1]])
		}
	}
	for _, m := range blockArrayRe.FindAllStringSubmatch(text, -1) {
		if len(m) < 5 || isCounterArrayKey(m[2]) {
			continue
		}
		for _, line := range blockItemLines(m[4]) {
			if start, end, ok := blockItemValue(line); ok {
				add("generic", line[start:end])
			}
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
		// Singular-key array chunk (r233): elements were
		// reported by the array leg; the joined chunk is not
		// a second secret.
		if strings.HasPrefix(value, "[") && strings.ContainsAny(value, ",]") {
			continue
		}
		if len(value) >= 2 && (value[0] == '"' || value[0] == '\'') {
			// Quoted value (r233): record the content so it
			// dedups against a specific-type finding.
			value = value[1 : len(value)-1]
		} else if i := strings.IndexAny(value, "&#;"); i >= 0 {
			value = value[:i]
		}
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
