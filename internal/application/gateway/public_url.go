package gateway

import (
	"context"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
)

// internalRanges are the addresses a web fetch must not reach
// (9router src/shared/utils/ssrfGuard.js).
var internalRanges = func() (out []netip.Prefix) {
	for _, s := range []string{"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16", "172.16.0.0/12",
		"192.168.0.0/16", "::1/128", "::/128", "fe80::/10", "fc00::/7"} {
		out = append(out, netip.MustParsePrefix(s))
	}
	return
}()

func internalAddr(a netip.Addr) bool {
	a = a.WithZone("").Unmap()
	if b := a.As16(); a.Is6() && (strings.HasPrefix(string(b[:]), "\x00\x64\xff\x9b\x00\x00\x00\x00\x00\x00\x00\x00") ||
		string(b[:12]) == strings.Repeat("\x00", 12) && a != netip.IPv6Unspecified()) {
		// NAT64 and IPv4-compatible forms carry an IPv4 address.
		if internalAddr(netip.AddrFrom4([4]byte(b[12:]))) {
			return true
		}
	}
	for _, p := range internalRanges {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// CheckPublicURL refuses a web fetch target that is missing, malformed or
// internal, also when a public name merely resolves to an internal address.
func CheckPublicURL(ctx context.Context, raw string) error {
	if raw == "" {
		return newError(http.StatusBadRequest, "Missing required field: url")
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return newError(http.StatusBadRequest, "Invalid URL format")
	}
	blocked := newError(http.StatusBadRequest, "Blocked URL: internal host")
	host := strings.TrimRight(strings.ToLower(u.Hostname()), ".")
	switch host {
	case "localhost", "ip6-localhost", "ip6-loopback":
		return blocked
	}
	for _, s := range []string{".internal", ".local", ".localhost"} {
		if strings.HasSuffix(host, s) {
			return blocked
		}
	}
	if a, err := netip.ParseAddr(host); err == nil {
		if internalAddr(a) {
			return blocked
		}
		return nil
	}
	// A name that does not resolve is the provider's to report.
	addrs, _ := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	for _, a := range addrs {
		if internalAddr(a) {
			return newError(http.StatusBadRequest, "Blocked URL: hostname resolves to an internal host")
		}
	}
	return nil
}
