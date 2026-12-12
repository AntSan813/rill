// Package acquisitionurl defines the public-network boundary for anonymous
// source acquisition. It is deliberately separate from the server bind policy.
package acquisitionurl

import (
	"errors"
	"net/netip"
	"net/url"
	"strings"
)

var (
	ErrInvalidURL = errors.New("invalid_feed_url")
	ErrNotPublic  = errors.New("not_public_address")
)

// Validate performs no DNS lookup. Fetching must also check each resolved dial
// address and every redirect; accepting a hostname here grants no network access.
func Validate(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 2000 || u.Opaque != "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || strings.TrimSpace(raw) != raw {
		return ErrInvalidURL
	}
	if port := u.Port(); port != "" && port != "80" && port != "443" {
		return ErrInvalidURL
	}
	if strings.HasSuffix(u.Host, ":") || strings.Contains(u.Hostname(), "%") {
		return ErrInvalidURL
	}
	if addr, err := netip.ParseAddr(u.Hostname()); err == nil && !PublicAddress(addr) {
		return ErrNotPublic
	}
	return nil
}

// Conservative exclusions from the IANA special-purpose address registries:
// https://www.iana.org/assignments/iana-ipv4-special-registry/
// https://www.iana.org/assignments/iana-ipv6-special-registry/
// Protocol, translation and transition ranges are unnecessary for public RSS.
var excluded = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("3fff::/20"),
}

var globalIPv6 = netip.MustParsePrefix("2000::/3")

func PublicAddress(addr netip.Addr) bool {
	if addr.Zone() != "" {
		return false
	}
	addr = addr.Unmap()
	if !addr.IsGlobalUnicast() || addr.IsPrivate() || (addr.Is6() && !globalIPv6.Contains(addr)) {
		return false
	}
	for _, prefix := range excluded {
		if prefix.Contains(addr) {
			return false
		}
	}
	return true
}
