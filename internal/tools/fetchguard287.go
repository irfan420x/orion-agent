package tools

// r287 web_fetch active-tab routing guard.
//
// Defect: the model answered a current-tab question ("Title") by
// web_fetch-ing the page URL — a plain HTTP re-fetch with no login
// state, no JavaScript and no tab state — instead of reading the
// active browser tab via browser snapshot/extract, and presented
// the re-fetched copy as the tab's state, unverified.
//
// Mechanism: browser session actions that have just verified the
// tab URL (sessionSnapshot success — covers snapshot and navigate's
// landed page — and a click's readable landing URL) record it here,
// secret-stripped and timestamped. web_fetch refuses, before any
// network, a URL matching that record while it is fresh, with
// actionable routing to browser action=snapshot. Fail-open by
// design: no record, a stale record, or a different URL fetches
// exactly as before — innocent fetches are never taxed.
//
// Deliberately NOT a BiDi probe inside web_fetch: session actions
// are approval-gated (always prompt); silently reading tab state
// from a network-class tool would bypass that gate and add latency
// and failure modes to every innocent fetch. Residual: a tab
// opened manually, before daemon start, or >freshness since the
// last session action has no record and cannot be guarded here;
// the web_fetch description routing rule is the cover for that.

import (
	"net/url"
	"strings"
	"sync"
	"time"
)

// activeTabFresh287 bounds how long a recorded tab URL guards
// web_fetch: the session lease idle window, after which the tab
// may well have moved and the record must not block real fetches.
const activeTabFresh287 = browserSessionLeaseIdle

var activeTab287 struct {
	mu     sync.Mutex
	key    string // normalized scheme://host/path, secrets stripped
	source string
	at     time.Time
}

// normalizeTabKey287 folds a URL to the comparison key: lower-case
// scheme/host, default port dropped, empty path = "/", trailing
// slash folded. Query/fragment/userinfo are dropped (the recorded
// copy is secret-stripped, so query comparison is impossible; a
// same-path different-query fetch is refused too — snapshot is the
// correct read of that page anyway). Non-http(s) or hostless URLs
// yield "" and never match.
//
// r324: RFC-equivalent respellings fold to the same key, or the
// guard is bypassed by respelling the tab URL — host trailing dot
// (example.com. is example.com; checkReadablePage already trims
// it), unreserved percent-escapes in the path (%7E is ~, RFC 3986
// 6.2.2.2; escape hex case folds too, %2f is %2F), and dot
// segments (/a/../page, /./page, %2e forms — the browser parser
// resolves these in the recorded URL, a model-supplied fetch URL
// need not). Reserved escapes stay encoded (%2F is not /), path
// case and double slashes stay distinct (WHATWG keeps //).
func normalizeTabKey287(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	if unescaped, err := url.PathUnescape(host); err == nil {
		host = strings.ToLower(unescaped)
	}
	host = strings.TrimRight(host, ".")
	if host == "" {
		return ""
	}
	if port := u.Port(); port != "" &&
		!((scheme == "http" && port == "80") || (scheme == "https" && port == "443")) {
		host += ":" + port
	}
	path := canonicalTabPath324(u.EscapedPath())
	if path == "" {
		path = "/"
	}
	if len(path) > 1 {
		path = strings.TrimSuffix(path, "/")
	}
	return scheme + "://" + host + path
}

// canonicalTabPath324 folds unreserved percent-escapes and escape
// hex case, then removes dot segments (RFC 3986 5.2.4) segment by
// segment. Empty segments (double slash) are preserved.
func canonicalTabPath324(path string) string {
	var b strings.Builder
	for i := 0; i < len(path); i++ {
		if path[i] == '%' && i+2 < len(path) && isHexDigit324(path[i+1]) && isHexDigit324(path[i+2]) {
			v := hexVal324(path[i+1])<<4 | hexVal324(path[i+2])
			if isUnreserved324(v) {
				b.WriteByte(v)
			} else {
				b.WriteByte('%')
				b.WriteByte(upperHex324(path[i+1]))
				b.WriteByte(upperHex324(path[i+2]))
			}
			i += 2
			continue
		}
		b.WriteByte(path[i])
	}
	segments := strings.Split(b.String(), "/")
	out := segments[:0]
	for _, seg := range segments {
		switch seg {
		case ".":
			// Drop; a trailing "/." still means the directory,
			// and the caller's trailing-slash fold equates it.
		case "..":
			// Pop the last real segment; never pop the leading
			// empty segment that anchors the path at "/".
			if len(out) > 1 {
				out = out[:len(out)-1]
			}
		default:
			out = append(out, seg)
		}
	}
	joined := strings.Join(out, "/")
	if joined == "" {
		return "/"
	}
	return joined
}

func isUnreserved324(c byte) bool {
	return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' ||
		c >= '0' && c <= '9' || c == '-' || c == '.' || c == '_' || c == '~'
}

func isHexDigit324(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}

func hexVal324(c byte) byte {
	switch {
	case c >= '0' && c <= '9':
		return c - '0'
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10
	default:
		return c - 'A' + 10
	}
}

func upperHex324(c byte) byte {
	if c >= 'a' && c <= 'f' {
		return c - 'a' + 'A'
	}
	return c
}

// recordActiveTab287 notes the tab URL a session action just
// verified. Only the normalized key is kept — never query,
// fragment or userinfo.
func recordActiveTab287(raw, source string) {
	recordActiveTabAt287(raw, source, time.Now())
}

func recordActiveTabAt287(raw, source string, at time.Time) {
	key := normalizeTabKey287(raw)
	if key == "" {
		return
	}
	activeTab287.mu.Lock()
	activeTab287.key, activeTab287.source, activeTab287.at = key, source, at
	activeTab287.mu.Unlock()
}

func clearActiveTab287() {
	activeTab287.mu.Lock()
	activeTab287.key, activeTab287.source, activeTab287.at = "", "", time.Time{}
	activeTab287.mu.Unlock()
}

// activeTabMatch287 reports whether raw is the known active tab
// and the record is still fresh.
func activeTabMatch287(raw string, now time.Time) bool {
	key := normalizeTabKey287(raw)
	if key == "" {
		return false
	}
	activeTab287.mu.Lock()
	defer activeTab287.mu.Unlock()
	return activeTab287.key == key && now.Sub(activeTab287.at) <= activeTabFresh287
}
