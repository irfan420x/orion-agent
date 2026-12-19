package egress

import (
	"strings"
	"testing"
)

// egressembed623: trusted CIDRs are checked before every SSRF refusal
// (tools.isPublicIP), so a trusted prefix must not be able to re-open
// the never-public ranges by spelling: reserved 240/4 (incl.
// broadcast), IETF assignments 192.0.0/24, and the IPv6 forms that
// embed an IPv4 (NAT64, 6to4, Teredo) or are deprecated site-local —
// 2002:7f00:1:: embeds 127.0.0.1, 2002:a9fe:a9fe:: embeds the
// metadata address. Rule (h) rejects any intersection with them.
func TestEgressEmbed623ReservedEmbeddingRejected(t *testing.T) {
	for _, cidr := range []string{
		"240.0.0.0/4",        // reserved; broader-than-/8 also fires (d)
		"240.0.0.0/8",        // reserved
		"255.255.255.255/32", // limited broadcast, inside 240/4
		"192.0.0.0/24",       // IETF protocol assignments
		"192.0.0.128/25",     // inside 192.0.0/24
		"64:ff9b::/96",       // NAT64 well-known, embeds IPv4
		"64:ff9b:1::/48",     // NAT64 local-use, embeds IPv4
		"fec0::/10",          // site-local deprecated; (d) also fires
		"fec0::/16",          // inside fec0::/10
		"2002::/16",          // 6to4, embeds IPv4
		"2002:7f00::/24",     // 6to4 embedding 127.0.0.0/24
		"2001::/32",          // Teredo, embeds IPv4
		"2001:0::/32",        // Teredo spelling variant
		// Intersection, not containment: merely overlapping counts.
		"239.0.0.0/8", // multicast (g) — adjacent, must not gain (h) falsely below
	} {
		_, err := ParseTrustedCIDRs([]string{cidr})
		if err == nil {
			t.Errorf("ParseTrustedCIDRs(%q): expected rejection, got nil", cidr)
			continue
		}
		if cidr == "239.0.0.0/8" {
			if strings.Contains(err.Error(), "(h)") {
				t.Errorf("ParseTrustedCIDRs(%q): error %q wrongly names (h)", cidr, err)
			}
			continue
		}
		if !strings.Contains(err.Error(), "(h)") {
			t.Errorf("ParseTrustedCIDRs(%q): error %q does not name rule (h)", cidr, err)
		}
		if !strings.Contains(err.Error(), cidr) {
			t.Errorf("ParseTrustedCIDRs(%q): error %q does not name the entry", cidr, err)
		}
	}
}

// The knob's purpose survives: LAN / egress-gateway / benchmarking /
// documentation exceptions the existing suite pins stay allowed.
func TestEgressEmbed623InnocentsPreserved(t *testing.T) {
	for _, cidr := range []string{
		"192.168.1.0/24",
		"10.0.0.0/8",
		"172.16.0.0/12",
		"198.18.0.0/15",
		"203.0.113.0/24",
		"fd00:abcd::/48",
		"100.64.0.0/10", // CGNAT: a real egress-gateway shape; metadata inside still (c)
		"192.0.2.0/24",  // TEST-NET-1, adjacent to 192.0.0/24
		"2001:db8::/32", // documentation, adjacent to Teredo space
		"2003::/16",     // adjacent to 6to4
	} {
		if cidr == "100.64.0.0/10" {
			// Contains 100.100.100.200 metadata, so (c) rejects it;
			// a CGNAT slice without metadata must pass.
			if _, err := ParseTrustedCIDRs([]string{"100.64.0.0/11"}); err != nil {
				t.Errorf("ParseTrustedCIDRs(100.64.0.0/11): %v, want allowed", err)
			}
			continue
		}
		if _, err := ParseTrustedCIDRs([]string{cidr}); err != nil {
			t.Errorf("ParseTrustedCIDRs(%q): %v, want allowed", cidr, err)
		}
	}
}
