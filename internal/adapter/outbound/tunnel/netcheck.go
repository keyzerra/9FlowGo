package tunnel

import (
	"context"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Online reports real internet reachability: a TCP connect to 1.1.1.1:443
// within 3s (from 9router src/lib/tunnel/shared/internetCheck.js).
func Online(ctx context.Context) bool {
	d := net.Dialer{Timeout: 3 * time.Second}
	c, err := d.DialContext(ctx, "tcp", "1.1.1.1:443")
	if err != nil {
		return false
	}
	c.Close()
	return true
}

var virtualIface = regexp.MustCompile(`(?i)^(utun|awdl|llw|anpi|bridge|gif|stf|ipsec|ap|tun|tap|vmnet|veth|docker)`)

// Fingerprint lists the non-virtual interfaces' external IPv4 addresses.
func Fingerprint() string {
	ifs, err := net.Interfaces()
	if err != nil {
		return ""
	}
	var active []string
	for _, i := range ifs {
		if virtualIface.MatchString(i.Name) || i.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := i.Addrs()
		for _, a := range addrs {
			if ipn, ok := a.(*net.IPNet); ok && ipn.IP.To4() != nil && !ipn.IP.IsLoopback() {
				active = append(active, i.Name+":"+ipn.IP.String())
			}
		}
	}
	sort.Strings(active)
	return strings.Join(active, "|")
}

// publicDNS asks public name servers: the system's may still remember that a
// new tunnel name did not exist.
var publicDNS = &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
	var d net.Dialer
	var last error
	for _, s := range []string{"1.1.1.1:53", "1.0.0.1:53", "8.8.8.8:53"} {
		c, err := d.DialContext(ctx, network, s)
		if err == nil {
			return c, nil
		}
		last = err
	}
	return nil, last
}}

func resolve(ctx context.Context, host string) []string {
	for _, r := range []*net.Resolver{publicDNS, net.DefaultResolver} {
		c, cancel := context.WithTimeout(ctx, 2*time.Second)
		ips, err := r.LookupHost(c, host)
		cancel()
		if err == nil && len(ips) > 0 {
			return ips
		}
	}
	return nil
}

var healthClient = &http.Client{Timeout: 8 * time.Second, Transport: &http.Transport{Proxy: http.ProxyFromEnvironment,
	DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		d := net.Dialer{Timeout: 5 * time.Second}
		host, port, err := net.SplitHostPort(addr)
		if err == nil && net.ParseIP(host) == nil {
			for _, ip := range resolve(ctx, host) {
				if c, err := d.DialContext(ctx, network, net.JoinHostPort(ip, port)); err == nil {
					return c, nil
				}
			}
		}
		return d.DialContext(ctx, network, addr)
	}}}

// Healthy reports whether the gateway answers at its public address
// (9router lib/tunnel/*/healthCheck.js).
func Healthy(ctx context.Context, raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return false
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(raw, "/")+"/api/health", nil)
	if err != nil {
		return false
	}
	resp, err := healthClient.Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode < 300
}
