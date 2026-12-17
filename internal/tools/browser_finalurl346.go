package tools

import (
	"context"
	"fmt"
	"net/url"
	"strings"
)

// r346: drivePage's final-URL sanity was fail-open. It read
// `if u, err := url.Parse(page.URL); err == nil { switch scheme }`,
// so an unparseable final URL (the extract script truncates
// location.href at 4096 chars, which can mangle a long URL into
// unparseable form) skipped the check and its content was
// returned, and an http/https final URL was never re-checked
// against the guard — a private-literal/credentialed landing
// that interception missed was reported as a normal page. This
// is the last net; it must fail closed like the session
// snapshot's checkReadablePage does.
//
// No fresh DNS here (failure analysis, r346 run 3): re-resolving
// the final host at report time is environment-dependent — a
// fake-IP resolver (198.18.0.0/15 answers) refused an innocent
// data: page whose fake final host was never fetched. Hostnames
// were already verdict-checked per intercepted request and the
// verdict is cached in the guard; this net enforces parse,
// scheme, credentials, host presence, IP-literal publicness
// (incl. inet_aton forms) and any cached refusal. Residual: a
// hostname landing that somehow bypassed interception entirely
// and resolves private is not re-resolved here — interception
// remains the primary guard, as before.
//
// Innocent path unchanged: public http/https, data: and about:
// landings pass exactly as before. Refusals never echo the raw
// final URL (it may carry credentials).
func checkBrowserFinalURL346(_ context.Context, guard *browserGuard, raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("page ended on an unparseable URL, refusing its content")
	}
	switch strings.ToLower(u.Scheme) {
	case "data", "about":
		return nil
	case "http", "https":
	default:
		return fmt.Errorf("page ended on disallowed scheme %q, refusing its content", u.Scheme)
	}
	if u.Host == "" || u.User != nil {
		return fmt.Errorf("page ended on a URL with no host or embedded credentials, refusing its content")
	}
	host := stripFetchHost(u.Host)
	if ip, ok := parseBrowserHostIP(host); ok {
		if !ipAllowed(ip, guard.trusted, guard.allowPrivate) {
			return fmt.Errorf("page ended on a non-public address, refusing its content")
		}
		return nil
	}
	guard.mu.Lock()
	verdict, cached := guard.verdict[host]
	guard.mu.Unlock()
	if cached && verdict != nil {
		return fmt.Errorf("page ended on a host the guard refused, refusing its content")
	}
	return nil
}
