package core

// r440 chaindetfix440: bare "type token <value>" is typed-
// value context too (Vega f5f50f5f FIX-NEEDED); "search for
// token prices" still synthesizes (search is not a type verb).
//
// r423 lane A chaindet423: Atlas 96eccab8 live fail — costtrim420
// deployed c51391dc, plain navigate refused -> navigate -> repeat
// deduped -> ceiling 27538, type/click/title NOT done. Refusal
// proves armed+plain-key, so extractChainSynth409 returned empty
// (exact prompt UNVERIFIED). Deterministic chain execution
// regardless of model choice needs legs extracted from the owner's
// input for the whole phrasing class, not only verb-first English:
//
//   - The secret guard was a whole-input substring scan: "token"
//     matched budget phrasing "tokens" and "password" anywhere
//     killed synthesis even when the typed value is a plain query.
//     Now only typed-value context refuses (secret term at/near the
//     type verb, or inside the extracted value/label); typing a
//     password/otp/api key still never synthesizes.
//   - Colon forms (type: X / search: X / query: X / search box: X),
//     gerunds (typing/entering/clicking/searching), quoted-span
//     value in search context, submit+search-context implied Search
//     leg, Bengali সার্চ value-first (browserchainsynth409.go).
//
// Innocent paths preserved: no extractable value keeps the r404
// refusal+escape; read-only turns untouched; legs come from owner
// input only and the approval card shows exactly what runs.

import (
	"regexp"
	"strings"
)

// Secret term in typed-value context: a type verb followed within
// a short window by a strong secret term ("type my password",
// "enter the otp"). A bare mention elsewhere ("needs no password",
// budget "tokens") does not refuse.
// r455 (Vega 1dc73f25 item 1): put/query/likhe are typed-value
// verbs too — r441 arming reopened bare-token secrets via
// "put/query token <value>"; likhe is value-first, so the token
// clause also matches token-before-likhe. Token stays out of
// chainSecretValue423: "search for token prices" still extracts.
var chainSecretTyped423 = regexp.MustCompile(`(?i)\b(?:type|typing|enter|entering|fill|write|writing|input|submit|put|query|likhe|likho|lekho|likhun)\b[^.!?\n]{0,32}?\b(?:password|passwd|otp|one[- ]time(?:\s+code)?|pin\s+code|secret|api[ _-]?key|credential)s?\b|\b(?:type|typing|enter|entering|fill|write|writing|input|submit|put|query|likhe|likho|lekho|likhun)\b[^.!?\n]{0,24}?\b(?:my|the|your|a|an)\s+token\b|\b(?:type|typing|enter|entering|fill|write|writing|input|submit|put|query|likhe|likho|lekho|likhun)\s+token\b|\btoken\b[^.!?\n]{0,24}?\b(?:likhe|likho|lekho|likhun)\b|\btoken\s*(?:is|:|=)`)

var chainSecretValue423 = regexp.MustCompile(`(?i)\b(?:password|passwd|otp|one[- ]time(?:\s+code)?|pin\s+code|secret|api[ _-]?key|credential)s?\b|পাসওয়ার্ড`)

// secretLike462 reports a word that looks like a secret value
// rather than a topic word: letter+digit mix ("abc123"), a long
// pure-digit code ("123456"), or a long opaque token. Plain
// topic words ("prices") and short years ("2026") are not
// secret-like, so "token prices" stays innocent.
func secretLike462(word string) bool {
	word = strings.Trim(strings.ToLower(word), `"'“”.,;:!?()[]`)
	if len(word) < 4 {
		return false
	}
	letters, digits := 0, 0
	for _, r := range word {
		switch {
		case r >= 'a' && r <= 'z':
			letters++
		case r >= '0' && r <= '9':
			digits++
		case r == '-' || r == '_':
		default:
			return false
		}
	}
	return (letters > 0 && digits > 0) ||
		(digits >= 6 && letters == 0) ||
		(len(word) >= 16 && digits > 0)
}

// tokenValueRefuse462 is the order-independent token+value
// refusal (r462, Vega a83edd3e items 1-3 + search residual):
// the verb->token pattern enumeration in chainSecretTyped423
// missed query-for / value-first / likhe-dao / put-koro /
// search-for orders. Refuse when an extracted leg contains
// `token` plus a secret-like companion, or the input puts
// `token` within two words of a secret-like value in either
// order (covers bare-secret extraction "likhe dao token
// abc123" -> value "abc123"). Token-as-topic ("token prices")
// has no secret-like companion and still synthesizes.
func tokenValueRefuse462(input, value, label string) bool {
	for _, leg := range []string{value, label} {
		fields := strings.Fields(strings.ToLower(leg))
		hasToken, hasSecret := false, false
		for _, f := range fields {
			if strings.Trim(f, `"'“”.,;:!?`) == "token" {
				hasToken = true
			} else if secretLike462(f) {
				hasSecret = true
			}
		}
		if hasToken && hasSecret {
			return true
		}
	}
	fields := strings.Fields(strings.ToLower(input))
	for i, f := range fields {
		if strings.Trim(f, `"'“”.,;:!?`) != "token" {
			continue
		}
		for j := i - 2; j <= i+2; j++ {
			if j >= 0 && j < len(fields) && j != i &&
				secretLike462(fields[j]) {
				return true
			}
		}
	}
	return false
}

// chainSecretRefuse423 reports whether synthesis must refuse for
// secret safety: typed-value context in the input, or a strong
// secret term inside an extracted leg. Bengali পাসওয়ার্ড in the
// input always refuses (no typed-context parsing for it).
func chainSecretRefuse423(input, value, label string) bool {
	if strings.Contains(input, "পাসওয়ার্ড") {
		return true
	}
	if chainSecretTyped423.MatchString(input) {
		return true
	}
	if tokenValueRefuse462(input, value, label) {
		return true
	}
	return chainSecretValue423.MatchString(value) ||
		chainSecretValue423.MatchString(label)
}

// Colon forms: "type: orion agent", "search: orion agent",
// "query: orion agent", "search box: orion agent".
var (
	chainSynthColon423      = regexp.MustCompile(`(?is)\b(type|search|query|value|fill|enter|write)\s*:\s*(.+)$`)
	chainSynthFieldColon423 = regexp.MustCompile(`(?is)\b(?:search\s+box|search\s+field|box|field)\s*:\s*(.+)$`)
	chainSynthQuoted423     = regexp.MustCompile(`"([^"]+)"|'([^']+)'|“([^”]+)”`)
)

// quotedValueRest423 is the last-resort value source: a quoted
// span in search context ("put \"orion agent\" in the search
// box"). Button-word, URL and label-like spans are skipped; no
// search context, no fallback (a quoted title is not a query).
func quotedValueRest423(input string) (string, bool) {
	lower := strings.ToLower(input)
	if !strings.Contains(lower, "search box") &&
		!strings.Contains(lower, "search field") &&
		!strings.Contains(lower, "search for") &&
		!strings.Contains(lower, "searching") &&
		!strings.Contains(input, "সার্চ বক্স") {
		return "", false
	}
	for _, m := range chainSynthQuoted423.FindAllStringSubmatch(input, -1) {
		span := m[1] + m[2] + m[3]
		ls := strings.ToLower(strings.TrimSpace(span))
		switch ls {
		case "", "search", "submit", "log in", "login", "verify",
			"ok", "yes", "no", "click", "press":
			continue
		}
		if strings.Contains(ls, "://") || strings.Contains(ls, ".com") {
			continue
		}
		return `"` + span + `"`, true
	}
	return "", false
}

// submitSearchLabel423: "type X in the search box and submit"
// implies the Search click leg in search context, mirroring the
// r416 search-verb implied leg. Typing alone never submits.
func submitSearchLabel423(input string) bool {
	lower := strings.ToLower(input)
	if !strings.Contains(lower, "submit") {
		return false
	}
	return strings.Contains(lower, "search box") ||
		strings.Contains(lower, "search field") ||
		strings.Contains(lower, "duckduckgo") ||
		strings.Contains(lower, "google")
}
