package tools

import (
	"context"
	"net"
	"testing"
)

// r339: embedding + site-local IPv6 ranges must not pass the
// SSRF address guard. fec0::/10 (site-local), 2002::/16 (6to4,
// embeds IPv4), 64:ff9b:1::/48 (NAT64 local-use, embeds IPv4)
// and 2001::/32 (Teredo, embeds IPv4) were all treated as
// public by isPublicIP: a redirect/subresource/fetch to
// [2002:7f00:1::] (127.0.0.1 embedded) passed the guard.
func TestBrowserEmbedAddr339NonPublic(t *testing.T) {
	refused := []string{
		"fec0::1",          // site-local
		"feff::1",          // site-local top of /10
		"2002:7f00:1::",    // 6to4 embedding 127.0.0.1
		"2002:a9fe:a9fe::", // 6to4 embedding 169.254.169.254
		"64:ff9b:1::7f00:1",
		"64:ff9b:1:0:0:0:7f00:1",
		"2001::1",                              // Teredo
		"2001:0:4136:e378:8000:63bf:3fff:fdd2", // Teredo form
	}
	for _, s := range refused {
		ip := net.ParseIP(s)
		if ip == nil {
			t.Fatalf("ParseIP(%q) failed", s)
		}
		if isPublicIP(ip, nil) {
			t.Errorf("isPublicIP(%s, nil) = true, want false", s)
		}
		if ipAllowed(ip, nil, true) {
			t.Errorf("ipAllowed(%s, nil, full) = true, want false (refused in both modes)", s)
		}
	}
	innocent := []string{
		"2001:4860:4860::8888", // Google DNS v6
		"2606:4700:4700::1111", // Cloudflare DNS v6
		"2001:db9::1",          // just outside documentation /32
		"2003::1",              // just outside 6to4 /16
		"fe80::1",              // link-local already refused below
	}
	for _, s := range innocent[:4] {
		ip := net.ParseIP(s)
		if !isPublicIP(ip, nil) {
			t.Errorf("isPublicIP(%s, nil) = false, want true (innocent public)", s)
		}
	}
	if isPublicIP(net.ParseIP(innocent[4]), nil) {
		t.Errorf("isPublicIP(fe80::1) = true, want false")
	}
	// Guard-level leg: literal embedding host refused by the
	// browser guard exactly like a loopback literal.
	g := newBrowserGuard(nil)
	if err := g.resolvePublic(context.Background(), "2002:7f00:1::"); err == nil {
		t.Errorf("resolvePublic(2002:7f00:1::) = nil, want refusal")
	}
	if err := g.resolvePublic(context.Background(), "fec0::1"); err == nil {
		t.Errorf("resolvePublic(fec0::1) = nil, want refusal")
	}
}
