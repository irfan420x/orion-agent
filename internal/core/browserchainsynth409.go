package core

// r409 lane A chainsynth: Atlas b863e479 live fail (defsel406
// promoted f4ecdcda + deployed) — chain-force refused the first
// plain navigate, the weak model plain navigated again through
// the r404 escape hatch, reserve-final + provider 400,
// type/click/title NOT done at 15933 tokens. Atlas: deterministic
// chain synthesis from task intent, not model choice.
//
// Root cause: every layer still needs the model to EMIT the
// chain — steer (r379/r400), refusal (r404, escape executes the
// repeat), default selector (r406, only reached if a value leg
// exists). Three live rounds prove the free model does not
// reliably emit it, so the executed plain navigate spends the
// simple-browser step and reserve-final ends the turn.
//
// Fix: parse the OWNER's input once at turn start (type value +
// click label, narrow patterns below). On an armed type/click
// turn, a plain navigate is rewritten BEFORE the assistant
// message is recorded and before the gate, into the one-call
// chain: same url + value + text, NO selector (defsel406
// resolves textarea/input[name=q] exactly-one-visible in-page).
// History, approval card and execution therefore all show the
// same synthesized call; origin/credential/editable guards
// downstream are unchanged. Synthesis fires once per turn, only
// before any browser action, and only with an extractable
// value or click label; otherwise the r404 refusal + escape is
// byte-identical. Model-emitted chains and read-only turns are
// untouched.
//
// Security: value/label come from the owner's own input only,
// never page/model text; secret-looking input (password/otp/
// pin/token/...) is never synthesized; caps mirror browserargs
// (value 512B, text 192B) and control/format characters refuse
// synthesis, so the approval card can show exactly what runs.

import (
	"encoding/json"
	"regexp"
	"strings"
)

// chainSynth409 is the extracted owner intent for one turn.
type chainSynth409 struct {
	value string // type leg value; "" = none extracted
	label string // click leg text; "" = none extracted
	done  bool   // synthesis already fired this turn
}

// Go RE2 has no lookahead, so extraction is verb+rest regex
// plus delimiter cutting in code (cutSynth409).
var (
	chainSynthValueVerb409 = regexp.MustCompile(`(?is)\b(?:type|fill|enter|search\s+for)\b\s+(?:in\s+)?(.+)$`)
	chainSynthLabelVerb409 = regexp.MustCompile(`(?is)\b(?:click|press)\b\s+(?:on\s+)?(?:the\s+)?(.+)$`)
	chainSynthValueCut409  = regexp.MustCompile(`(?i)\s+(?:and|then)\s+(?:click|press|submit|tell|report|read)\b|\s*[,;]\s*(?:click|press|submit)\b|\s+(?:in|into|on)\s+(?:the\s+)?(?:search\s+box|search\s+field|box|field)\b|[.!?\n]`)
	chainSynthLabelCut409  = regexp.MustCompile(`(?i)\s+button\b|\s*[,;.]|\s+(?:and|then)\s+|\s+to\s+|\n`)
)

// cutSynth409 takes the text after a verb: a quoted span keeps
// inner spaces up to its closing quote; otherwise cut at the
// earliest delimiter.
func cutSynth409(rest string, cut *regexp.Regexp) string {
	rest = strings.TrimSpace(rest)
	for _, q := range [][2]string{{`"`, `"`}, {"'", "'"}, {"“", "”"}} {
		if strings.HasPrefix(rest, q[0]) {
			if end := strings.Index(rest[len(q[0]):], q[1]); end > 0 {
				return rest[len(q[0]) : len(q[0])+end]
			}
			return ""
		}
	}
	if loc := cut.FindStringIndex(rest); loc != nil {
		rest = rest[:loc[0]]
	}
	return strings.TrimSpace(rest)
}

var chainSynthSecret409 = []string{
	"password", "passwd", "otp", "one-time", "one time code",
	"pin code", "secret", "token", "api key", "api_key",
	"credential", "পাসওয়ার্ড",
}

// extractChainSynth409 parses owner input. Zero value = no
// synthesis (fallback path). Only called on armed turns.
func extractChainSynth409(input string) chainSynth409 {
	lower := strings.ToLower(input)
	for _, w := range chainSynthSecret409 {
		if strings.Contains(lower, w) {
			return chainSynth409{}
		}
	}
	var out chainSynth409
	if m := chainSynthValueVerb409.FindStringSubmatch(input); m != nil {
		v := cutSynth409(m[1], chainSynthValueCut409)
		v = strings.TrimSpace(strings.Trim(v, `"'“”`))
		v = strings.TrimSuffix(v, " please")
		// Reject captures that are really the field, a pronoun
		// placeholder, or a missed delimiter.
		lv := strings.ToLower(v)
		switch {
		case v == "" || len(v) > 512:
		case strings.Contains(lv, "search box") || strings.Contains(lv, "search field"):
		case lv == "the" || lv == "it" || lv == "something" || lv == "anything":
		case strings.Contains(lv, " click") || strings.Contains(lv, " then "):
		case hasSynthControl409(v):
		default:
			out.value = v
		}
	}
	if m := chainSynthLabelVerb409.FindStringSubmatch(input); m != nil {
		l := strings.TrimSpace(cutSynth409(m[1], chainSynthLabelCut409))
		ll := strings.ToLower(l)
		switch {
		case l == "" || len(l) > 192:
		case ll == "it" || ll == "there" || ll == "something" ||
			ll == "anything" || ll == "button" || ll == "link":
		case hasSynthControl409(l):
		default:
			out.label = l
		}
	}
	// A click label alone synthesizes a click-only chain only
	// when no type verb was present: type intent with an
	// unextractable value must fall back, never click empty.
	// A value alone synthesizes a type-only chain.
	if chainSynthValueVerb409.MatchString(input) && out.value == "" {
		return chainSynth409{}
	}
	return out
}

func hasSynthControl409(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

// synthesizeChain409 rewrites one plain navigate into the
// one-call chain when owner intent was extracted. Returns the
// new arguments, or "" to leave the call untouched. Fires once
// per turn and never after a browser action already executed.
func (s *toolTurnState) synthesizeChain409(toolName, arguments string) string {
	if !s.cf.armed || s.cf.browserActed || s.cs.done {
		return ""
	}
	if s.cs.value == "" && s.cs.label == "" {
		return ""
	}
	if plainNavigateKey400b(toolName, arguments) == "" {
		return ""
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(arguments), &fields); err != nil {
		return ""
	}
	var url string
	if err := json.Unmarshal(fields["url"], &url); err != nil ||
		strings.TrimSpace(url) == "" || strings.TrimSpace(url) == "about:blank" {
		return "" // chain needs an origin to bind approval to
	}
	// Drop empty chain fields the model may have sent; a
	// present empty selector would fail browserargs and block
	// the defsel406 default.
	for _, k := range []string{"selector", "value", "text"} {
		var v string
		if raw, ok := fields[k]; ok && json.Unmarshal(raw, &v) == nil &&
			strings.TrimSpace(v) == "" {
			delete(fields, k)
		}
	}
	if s.cs.value != "" {
		raw, err := json.Marshal(s.cs.value)
		if err != nil {
			return ""
		}
		fields["value"] = raw
	}
	if s.cs.label != "" {
		raw, err := json.Marshal(s.cs.label)
		if err != nil {
			return ""
		}
		fields["text"] = raw
	}
	out, err := json.Marshal(fields)
	if err != nil {
		return ""
	}
	s.cs.done = true
	return string(out)
}
