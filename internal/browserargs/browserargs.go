// Package browserargs is the SINGLE decode+validate path for the
// browser tool's arguments, shared by the permission gate (which
// renders the approval card and decides whether an "always allow"
// rule may cover the call) and the tool itself (which executes).
//
// Why one strict parser: Go's encoding/json struct decoding is
// case-insensitive on keys and last-duplicate-wins, while a map
// lookup is exact-key. When the gate summarised from a map and
// the tool executed from a struct, {"action":"extract",
// "Action":"click"} showed "extract" on the approval card and
// executed click in the operator's logged-in session; a type
// error in one duplicate made the gate see no action at all
// (always-allow eligible) while the tool still dispatched.
// Anything the two sides could read differently is therefore
// refused here, once, for both:
//
//   - exact lowercase keys only; duplicate keys (exact or
//     case-variant) refused; unknown fields refused; fields
//     irrelevant to the action refused (nothing hidden rides
//     along unshown on the card);
//   - exact JSON types: strings are strings, integers are
//     integer literals, explicit null is refused everywhere;
//   - one top-level object, no trailing data, bounded size,
//     valid UTF-8;
//   - action normalised (trim+lower) so the card names exactly
//     what will run; deleted surface (session screenshot,
//     engine selection, tab selection) is refused here, so it
//     cannot be reached by any spelling;
//   - per-action required fields and caps validated here, so a
//     call the gate approves is a call the tool accepts as-is
//     (config/SSRF checks remain the tool's, at execution time);
//   - URLs with spaces, controls or backslashes refused (except
//     inline data: markup): browsers canonicalise those in ways
//     Go's url.Parse does not, so card, guard and browser could
//     each see a different host.
package browserargs

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Caps, shared so the approval card can always show the whole
// decision-relevant target (selector/text/host).
const (
	MaxArgsBytes    = 64 * 1024
	MaxURLBytes     = 32 * 1024 // data: URLs carry markup inline
	MaxSelectorByte = 192
	MaxTextBytes    = 192
	MaxValueBytes   = 512 // type value: card shows it whole
	DefaultMaxChars = 8000
	MaxMaxChars     = 32000
	DefaultWaitMs   = 500
	MaxWaitMs       = 5000
)

// Args is the canonical, validated browser call. MaxChars and
// WaitMs are resolved (defaults applied). Session actions are
// navigate/snapshot/click/type/scroll against the first Firefox
// tab only: no session screenshot, no engine or tab selection.
type Args struct {
	Action    string // extract|auto|navigate|snapshot|click|type|scroll
	URL       string // extract/navigate, trimmed
	Selector  string // click target (exactly one of Selector/Text); type/scroll target
	Text      string
	Value     string // type: text to fill (may be empty = clear)
	Direction string // scroll: up|down (exactly one of Direction/Selector)
	// ExpectOrigin is required for click: the canonical origin
	// (scheme://host[:port], or about:blank) snapshot returned
	// for the page the target was seen on. The approval card
	// shows it, so the operator approves a named site/account
	// context, not "the current tab, whatever it now is"; the
	// tool re-checks the tab still is that origin immediately
	// before clicking (N-01).
	ExpectOrigin string
	// DefaultSelector406 marks a type leg whose value arrived
	// without a selector (r406 navigate chain, Atlas 1ea7aa92;
	// r432 standalone type, Atlas 911f0ee3): the executor
	// resolves textarea[name=q] else input[name=q] in-page
	// (exactly one visible match) on the approved origin.
	// Selector stays empty; the card names the fallback.
	DefaultSelector406 bool
	MaxChars           int
	// MaxCharsExplicit marks a caller-supplied max_chars (r420):
	// default-only result caps must never override an explicit
	// request for more page text.
	MaxCharsExplicit bool
	WaitMs           int
	// Steps652 is the validated multi-leg chain (r652,
	// action chain only; multileg652.go).
	Steps652 []ChainStep652
}

// IsSession reports whether the call drives the operator's
// logged-in existing session (everything but headless extract).
func (a Args) IsSession() bool { return a.Action != "extract" }

// NavigateChain379b reports whether a navigate call chains a
// type and/or click leg after landing (r379b one-call act).
// Parse guarantees the combinations are unambiguous: selector+
// value = type leg, text = click-by-label leg, selector alone =
// click-by-selector leg.
func (a Args) NavigateChain379b() bool {
	return a.Action == "navigate" && (a.Selector != "" || a.Text != "" || a.Value != "")
}

// ChainType379b reports the chained type leg: selector+value,
// or value alone with the r406 default-selector fallback.
// Standalone defsel type (r432) also reports true; callers that
// mean the navigate chain gate on NavigateChain379b first.
func (a Args) ChainType379b() bool {
	return a.Value != "" && (a.Selector != "" || a.DefaultSelector406)
}

// ChainClick379b reports the chained click leg and its target:
// text when present, else the selector when no type leg uses it.
func (a Args) ChainClick379b() (selector, text string, ok bool) {
	if a.Text != "" {
		return "", a.Text, true
	}
	if a.Selector != "" && a.Value == "" {
		return a.Selector, "", true
	}
	return "", "", false
}

// allowed fields per action: anything else is refused, so no
// field can ride along hidden from the approval card.
var allowed = map[string]map[string]bool{
	"extract": {"action": true, "url": true, "max_chars": true, "wait_ms": true},
	"auto":    {"action": true, "url": true, "max_chars": true, "wait_ms": true},
	// navigate may chain one type and/or click leg in the same
	// call (r379b): selector+value types, then text clicks by
	// label; text alone or selector alone clicks. Origin binds
	// from url, so expect_origin is never accepted here.
	"navigate": {"action": true, "url": true, "selector": true, "text": true, "value": true, "max_chars": true, "wait_ms": true},
	"snapshot": {"action": true, "max_chars": true, "wait_ms": true},
	"click":    {"action": true, "selector": true, "text": true, "expect_origin": true, "wait_ms": true},
	"type":     {"action": true, "selector": true, "value": true, "expect_origin": true, "wait_ms": true},
	"scroll":   {"action": true, "selector": true, "direction": true, "expect_origin": true, "wait_ms": true},
	// accept_dialog (r648): arm one owner-approved confirm
	// accept. Only the bound origin and the exact dialog text
	// the card shows; no selector/url/value can ride along.
	"accept_dialog": {"action": true, "text": true, "expect_origin": true},
	// enter_code (r649): owner code handoff. Selector +
	// bound origin only — deliberately NO value field, so
	// the model can never carry the code in args/card/history.
	"enter_code": {"action": true, "selector": true, "expect_origin": true, "max_chars": true, "wait_ms": true},
	// verify (r650): deterministic state assertion. Expected
	// state text + bound origin only; read-only.
	"verify": {"action": true, "text": true, "expect_origin": true, "max_chars": true, "wait_ms": true},
	// chain (r652): sequential click/navigate legs on ONE
	// approved origin; steps strictly decoded in
	// multileg652.go, every leg shown on the card.
	"chain": {"action": true, "expect_origin": true, "steps": true, "max_chars": true, "wait_ms": true},
}

var knownKeys = map[string]bool{
	"action": true, "url": true, "selector": true,
	"text": true, "value": true, "direction": true,
	"expect_origin": true, "max_chars": true, "wait_ms": true, "steps": true,
}

// Parse strictly decodes and validates one browser call. Errors
// name fields, never values.
func Parse(raw []byte) (Args, error) {
	if len(raw) == 0 || len(raw) > MaxArgsBytes {
		return Args{}, fmt.Errorf("browser args must be a JSON object of at most %d bytes", MaxArgsBytes)
	}
	if !utf8.Valid(raw) {
		return Args{}, fmt.Errorf("browser args are not valid UTF-8")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return Args{}, fmt.Errorf("browser args must be a JSON object")
	}
	strs := map[string]string{}
	var rawSteps652 json.RawMessage
	ints := map[string]int{}
	seen := map[string]bool{}
	for dec.More() {
		ktok, err := dec.Token()
		if err != nil {
			return Args{}, fmt.Errorf("browser args do not parse")
		}
		key, ok := ktok.(string)
		if !ok || !knownKeys[key] {
			return Args{}, fmt.Errorf("unknown browser arg field (use exact lowercase field names: action, url, selector, text, value, direction, expect_origin, steps, max_chars, wait_ms)")
		}
		if seen[key] {
			return Args{}, fmt.Errorf("duplicate browser arg field %q", key)
		}
		seen[key] = true
		var val json.RawMessage
		if err := dec.Decode(&val); err != nil {
			return Args{}, fmt.Errorf("browser arg %q does not parse", key)
		}
		if string(val) == "null" {
			return Args{}, fmt.Errorf("browser arg %q must not be null", key)
		}
		if key == "steps" {
			rawSteps652 = val // strictly decoded per-action below
			continue
		}
		if key == "max_chars" || key == "wait_ms" {
			n, err := strconv.ParseInt(string(val), 10, 64)
			if err != nil {
				return Args{}, fmt.Errorf("browser arg %q must be an integer", key)
			}
			ints[key] = int(n)
			continue
		}
		var s string
		if err := json.Unmarshal(val, &s); err != nil {
			return Args{}, fmt.Errorf("browser arg %q must be a string", key)
		}
		strs[key] = s
	}
	if _, err := dec.Token(); err != nil { // closing }
		return Args{}, fmt.Errorf("browser args do not parse")
	}
	// Strict EOF: dec.More() reports false before a trailing
	// "}" or "]", which would silently accept trailing data.
	if tok, err := dec.Token(); err != io.EOF {
		_ = tok
		return Args{}, fmt.Errorf("browser args have trailing data after the object")
	}

	a := Args{
		Action:    strings.ToLower(strings.TrimSpace(strs["action"])),
		URL:       strings.TrimSpace(strs["url"]),
		Selector:  strs["selector"],
		Text:      strs["text"],
		Value:     strs["value"],
		Direction: strings.ToLower(strings.TrimSpace(strs["direction"])),
		MaxChars:  DefaultMaxChars,
	}
	if a.Action == "" {
		a.Action = "extract"
	}
	fields, ok := allowed[a.Action]
	if !ok {
		return Args{}, fmt.Errorf("unknown action %q: use extract, auto, navigate, snapshot, click, type, scroll, accept_dialog, enter_code, verify or chain (there is no session-screenshot or arbitrary-JavaScript action)", a.Action)
	}
	for key := range seen {
		if !fields[key] {
			return Args{}, fmt.Errorf("browser arg %q is not used by action %q; remove it", key, a.Action)
		}
	}
	if n, ok := ints["max_chars"]; ok {
		if n < 1 || n > MaxMaxChars {
			return Args{}, fmt.Errorf("max_chars must be between 1 and %d", MaxMaxChars)
		}
		a.MaxChars = n
		a.MaxCharsExplicit = true
	}
	switch a.Action {
	case "extract", "auto", "navigate", "click", "type", "scroll", "enter_code", "chain":
		a.WaitMs = DefaultWaitMs
	}
	if n, ok := ints["wait_ms"]; ok {
		if n < 0 || n > MaxWaitMs {
			return Args{}, fmt.Errorf("wait_ms must be between 0 and %d", MaxWaitMs)
		}
		a.WaitMs = n
	}
	switch a.Action {
	case "extract", "auto", "navigate":
		if a.URL == "" {
			return Args{}, fmt.Errorf("%s needs url", a.Action)
		}
		if len(a.URL) > MaxURLBytes {
			return Args{}, fmt.Errorf("url is over the %d-byte cap", MaxURLBytes)
		}
		if err := validateURL(a.Action, a.URL); err != nil {
			return Args{}, err
		}
		if a.Action == "navigate" {
			if err := validateNavigateChain379b(a, seen); err != nil {
				return Args{}, err
			}
			if a.Value != "" && a.Selector == "" {
				a.DefaultSelector406 = true
			}
		}
	case "click":
		if (seen["selector"] && a.Selector == "") || (seen["text"] && a.Text == "") {
			return Args{}, fmt.Errorf("%s selector/text must not be empty", a.Action)
		}
		if (a.Selector == "") == (a.Text == "") {
			return Args{}, fmt.Errorf("%s needs exactly one of selector or text", a.Action)
		}
		if len(a.Selector) > MaxSelectorByte || len(a.Text) > MaxTextBytes {
			return Args{}, fmt.Errorf("selector/text target is over the %d-byte cap", MaxSelectorByte)
		}
		if hasControl(a.Selector) || hasControl(a.Text) ||
			hasAmbiguousFormat(a.Selector) || hasAmbiguousFormat(a.Text) {
			return Args{}, fmt.Errorf("selector/text contains control/format characters the approval card cannot show unambiguously")
		}
		origin, err := parseExpectOrigin(strs["expect_origin"])
		if err != nil {
			return Args{}, err
		}
		a.ExpectOrigin = origin
	case "type":
		if !seen["value"] {
			return Args{}, fmt.Errorf("type needs value (empty string clears the field)")
		}
		if seen["selector"] && a.Selector == "" {
			return Args{}, fmt.Errorf("type selector must not be empty (omit selector for the default search box)")
		}
		if a.Selector == "" {
			// r432: standalone type value-without-selector takes
			// the defsel406 path (Atlas 911f0ee3 standalone
			// click/type loop): executor resolves exactly one
			// visible textarea/input[name=q] on the approved
			// origin, then the existing type guards run.
			// Clearing (empty value) via a guessed field is
			// ambiguous and still needs an explicit selector.
			if a.Value == "" {
				return Args{}, fmt.Errorf("type needs selector (from snapshot) to clear a field")
			}
			a.DefaultSelector406 = true
		}
		if len(a.Selector) > MaxSelectorByte {
			return Args{}, fmt.Errorf("selector target is over the %d-byte cap", MaxSelectorByte)
		}
		if len(a.Value) > MaxValueBytes {
			return Args{}, fmt.Errorf("value is over the %d-byte cap", MaxValueBytes)
		}
		// r325b: the value may carry LF/TAB (multi-line textarea
		// fill; the card renders them %q-escaped, exactly). CR
		// and every other control stay refused so the card bytes
		// are the executed bytes — a textarea would normalize
		// CRLF to LF behind the card's back.
		if hasControl(a.Selector) || hasValueControl325b(a.Value) ||
			hasAmbiguousFormat(a.Selector) || hasAmbiguousFormat(a.Value) {
			return Args{}, fmt.Errorf("selector/value contains control/format characters the approval card cannot show unambiguously (value may contain newline and tab only)")
		}
		origin, err := parseExpectOrigin(strs["expect_origin"])
		if err != nil {
			return Args{}, err
		}
		a.ExpectOrigin = origin
	case "scroll":
		if (a.Direction == "") == (a.Selector == "") {
			return Args{}, fmt.Errorf("scroll needs exactly one of direction (up/down) or selector (from snapshot)")
		}
		if a.Direction != "" && a.Direction != "up" && a.Direction != "down" {
			return Args{}, fmt.Errorf("scroll direction must be up or down")
		}
		if len(a.Selector) > MaxSelectorByte {
			return Args{}, fmt.Errorf("selector target is over the %d-byte cap", MaxSelectorByte)
		}
		if hasControl(a.Selector) || hasAmbiguousFormat(a.Selector) {
			return Args{}, fmt.Errorf("selector contains control/format characters the approval card cannot show unambiguously")
		}
		origin, err := parseExpectOrigin(strs["expect_origin"])
		if err != nil {
			return Args{}, err
		}
		a.ExpectOrigin = origin
	case "accept_dialog":
		// r648: text is the dialog message learned from the
		// dismissed-dialog evidence; the card shows it whole,
		// so the same caps/control rules as click text apply.
		if strings.TrimSpace(a.Text) == "" {
			// r656: whitespace-only renders "" on the card yet
			// could match a spaced confirm — refuse it.
			return Args{}, fmt.Errorf("accept_dialog needs text: the exact dialog message from the dismissed-dialog evidence line")
		}
		if len(a.Text) > MaxTextBytes {
			return Args{}, fmt.Errorf("dialog text is over the %d-byte cap", MaxTextBytes)
		}
		if hasControl(a.Text) || hasAmbiguousFormat(a.Text) {
			return Args{}, fmt.Errorf("dialog text contains control/format characters the approval card cannot show unambiguously")
		}
		origin, err := parseExpectOrigin(strs["expect_origin"])
		if err != nil {
			return Args{}, err
		}
		if origin == "about:blank" {
			return Args{}, fmt.Errorf("accept_dialog needs a real site origin, not about:blank")
		}
		a.ExpectOrigin = origin
	case "enter_code":
		// r649: selector rules mirror click; origin must be a
		// real site (about:blank has nothing to bind the
		// owner-code handoff to).
		if a.Selector == "" {
			return Args{}, fmt.Errorf("enter_code needs selector (from snapshot) for the code field")
		}
		if len(a.Selector) > MaxSelectorByte {
			return Args{}, fmt.Errorf("selector target is over the %d-byte cap", MaxSelectorByte)
		}
		if hasControl(a.Selector) || hasAmbiguousFormat(a.Selector) {
			return Args{}, fmt.Errorf("selector contains control/format characters the approval card cannot show unambiguously")
		}
		origin, err := parseExpectOrigin(strs["expect_origin"])
		if err != nil {
			return Args{}, err
		}
		if origin == "about:blank" {
			return Args{}, fmt.Errorf("enter_code needs a real site origin, not about:blank")
		}
		a.ExpectOrigin = origin
	case "verify":
		// r650: text is the expected state phrase; same caps/
		// control rules as dialog text (card shows it whole).
		if strings.TrimSpace(a.Text) == "" {
			return Args{}, fmt.Errorf("verify needs text: the expected state phrase the page must show (e.g. Spotify Free)")
		}
		if len(a.Text) > MaxTextBytes {
			return Args{}, fmt.Errorf("verify text is over the %d-byte cap", MaxTextBytes)
		}
		if hasControl(a.Text) || hasAmbiguousFormat(a.Text) {
			return Args{}, fmt.Errorf("verify text contains control/format characters the approval card cannot show unambiguously")
		}
		origin, err := parseExpectOrigin(strs["expect_origin"])
		if err != nil {
			return Args{}, err
		}
		if origin == "about:blank" {
			return Args{}, fmt.Errorf("verify needs a real site origin, not about:blank")
		}
		a.ExpectOrigin = origin
	case "chain":
		// r652: origin first (legs bind to it), real site only,
		// then strict steps decode against that origin.
		origin, err := parseExpectOrigin(strs["expect_origin"])
		if err != nil {
			return Args{}, err
		}
		if origin == "about:blank" {
			return Args{}, fmt.Errorf("chain needs a real site origin, not about:blank")
		}
		a.ExpectOrigin = origin
		if rawSteps652 == nil {
			return Args{}, fmt.Errorf("chain needs steps: 2-6 legs, each exactly one of click_text, click_selector, navigate_url, assert_text (last leg only)")
		}
		steps, err := parseChainSteps652(rawSteps652, origin)
		if err != nil {
			return Args{}, err
		}
		a.Steps652 = steps
	}
	return a, nil
}

// validateNavigateChain379b validates the optional chained
// type/click legs on navigate (r379b) with the same caps and
// control/format rules as standalone click/type, so the approval
// card shows exactly what will execute. Combinations: selector+
// value (type), +text (then click by label), text alone or
// selector alone (click). about:blank has no origin to bind the
// legs' approval to, so chaining there is refused.
func validateNavigateChain379b(a Args, seen map[string]bool) error {
	if !seen["selector"] && !seen["text"] && !seen["value"] {
		return nil // plain navigate, unchanged
	}
	if a.URL == "about:blank" {
		return fmt.Errorf("navigate chain needs an https url: about:blank has no origin to bind type/click approval to")
	}
	if seen["value"] && a.Value == "" {
		return fmt.Errorf("navigate chain value must not be empty (use action type with expect_origin to clear a field)")
	}
	// r406: value without selector is the default-selector
	// type leg (Parse flags DefaultSelector406), not an error:
	// Atlas 1ea7aa92 live chain died invalid_args here with
	// type/click/title not done.
	if a.Selector != "" && a.Text != "" && a.Value == "" {
		return fmt.Errorf("navigate chain click needs exactly one of selector or text (selector+value+text types first, then clicks by text)")
	}
	if (seen["selector"] && a.Selector == "") || (seen["text"] && a.Text == "") {
		return fmt.Errorf("navigate chain selector/text must not be empty")
	}
	if len(a.Selector) > MaxSelectorByte || len(a.Text) > MaxTextBytes {
		return fmt.Errorf("selector/text target is over the %d-byte cap", MaxSelectorByte)
	}
	if len(a.Value) > MaxValueBytes {
		return fmt.Errorf("value is over the %d-byte cap", MaxValueBytes)
	}
	if hasControl(a.Selector) || hasControl(a.Text) || hasValueControl325b(a.Value) ||
		hasAmbiguousFormat(a.Selector) || hasAmbiguousFormat(a.Text) || hasAmbiguousFormat(a.Value) {
		return fmt.Errorf("selector/text/value contains control/format characters the approval card cannot show unambiguously (value may contain newline and tab only)")
	}
	return nil
}

func hasControl(s string) bool {
	for _, r := range s {
		if r < 0x20 || (r >= 0x7f && r <= 0x9f) { // fmtcap641 C1 parity with launchargs
			return true
		}
	}
	return false
}

// hasValueControl325b is hasControl for the type value, where
// LF and TAB are legitimate content (r325b multi-line fill).
func hasValueControl325b(s string) bool {
	for _, r := range s {
		if r == '\n' || r == '\t' {
			continue
		}
		if r < 0x20 || (r >= 0x7f && r <= 0x9f) { // fmtcap641 C1 parity with launchargs
			return true
		}
	}
	return false
}

// validateURL aligns parser, card and tool by construction:
// session navigate is public https or about:blank only (no
// plaintext http into the logged-in session), extract adds
// inline data:text/html (exact MIME boundary); http(s) URLs
// must carry a host the card can show whole (DNS-length caps),
// no userinfo (the card strips it, the guard refuses it — so
// refuse here where both sides agree), a valid port, and no
// spaces/controls/backslashes/format characters browsers
// canonicalise differently from Go.
func validateURL(action, raw string) error {
	if action == "navigate" && raw == "about:blank" {
		return nil
	}
	lower := strings.ToLower(raw)
	if strings.HasPrefix(lower, "data:") {
		if action != "extract" {
			return fmt.Errorf("data: URLs are extract-only; navigate needs public https or about:blank")
		}
		rest := lower[len("data:"):]
		if rest == "text/html" || strings.HasPrefix(rest, "text/html;") ||
			strings.HasPrefix(rest, "text/html,") {
			return nil
		}
		return fmt.Errorf("refusing data: URL that is not text/html")
	}
	if strings.ContainsAny(raw, " \\") || hasControl(raw) || hasAmbiguousFormat(raw) {
		return fmt.Errorf("url contains spaces, controls or backslashes, which browsers canonicalise differently; give the canonical URL")
	}
	u, err := url.Parse(raw)
	scheme := ""
	if u != nil {
		scheme = strings.ToLower(u.Scheme)
	}
	if err != nil || (scheme != "https" && !((action == "extract" || action == "auto") && scheme == "http")) {
		return fmt.Errorf("url must be public %s%s", map[string]string{
			"extract": "http/https", "auto": "http/https", "navigate": "https"}[action], map[string]string{
			"extract": " or inline data:text/html", "auto": "", "navigate": " or about:blank"}[action])
	}
	if u.Host == "" || u.Opaque != "" {
		return fmt.Errorf("url has no host; give the canonical https://host/ form")
	}
	if u.User != nil {
		return fmt.Errorf("refusing url with embedded credentials")
	}
	return validateHostPort(u)
}

// validateHostPort: host the card can show whole (DNS-length
// caps, no empty labels) and a valid, non-empty port.
func validateHostPort(u *url.URL) error {
	host := u.Hostname()
	if len(host) == 0 || len(host) > 253 {
		return fmt.Errorf("url host is over the 253-byte DNS cap the approval card can show whole")
	}
	if !strings.Contains(host, ":") { // not an IPv6 literal
		for _, label := range strings.Split(strings.TrimSuffix(host, "."), ".") {
			if len(label) == 0 || len(label) > 63 {
				return fmt.Errorf("url host has an empty or over-63-byte label")
			}
		}
	}
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return fmt.Errorf("url port is out of range")
		}
	} else if strings.HasSuffix(u.Host, ":") {
		return fmt.Errorf("url port is empty")
	}
	return nil
}

// OriginOf returns the canonical origin of a page URL:
// scheme://host[:port] with scheme/host lowercased, a trailing
// host dot dropped, IPv6 literals compressed to the browser
// spelling and the scheme's default port omitted —
// or about:blank. Snapshot returns it, click requires it back
// as expect_origin, the approval card shows it and the tool
// re-derives it from the tab immediately before clicking, all
// through this one function so the four can never disagree on
// spelling. Errors name no values.
func OriginOf(raw string) (string, error) {
	if raw == "about:blank" {
		return raw, nil
	}
	u, err := url.Parse(raw)
	if err != nil || u == nil || u.Opaque != "" || u.Host == "" {
		return "", fmt.Errorf("page URL has no origin")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("page URL scheme has no http(s) origin")
	}
	if u.User != nil {
		return "", fmt.Errorf("refusing page URL with embedded credentials")
	}
	if err := validateHostPort(u); err != nil {
		return "", err
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	// Percent-encoded / non-ASCII hosts are canonicalised by
	// browsers (percent-decode + IDNA) in ways this parser does
	// not reproduce: refuse rather than mint an origin the card
	// and the browser could read as different sites.
	for _, r := range host {
		if r > 127 || r == '%' {
			return "", fmt.Errorf("refusing host with percent-encoding or non-ASCII characters")
		}
	}
	if strings.Contains(host, ":") { // IPv6 literal
		// Canonicalise to the compressed form browsers report
		// (location.hostname): an expanded/leading-zero spelling
		// must equal the snapshot origin and the in-page guard
		// string, not merely name the same address in a form
		// nothing else produces (N-01 P3). IPv4-mapped forms
		// keep the bracketed ::ffff:xxxx:xxxx browser spelling:
		// net.IP.String() would render a bare dotted quad the
		// in-page guard can never match. Zone IDs carry '%'
		// and were refused above; unparseable literals refuse.
		ip := net.ParseIP(host)
		if ip == nil {
			return "", fmt.Errorf("refusing unparseable IP host")
		}
		if ip4 := ip.To4(); ip4 != nil {
			host = fmt.Sprintf("[::ffff:%x:%x]",
				uint16(ip4[0])<<8|uint16(ip4[1]),
				uint16(ip4[2])<<8|uint16(ip4[3]))
		} else {
			host = "[" + ip.String() + "]"
		}
	} else if err := validateNumericHost(host); err != nil {
		return "", err
	}
	origin := scheme + "://" + host
	if port := u.Port(); port != "" {
		n, _ := strconv.Atoi(port) // range-checked above
		if !(scheme == "https" && n == 443) && !(scheme == "http" && n == 80) {
			origin += ":" + strconv.Itoa(n)
		}
	}
	return origin, nil
}

// validateNumericHost refuses inet_aton host forms browsers
// canonicalise to a dotted quad (2130706433, 0x7f000001, 127.1,
// 0177.0.0.1): an origin the card shows in that spelling does
// not name a site the operator can recognise, and it would
// never equal the canonical origin snapshot returns. A plain
// dotted quad (8.8.8.8) stays allowed; any host with a
// non-numeric label is a DNS name, not this class.
func validateNumericHost(host string) error {
	labels := strings.Split(host, ".")
	for _, label := range labels {
		numeric := label != ""
		for _, r := range label {
			if r < '0' || r > '9' {
				numeric = false
				break
			}
		}
		if !numeric && !strings.HasPrefix(label, "0x") {
			return nil // DNS name
		}
	}
	if len(labels) != 4 {
		return fmt.Errorf("refusing non-canonical numeric host")
	}
	for _, label := range labels {
		n, err := strconv.Atoi(label)
		if err != nil || n > 255 || (len(label) > 1 && label[0] == '0') {
			return fmt.Errorf("refusing non-canonical numeric host")
		}
	}
	return nil
}

// parseExpectOrigin validates the click origin binding: an
// origin exactly (no path/query/fragment/userinfo — nothing
// rides along unshown, and no secret carrier), canonicalised
// by OriginOf so the card shows what the tool will compare.
func parseExpectOrigin(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", fmt.Errorf("click/type/scroll needs expect_origin: copy the Origin line snapshot returned for the page the target was seen on")
	}
	if raw == "about:blank" {
		return raw, nil
	}
	if strings.ContainsAny(raw, " \\") || hasControl(raw) || hasAmbiguousFormat(raw) {
		return "", fmt.Errorf("expect_origin contains spaces, controls or backslashes, which browsers canonicalise differently; copy the Origin line from snapshot")
	}
	u, err := url.Parse(raw)
	if err != nil || u == nil {
		return "", fmt.Errorf("expect_origin does not parse; copy the Origin line from snapshot")
	}
	if (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", fmt.Errorf("expect_origin must be an origin only (scheme://host[:port], no path/query/fragment); copy the Origin line from snapshot")
	}
	origin, err := OriginOf(raw)
	if err != nil {
		return "", fmt.Errorf("expect_origin is not a valid http(s) origin; copy the Origin line from snapshot")
	}
	return origin, nil
}

// hasAmbiguousFormat reports bidi/format characters that can
// make the approval card render a different target than the
// bytes execute (U+202E reorder, isolates, marks, separators).
// ZWJ/ZWNJ stay allowed (emoji/script shaping in text targets).
func hasAmbiguousFormat(s string) bool {
	for _, r := range s {
		switch {
		case r >= 0x202a && r <= 0x202e, r >= 0x2066 && r <= 0x2069,
			r == 0x200e, r == 0x200f, r == 0x061c, r == 0x2028,
			r == 0x2029, r == 0xfeff, r == 0x00ad,
			// fmtcap641: remaining invisible format runes
			// (Vega launchfmt625 residual), identical set in
			// launchargs.hasControl.
			r == 0x200b, r == 0x2060, r >= 0x206a && r <= 0x206f,
			r == 0x180e, r >= 0xe0000 && r <= 0xe007f,
			r >= 0xfff9 && r <= 0xfffb, r == 0x034f,
			r == 0x115f, r == 0x1160, r == 0x17b4, r == 0x17b5:
			return true
		}
	}
	return false
}
