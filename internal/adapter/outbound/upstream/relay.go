package upstream

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/proxypool"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// Relay wire protocol (shared with the worker templates in relaydeploy).
const (
	HeaderRelayTarget = "X-Relay-Target" // scheme://host[:port] of the real upstream
	HeaderRelayPath   = "X-Relay-Path"   // path + query
	HeaderRelayAuth   = "X-Relay-Auth"   // shared secret
	HeaderRelayError  = "X-Relay-Error"  // set by the worker on its own errors
)

// relayTransport sends every request to a relay endpoint, naming the real
// target in headers. Used as an http.Client transport so helper calls made
// while building a request (Vertex token exchange) go through the relay too.
type relayTransport struct {
	base   http.RoundTripper
	relay  *url.URL
	secret string
}

// relayConnectError marks a failure to reach the relay itself (the request
// never left for the upstream, so a direct retry cannot duplicate it).
type relayConnectError struct{ err error }

func (e *relayConnectError) Error() string { return "relay unreachable: " + e.err.Error() }
func (e *relayConnectError) Unwrap() error { return e.err }

func (t *relayTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	out := req.Clone(req.Context())
	out.Header = req.Header.Clone()
	out.Header.Set(HeaderRelayTarget, req.URL.Scheme+"://"+req.URL.Host)
	out.Header.Set(HeaderRelayPath, req.URL.RequestURI())
	out.Header.Del(HeaderRelayAuth)
	if t.secret != "" {
		out.Header.Set(HeaderRelayAuth, t.secret)
	}
	u := *t.relay
	out.URL, out.Host = &u, ""
	resp, err := t.base.RoundTrip(out)
	if err != nil {
		var op *net.OpError
		var dns *net.DNSError
		if (errors.As(err, &op) && op.Op == "dial") || errors.As(err, &dns) {
			return nil, &relayConnectError{err}
		}
		return nil, err
	}
	return resp, nil
}

func newRelayClient(base *http.Client, relayURL, secret string) (*http.Client, error) {
	u, err := url.Parse(relayURL)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("invalid relay URL")
	}
	rt := base.Transport
	if rt == nil {
		rt = http.DefaultTransport
	}
	c := *base
	c.Transport = &relayTransport{base: rt, relay: u, secret: secret}
	// The relay forwards redirects as-is; never follow one to another host
	// with the relay headers attached.
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &c, nil
}

// TestRelay fetches testURL through the relay worker.
func (ProxyTester) TestRelay(ctx context.Context, relayURL, secret, testURL string, timeout time.Duration) port.ProxyTestResult {
	if testURL == "" {
		testURL = DefaultRelayTestURL
	}
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	if timeout > 60*time.Second {
		timeout = 60 * time.Second
	}
	relayURL, err := proxypool.NormalizeRelayURL(relayURL)
	if err != nil {
		return port.ProxyTestResult{Status: 500, Error: strings.TrimPrefix(err.Error(), shared.ErrInvalid.Error()+": ")}
	}
	tr := &http.Transport{DialContext: (&net.Dialer{Timeout: timeout}).DialContext, TLSHandshakeTimeout: timeout, DisableKeepAlives: true}
	defer tr.CloseIdleConnections()
	client, err := newRelayClient(&http.Client{Transport: tr, Timeout: timeout}, relayURL, secret)
	if err != nil {
		return port.ProxyTestResult{Status: 500, Error: err.Error()}
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, testURL, nil)
	if err != nil || (req.URL.Scheme != "https" && req.URL.Scheme != "http") || req.URL.Host == "" {
		return port.ProxyTestResult{Status: 500, Error: "invalid test URL (http or https required)"}
	}
	start := time.Now()
	resp, err := client.Do(req)
	if err == nil && resp.Header.Get(HeaderRelayError) != "" {
		resp.Body.Close()
		return port.ProxyTestResult{Status: resp.StatusCode, LatencyMs: time.Since(start).Milliseconds(),
			Error: "relay refused the request: " + resp.Header.Get(HeaderRelayError)}
	}
	return testResult(resp, err, start, "", "Relay test timed out")
}

// DefaultRelayTestURL is what the original fetches through a relay.
const DefaultRelayTestURL = "https://httpbin.org/get"
