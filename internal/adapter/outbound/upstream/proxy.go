package upstream

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/useragent"
	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/proxypool"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// proxyClients caches one *http.Client per proxy URL so connections to the
// proxy are pooled. Each transport is a clone of the executor's base
// transport with a fixed Proxy function.
type proxyClients struct {
	mu    sync.Mutex
	base  *http.Transport
	byURL map[string]*http.Client
}

func newProxyClients(c *http.Client) *proxyClients {
	rt := c.Transport
	if n, ok := rt.(useragent.Transport); ok {
		rt = n.Base
	}
	base, ok := rt.(*http.Transport)
	if !ok || base == nil {
		base = http.DefaultTransport.(*http.Transport)
	}
	return &proxyClients{base: base, byURL: map[string]*http.Client{}}
}

func (p *proxyClients) get(raw string) (*http.Client, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if c, ok := p.byURL[raw]; ok {
		return c, nil
	}
	norm, err := proxypool.NormalizeURL(raw)
	if err != nil {
		return nil, err
	}
	u, err := url.Parse(norm)
	if err != nil {
		return nil, err
	}
	tr := p.base.Clone()
	tr.Proxy = http.ProxyURL(u)
	c := &http.Client{Transport: useragent.Wrap(tr)}
	if len(p.byURL) > 256 { // pools are few; bound the cache anyway
		for k, old := range p.byURL {
			old.CloseIdleConnections()
			delete(p.byURL, k)
		}
	}
	p.byURL[raw] = c
	return c, nil
}

type clientKey struct{}

// clientFrom returns the per-call client stored by Execute (used by helper
// requests such as the Vertex token exchange so they honour the proxy too).
func clientFrom(ctx context.Context, def *http.Client) *http.Client {
	if c, ok := ctx.Value(clientKey{}).(*http.Client); ok && c != nil {
		return c
	}
	return def
}

// errStrictProxy is returned when a strict pool is selected but unusable.
var errStrictProxy = errors.New("[ProxyFetch] Proxy required but none resolved (strictProxy=true)")

// proxyFailure words an error of a proxied call, without the credentials.
func proxyFailure(err error, route *port.ProxyRoute) error {
	msg := scrubProxy(err.Error(), route.URL)
	if route.Strict && !route.Relay {
		msg = "[ProxyFetch] Proxy required but failed (strictProxy=true): " + msg
	}
	return errors.New(msg)
}

// envProxied reports whether HTTPS_PROXY covers the host.
func envProxied(host string) bool {
	u, err := http.ProxyFromEnvironment(&http.Request{URL: &url.URL{Scheme: "https", Host: host}})
	return err == nil && u != nil
}

// routeClient picks the client for host under route. proxied reports whether
// the returned client goes through the route's proxy. Without a host the
// client decides for every request it sends.
func (e *HTTPExecutor) routeClient(route *port.ProxyRoute, host string) (c *http.Client, proxied bool, err error) {
	if e.preview != nil {
		return e.preview, false, nil
	}
	if route == nil {
		return e.Client, false, nil
	}
	if host == "" {
		c := *e.Client
		c.Transport = perHost{e, route}
		if route.Relay {
			c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		}
		return &c, true, nil
	}
	if route.URL == "" {
		if route.Strict && !envProxied(host) {
			return nil, false, errStrictProxy
		}
		return e.Client, false, nil
	}
	if !route.Relay && proxypool.Bypass(route.NoProxy, host) { // a relay takes every host
		return e.routeClient(route.Bypassed(), host)
	}
	if route.Relay {
		c, err = e.proxies.relay(route.URL, route.RelaySecret)
	} else {
		c, err = e.proxies.get(route.URL)
	}
	if err != nil {
		if !route.MayGoDirect() {
			return nil, false, errStrictProxy
		}
		return e.Client, false, nil
	}
	return c, true, nil
}

// perHost applies a route to each request: hosts in NoProxy skip the proxy,
// and an unreachable one is left out unless the route forbids it.
type perHost struct {
	e     *HTTPExecutor
	route *port.ProxyRoute
}

func (t perHost) RoundTrip(req *http.Request) (*http.Response, error) {
	c, proxied, err := t.e.routeClient(t.route, req.URL.Hostname())
	if err != nil {
		return nil, err
	}
	trip := func(c *http.Client, req *http.Request) (*http.Response, error) {
		if c.Transport == nil {
			return http.DefaultTransport.RoundTrip(req)
		}
		return c.Transport.RoundTrip(req)
	}
	resp, err := trip(c, req)
	if err == nil || !proxied {
		return resp, err
	}
	if t.route.MayGoDirect() && req.Context().Err() == nil && isProxyError(err) && (req.Body == nil || req.GetBody != nil) {
		retry := req.Clone(req.Context())
		if req.GetBody != nil {
			if retry.Body, err = req.GetBody(); err != nil {
				return nil, err
			}
		}
		return trip(t.e.Client, retry)
	}
	return nil, proxyFailure(err, t.route)
}

// isProxyError reports transport errors raised while reaching or
// negotiating with the proxy, before the request was forwarded upstream,
// so retrying direct cannot duplicate an upstream call.
func isProxyError(err error) bool {
	var op *net.OpError
	if errors.As(err, &op) && op.Op == "proxyconnect" {
		return true
	}
	var rc *relayConnectError
	if errors.As(err, &rc) {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "socks connect") || strings.Contains(msg, "proxyconnect")
}

// ProxyTester implements port.ProxyTester with a HEAD request through the proxy.
type ProxyTester struct{}

var _ port.ProxyTester = ProxyTester{}

// DefaultProxyTestURL matches the original's test target.
const DefaultProxyTestURL = "https://google.com/"

func (ProxyTester) Test(ctx context.Context, proxyURL, testURL string, timeout time.Duration) port.ProxyTestResult {
	norm, err := proxypool.NormalizeURL(proxyURL)
	if err != nil {
		return port.ProxyTestResult{Status: 400, Error: "Invalid proxy URL: " + strings.TrimPrefix(err.Error(), shared.ErrInvalid.Error()+": ")}
	}
	u, _ := url.Parse(norm)
	if testURL == "" {
		testURL = DefaultProxyTestURL
	}
	if timeout <= 0 {
		timeout = 8 * time.Second
	}
	if timeout > 30*time.Second {
		timeout = 30 * time.Second
	}
	tr := &http.Transport{
		Proxy:               http.ProxyURL(u),
		DialContext:         (&net.Dialer{Timeout: timeout}).DialContext,
		TLSHandshakeTimeout: timeout,
		DisableKeepAlives:   true,
	}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, Timeout: timeout}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, testURL, nil)
	if err != nil || (req.URL.Scheme != "http" && req.URL.Scheme != "https") || req.URL.Host == "" {
		return port.ProxyTestResult{Status: 500, Error: "invalid test URL (http or https required)"}
	}
	req.Header.Set("User-Agent", "9Router")
	start := time.Now()
	resp, err := client.Do(req)
	return testResult(resp, err, start, norm, "Proxy test timed out")
}

// testResult reads a finished test: only a 2xx answer (after redirects)
// proves that traffic gets through.
func testResult(resp *http.Response, err error, start time.Time, proxyURL, timedOut string) port.ProxyTestResult {
	ms := time.Since(start).Milliseconds()
	if err != nil {
		msg := scrubProxy(err.Error(), proxyURL) // it may carry credentials
		var ne net.Error
		if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &ne) && ne.Timeout() {
			msg = timedOut
		}
		return port.ProxyTestResult{Status: 500, LatencyMs: ms, Error: msg}
	}
	resp.Body.Close()
	return port.ProxyTestResult{OK: resp.StatusCode >= 200 && resp.StatusCode < 300, Status: resp.StatusCode,
		StatusText: http.StatusText(resp.StatusCode), LatencyMs: ms}
}

func scrubProxy(msg, proxyURL string) string {
	if proxyURL != "" {
		msg = strings.ReplaceAll(msg, proxyURL, proxypool.RedactURL(proxyURL))
	}
	if u, err := url.Parse(proxyURL); err == nil && u.User != nil {
		if pw, ok := u.User.Password(); ok && pw != "" {
			msg = strings.ReplaceAll(msg, pw, "****")
		}
	}
	return msg
}

// relay returns the cached client that sends requests through a relay.
func (p *proxyClients) relay(relayURL, secret string) (*http.Client, error) {
	key := "relay\x00" + relayURL + "\x00" + secret
	p.mu.Lock()
	defer p.mu.Unlock()
	if c, ok := p.byURL[key]; ok {
		return c, nil
	}
	c, err := newRelayClient(&http.Client{Transport: p.base.Clone()}, relayURL, secret)
	if err != nil {
		return nil, err
	}
	c.Transport = useragent.Wrap(c.Transport)
	if len(p.byURL) > 256 {
		for k, old := range p.byURL {
			old.CloseIdleConnections()
			delete(p.byURL, k)
		}
	}
	p.byURL[key] = c
	return c, nil
}

// tlsOrRouteClient prefers the impersonating utls client for providers whose
// upstream gate keys on the ClientHello, falling back to routeClient for
// plain HTTP, relay routes, and providers without a TLS profile.
func (e *HTTPExecutor) tlsOrRouteClient(call port.UpstreamCall, req *http.Request) (*http.Client, bool, error) {
	if req.URL.Scheme == "https" && e.preview == nil {
		if c, proxied, err := utlsClientFor(utlsProfile(call), call.Proxy, req.URL.Hostname()); c != nil || err != nil {
			return c, proxied, err
		}
	}
	return e.routeClient(call.Proxy, req.URL.Hostname())
}
