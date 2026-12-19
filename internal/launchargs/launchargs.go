// Package launchargs is the SINGLE decode+validate path for the
// launch tool's arguments: the approval gate renders the card from
// the same canonical parse the tool executes with, so what the
// owner sees is exactly what runs (no case-variant/duplicate key or
// type-coercion reading can differ), and the card can always show
// the whole target, kind and argv (Atlas review round 1, P1).
package launchargs

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"
)

const (
	MaxArgsBytes   = 16 * 1024
	MaxTargetBytes = 512
	MaxArgCount    = 16
	MaxArgBytes    = 256
	MaxWaitMs      = 5000
	DefaultWaitMs  = 1200
)

// Args is the canonical, validated launch call. Kind is one of
// auto|app|file|url|binary ("" means auto). WaitMs 0 means "unset".
type Args struct {
	Target string
	Kind   string
	Args   []string
	WaitMs int
}

var allowed = map[string]bool{"target": true, "kind": true, "args": true, "wait_ms": true}

// Parse strictly decodes and validates one launch call. Errors
// name fields, never values.
func Parse(raw []byte) (Args, error) {
	if len(raw) == 0 || len(raw) > MaxArgsBytes {
		return Args{}, fmt.Errorf("launch args must be a JSON object of at most %d bytes", MaxArgsBytes)
	}
	if !utf8.Valid(raw) {
		return Args{}, fmt.Errorf("launch args are not valid UTF-8")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return Args{}, fmt.Errorf("launch args must be a JSON object")
	}
	seen := map[string]bool{}
	var a Args
	for dec.More() {
		ktok, err := dec.Token()
		if err != nil {
			return Args{}, fmt.Errorf("launch args do not parse")
		}
		key, ok := ktok.(string)
		if !ok || !allowed[key] {
			return Args{}, fmt.Errorf("unknown launch arg field (use exact lowercase field names: target, kind, args, wait_ms)")
		}
		if seen[key] {
			return Args{}, fmt.Errorf("duplicate launch arg field %q", key)
		}
		seen[key] = true
		var val json.RawMessage
		if err := dec.Decode(&val); err != nil {
			return Args{}, fmt.Errorf("launch arg %q does not parse", key)
		}
		if string(val) == "null" {
			return Args{}, fmt.Errorf("launch arg %q must not be null", key)
		}
		switch key {
		case "target":
			if err := json.Unmarshal(val, &a.Target); err != nil {
				return Args{}, fmt.Errorf("launch arg \"target\" must be a string")
			}
		case "kind":
			if err := json.Unmarshal(val, &a.Kind); err != nil {
				return Args{}, fmt.Errorf("launch arg \"kind\" must be a string")
			}
		case "wait_ms":
			var n json.Number
			if err := json.Unmarshal(val, &n); err != nil {
				return Args{}, fmt.Errorf("launch arg \"wait_ms\" must be an integer")
			}
			v, err := n.Int64()
			if err != nil {
				return Args{}, fmt.Errorf("launch arg \"wait_ms\" must be an integer")
			}
			a.WaitMs = int(v)
		case "args":
			var arr []json.RawMessage
			if err := json.Unmarshal(val, &arr); err != nil {
				return Args{}, fmt.Errorf("launch arg \"args\" must be an array of strings")
			}
			if len(arr) > MaxArgCount {
				return Args{}, fmt.Errorf("launch arg \"args\" is over %d items", MaxArgCount)
			}
			for _, item := range arr {
				if string(item) == "null" {
					return Args{}, fmt.Errorf("launch arg \"args\" must not contain null")
				}
				var s string
				if err := json.Unmarshal(item, &s); err != nil {
					return Args{}, fmt.Errorf("launch arg \"args\" must be an array of strings")
				}
				a.Args = append(a.Args, s)
			}
		}
	}
	if _, err := dec.Token(); err != nil || dec.More() {
		return Args{}, fmt.Errorf("launch args have trailing data after the object")
	}

	a.Target = strings.TrimSpace(a.Target)
	a.Kind = strings.ToLower(strings.TrimSpace(a.Kind))
	if a.Kind == "" {
		a.Kind = "auto"
	}
	switch a.Kind {
	case "auto", "app", "file", "url", "binary":
	default:
		return Args{}, fmt.Errorf("unknown kind: use auto, app, file, url or binary")
	}
	if a.Target == "" {
		return Args{}, fmt.Errorf("target must not be empty")
	}
	if len(a.Target) > MaxTargetBytes {
		return Args{}, fmt.Errorf("target is over the %d-byte cap", MaxTargetBytes)
	}
	if hasControl(a.Target) {
		return Args{}, fmt.Errorf("target contains control or format characters the approval card cannot show")
	}
	if a.Kind == "url" {
		if err := validateURL(a.Target); err != nil {
			return Args{}, err
		}
	}
	for _, s := range a.Args {
		if hasControl(s) {
			return Args{}, fmt.Errorf("args contains control or format characters the approval card cannot show")
		}
		if len(s) > MaxArgBytes {
			return Args{}, fmt.Errorf("an arg is over the %d-byte cap", MaxArgBytes)
		}
	}
	if a.WaitMs < 0 || a.WaitMs > MaxWaitMs {
		return Args{}, fmt.Errorf("wait_ms must be between 0 and %d", MaxWaitMs)
	}
	return a, nil
}

// ValidateTarget checks the per-kind target rules the parser
// cannot know without the env (empty is already refused).
func ValidateTarget(kind, target string) error {
	if kind == "url" {
		return validateURL(target)
	}
	return nil
}

// validateURL restricts explicit kind=url to public http/https URLs
// (the same scheme rule the browser auto action uses): a bare
// launch url goes through xdg-open's handlers, never arbitrary
// schemes (Atlas review round 1, P3).
func validateURL(raw string) error {
	if hasControl(raw) || strings.ContainsAny(raw, " \t\r\n\\") {
		return fmt.Errorf("url contains spaces, controls/format characters or backslashes")
	}
	i := strings.Index(raw, "://")
	if i <= 0 {
		return fmt.Errorf("url must be http(s)://host/…")
	}
	scheme := strings.ToLower(raw[:i])
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("url scheme must be http or https")
	}
	rest := raw[i+3:]
	if rest == "" || strings.HasPrefix(rest, "/") {
		return fmt.Errorf("url has no host; give the canonical https://host/ form")
	}
	return nil
}

// hasControl reports C0/C1 controls, DEL, and bidi/format runes
// (launchfmt625): the approval card space-maps format characters
// while the executed argv would keep the raw bytes, so a target or
// arg carrying U+202E reorder, isolates, marks or separators would
// render on the card differently than it executes — the mismatch
// this package exists to prevent. Same set as
// browserargs.hasAmbiguousFormat; ZWJ/ZWNJ stay allowed (emoji and
// script shaping in file targets).
func hasControl(s string) bool {
	for _, r := range s {
		switch {
		case r < 0x20, r >= 0x7f && r <= 0x9f,
			r >= 0x202a && r <= 0x202e, r >= 0x2066 && r <= 0x2069,
			r == 0x200e, r == 0x200f, r == 0x061c, r == 0x2028,
			r == 0x2029, r == 0xfeff, r == 0x00ad,
			// fmtcap641: remaining invisible format runes
			// (Vega launchfmt625 residual), identical set in
			// browserargs.hasAmbiguousFormat.
			r == 0x200b, r == 0x2060, r >= 0x206a && r <= 0x206f,
			r == 0x180e, r >= 0xe0000 && r <= 0xe007f,
			r >= 0xfff9 && r <= 0xfffb, r == 0x034f,
			r == 0x115f, r == 0x1160, r == 0x17b4, r == 0x17b5:
			return true
		}
	}
	return false
}

// Segment returns the canonical launch segment (egress contract
// r61 D7d): the model-chosen tokens verbatim, in order, that the
// denylist and egress detector judge token-wise. kind=binary/app
// and kind=auto whose target is not a URL/file:// /path form =>
// [target]+args (auto app candidates fall through to a direct
// binary, so target=bash can exec bash). kind=url/file (incl.
// auto-detected) => no segment: the target is an operand to
// internal xdg-open/gio/browser candidates, governed by the D2
// URL check, and a URL/path containing ";rm" is one argv element,
// never syntax. Internal/operator tokens (desktop-entry Exec,
// systemd-run scope wrapper, xdg-open/gio/gtk-launch/flatpak/snap
// wrappers, nohup script) are never part of the segment.
func (a Args) Segment() ([]string, bool) {
	switch a.Kind {
	case "binary", "app":
		return append([]string{a.Target}, a.Args...), true
	case "auto", "":
		if a.IsURLTarget() || strings.HasPrefix(a.Target, "file://") ||
			strings.HasPrefix(a.Target, "/") || strings.HasPrefix(a.Target, "~/") ||
			strings.HasPrefix(a.Target, "./") {
			return nil, false
		}
		return append([]string{a.Target}, a.Args...), true
	}
	return nil, false
}

// IsURLTarget reports whether the call opens an http/https URL
// target (explicit kind=url, or kind=auto with a URL target —
// the same rule detectKind uses in the tool).
func (a Args) IsURLTarget() bool {
	if a.Kind == "url" {
		return true
	}
	if a.Kind != "auto" && a.Kind != "" {
		return false
	}
	i := strings.Index(a.Target, "://")
	if i <= 0 {
		return false
	}
	scheme := strings.ToLower(a.Target[:i])
	if scheme != "http" && scheme != "https" {
		return false
	}
	rest := a.Target[i+3:]
	return rest != "" && !strings.HasPrefix(rest, "/")
}

// IdentityHash binds an approved launch identity to this exact
// canonical call (kind, target, argv; wait_ms is not identity).
// The gate stamps it into the bound identity and the launch exec
// seam recomputes it, so approval for one argv can never run
// another.
func (a Args) IdentityHash() string {
	h := sha256.New()
	h.Write([]byte(a.Kind))
	h.Write([]byte{0})
	h.Write([]byte(a.Target))
	for _, arg := range a.Args {
		h.Write([]byte{0})
		h.Write([]byte(arg))
	}
	return hex.EncodeToString(h.Sum(nil))
}
