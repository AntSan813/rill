package acquisitionurl

import (
	"net/netip"
	"testing"
)

func TestPublicAddressBoundary(t *testing.T) {
	for _, raw := range []string{"0.1.2.3", "10.1.2.3", "100.64.0.1", "127.0.0.1", "169.254.169.254", "172.31.255.255", "192.0.0.10", "192.0.2.1", "192.88.99.1", "192.168.1.1", "198.18.0.1", "198.51.100.1", "203.0.113.1", "224.0.0.1", "240.0.0.1", "255.255.255.255", "::", "::1", "::ffff:127.0.0.1", "::ffff:10.0.0.1", "64:ff9b::a00:1", "64:ff9b:1::1", "100::1", "2001::1", "2001:db8::1", "2002:a00:1::", "3fff::1", "5f00::1", "fc00::1", "fe80::1", "ff02::1", "2606:4700::1%eth0"} {
		if PublicAddress(netip.MustParseAddr(raw)) {
			t.Errorf("non-public or special target accepted: %s", raw)
		}
	}
	for _, raw := range []string{"8.8.8.8", "93.184.216.34", "::ffff:8.8.8.8", "2606:4700:4700::1111"} {
		if !PublicAddress(netip.MustParseAddr(raw)) {
			t.Errorf("public target rejected: %s", raw)
		}
	}
}

func TestURLBoundaryWithoutResolvingHostnames(t *testing.T) {
	for _, raw := range []string{"https://feed.example/rss?topic=ai", "http://feed.example:80/rss", "https://feed.example:443/rss", "https://8.8.8.8/rss", "https://[2606:4700:4700::1111]/rss"} {
		if err := Validate(raw); err != nil {
			t.Errorf("valid syntax rejected: %s: %v", raw, err)
		}
	}
	for _, raw := range []string{"file:///etc/passwd", "https:feed.example/rss", "//feed.example/rss", "https://user:secret@feed.example/rss", "https://feed.example:8080/rss", "http://127.0.0.1/rss", "https://[::ffff:127.0.0.1]/rss", "https://[fe80::1%25eth0]/rss", "https://feed.example:/rss", " https://feed.example/rss"} {
		if err := Validate(raw); err == nil {
			t.Errorf("invalid target accepted: %s", raw)
		}
	}
}
