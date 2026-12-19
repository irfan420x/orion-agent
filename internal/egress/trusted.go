// Package egress holds the trusted-egress CIDR bounds (egress/script
// contract r61, D4): the one rule function shared by config load and
// the tools' parse seam, so the two can never drift.
//
// Why bounds exist: trusted ranges count as public for the SSRF guard
// and are checked before every refusal, so an unbounded entry such as
// 0.0.0.0/0 or 127.0.0.0/8 would disable the guard entirely. The knob
// exists for a narrow deployment egress-gateway/LAN exception; the
// bounds stop guard-disablement, not operator intent.
package egress

import (
	"fmt"
	"net"
	"strings"
)

// forbidden ranges per rule, checked by intersection after the entry
// is canonicalised (host bits masked). A range that merely overlaps a
// forbidden range is rejected, not only one contained by it.
var (
	loopbackNets  = mustNets("127.0.0.0/8", "::1/128")
	metadataNets  = mustNets("169.254.169.254/32", "169.254.170.2/32", "100.100.100.200/32", "fd00:ec2::254/128", "169.254.0.0/16")
	thisNetNets   = mustNets("0.0.0.0/8", "::/128")
	linkLocalNets = mustNets("169.254.0.0/16", "fe80::/10")
	multicastNets = mustNets("224.0.0.0/4", "ff00::/8")
	// egressembed623 rule (h): ranges tools.isPublicIP refuses in
	// every mode as never a real destination, yet rules (a)-(g)
	// let an operator trust — and trusted is checked BEFORE every
	// refusal, so trusting one re-opens it. The IPv6 forms embed
	// an IPv4 (2002:7f00:1:: = 127.0.0.1, 2002:a9fe:a9fe:: =
	// metadata), so trusting the prefix would silently un-block
	// exactly the loopback/metadata targets (b)/(c) keep
	// un-trustable. Private/ULA/CGNAT/benchmarking/documentation
	// stay trustable: that LAN/egress exception is the knob.
	reservedEmbedNets = mustNets(
		"240.0.0.0/4",    // reserved, incl. 255.255.255.255
		"192.0.0.0/24",   // IETF protocol assignments
		"64:ff9b::/96",   // NAT64 well-known: embeds IPv4
		"64:ff9b:1::/48", // NAT64 local-use: embeds IPv4
		"fec0::/10",      // site-local (deprecated)
		"2002::/16",      // 6to4: embeds IPv4
		"2001::/32",      // Teredo: embeds IPv4
	)
)

func mustNets(cidrs ...string) []*net.IPNet {
	nets := make([]*net.IPNet, 0, len(cidrs))
	for _, cidr := range cidrs {
		_, n, err := net.ParseCIDR(cidr)
		if err != nil {
			panic("orion: bad egress bound CIDR " + cidr)
		}
		nets = append(nets, n)
	}
	return nets
}

// ParseTrustedCIDRs parses and bounds-checks trusted egress CIDRs
// (config trusted_egress_cidrs). An empty list is strict and valid.
// Any malformed, empty, or out-of-bounds entry is an error naming the
// entry and every rule it violates; nothing is silently skipped.
//
// Rules (D4): reject a CIDR that (a) is /0 in either family,
// (b) intersects loopback, (c) intersects a cloud-metadata address,
// (d) is broader than /8 (v4) or /16 (v6), (e) intersects
// 0.0.0.0/8 or ::/128, (f) intersects link-local, (g) intersects
// multicast, or (h) intersects a reserved/embedding never-public
// range (240/4, 192.0.0/24, NAT64, site-local, 6to4, Teredo — the
// embedding forms carry an IPv4, so trusting the prefix would
// re-open embedded loopback/metadata). IPv4-mapped entries
// (::ffff:a.b.c.d/n) with n >= 96 are
// normalised to a.b.c.d/(n-96) before the v4 rules, so a mapped
// spelling of a legitimate LAN range both validates and matches the
// 4-byte addresses the SSRF guard checks; n < 96 spans non-mapped
// space and is rejected as a mapped-form error.
func ParseTrustedCIDRs(cidrs []string) ([]*net.IPNet, error) {
	var nets []*net.IPNet
	for _, entry := range cidrs {
		n, err := parseTrustedCIDR(entry)
		if err != nil {
			return nil, err
		}
		nets = append(nets, n)
	}
	return nets, nil
}

func parseTrustedCIDR(entry string) (*net.IPNet, error) {
	trimmed := strings.TrimSpace(entry)
	if trimmed == "" {
		return nil, fmt.Errorf("trusted egress CIDR must not be empty")
	}
	ip, n, err := net.ParseCIDR(trimmed)
	if err != nil {
		return nil, fmt.Errorf("invalid trusted egress CIDR %q: %w", trimmed, err)
	}
	ones, bits := n.Mask.Size()
	// IPv4-mapped IPv6 form: a colon spelling whose address is a
	// mapped v4 address. Detect it from the unmasked address: at
	// prefix < /96 masking moves the network address off the mapped
	// prefix, so the masked net no longer looks mapped. Normalise,
	// then apply the v4 rules.
	if strings.Contains(trimmed, ":") {
		if v4 := ip.To4(); v4 != nil {
			if ones < 96 {
				return nil, fmt.Errorf("trusted egress CIDR %q rejected: IPv4-mapped form with prefix /%d (< /96) spans non-mapped space; write the IPv4 range directly", trimmed, ones)
			}
			n = &net.IPNet{IP: v4.Mask(net.CIDRMask(ones-96, 32)), Mask: net.CIDRMask(ones-96, 32)}
			ones, bits = ones-96, 32
		}
	}
	var violated []string
	if ones == 0 {
		violated = append(violated, "(a) /0 trusts every address")
	}
	if intersectsAny(n, loopbackNets) {
		violated = append(violated, "(b) intersects loopback")
	}
	if intersectsAny(n, metadataNets) {
		violated = append(violated, "(c) intersects a cloud-metadata address")
	}
	if (bits == 32 && ones < 8) || (bits == 128 && ones < 16) {
		violated = append(violated, "(d) broader than /8 (IPv4) or /16 (IPv6)")
	}
	if intersectsAny(n, thisNetNets) {
		violated = append(violated, "(e) intersects 0.0.0.0/8 or ::/128")
	}
	if intersectsAny(n, linkLocalNets) {
		violated = append(violated, "(f) intersects link-local")
	}
	if intersectsAny(n, multicastNets) {
		violated = append(violated, "(g) intersects multicast")
	}
	if intersectsAny(n, reservedEmbedNets) {
		violated = append(violated, "(h) intersects a reserved/embedding never-public range (240/4, 192.0.0/24, NAT64, site-local, 6to4, Teredo)")
	}
	if len(violated) > 0 {
		return nil, fmt.Errorf("trusted egress CIDR %q rejected by rule %s", trimmed, strings.Join(violated, ", "))
	}
	return n, nil
}

// intersectsAny reports whether n overlaps any forbidden net. CIDR
// blocks are aligned, so overlap is equivalent to either block
// containing the other's network address. Contains handles the
// family mismatch (a v4 net never contains a v6 address and vice
// versa) by returning false.
func intersectsAny(n *net.IPNet, forbidden []*net.IPNet) bool {
	for _, f := range forbidden {
		if n.Contains(f.IP) || f.Contains(n.IP) {
			return true
		}
	}
	return false
}
