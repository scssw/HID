package tun

import (
	"net/netip"
	"testing"
)

func TestGatewayAddr(t *testing.T) {
	opts := Options{
		Inet4Address: []netip.Prefix{netip.MustParsePrefix("172.19.0.1/28")},
		Inet6Address: []netip.Prefix{netip.MustParsePrefix("fdfe:dcba:9876::1/126")},
	}
	if got := opts.Inet4GatewayAddr(); got != netip.MustParseAddr("172.19.0.2") {
		t.Fatalf("expected IPv4 gateway 172.19.0.2, got %s", got)
	}
	if got := opts.Inet6GatewayAddr(); got != netip.MustParseAddr("fdfe:dcba:9876::2") {
		t.Fatalf("expected IPv6 gateway fdfe:dcba:9876::2, got %s", got)
	}
}
