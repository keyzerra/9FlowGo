// Package upstream implements provider-specific HTTP clients. This file ports
// the "wire-faithful" TLS client material from 9router's claudeTlsClient.js,
// grokTlsClient.js and opencodeTlsClient.js: the captured cipher/curve/sigalgs
// lists, Claude Code's request-header order and casing, the UA strings, and the
// proxy-key scheme wreq-js uses to pin a tunnel session.
//
// IMPORTANT — ClientHello byte-faithfulness is NOT reproducible in Go's
// stdlib. The JS sources push those lists through the native wreq-js addon
// (BoringSSL), which emits a deterministic Chrome/Bun/Claude Code ClientHello
// (grease, extension permutation, key-share order) whose JA4 hash is what the
// upstream gate keys on (e.g. opencode's 5b57614c22b0). Go's crypto/tls builds
// its own ClientHello and does not expose extension ordering or all grease
// options. So this port provides the same *policy* (lists, header order, UA)
// on top of stock Go TLS; the wire fingerprint will differ and the opencode
// free-tier gate, Cloudflare, etc. may still reject it.
// ponytail: wire this material through a utls/utls-mirror (Go port of BoringSSL
// clienthello building) to restore fingerprint parity; add when an executor
// wires a TLS-gated provider and the gate rejects stock TLS.

package upstream

import (
	"crypto/tls"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// ── Claude Code wire-faithful material (claudeTlsClient.js) ──────────────────

// ClaudeCipherList mirrors the cipherList of CLAUDE_CODE_TLS_OPTIONS — the
// captured ClientHello of Claude Code 2.1.337 → api.anthropic.com. Kept
// verbatim as the source of truth even though Go emits its own order.
var ClaudeCipherList = []string{
	"TLS_AES_128_GCM_SHA256",
	"TLS_AES_256_GCM_SHA384",
	"TLS_CHACHA20_POLY1305_SHA256",
	"ECDHE-ECDSA-AES128-GCM-SHA256",
	"ECDHE-RSA-AES128-GCM-SHA256",
	"ECDHE-ECDSA-AES256-GCM-SHA384",
	"ECDHE-RSA-AES256-GCM-SHA384",
	"ECDHE-ECDSA-CHACHA20-POLY1305",
	"ECDHE-RSA-CHACHA20-POLY1305",
	"ECDHE-ECDSA-AES128-SHA",
	"ECDHE-RSA-AES128-SHA",
	"ECDHE-ECDSA-AES256-SHA",
	"ECDHE-RSA-AES256-SHA",
	"AES128-GCM-SHA256",
	"AES256-GCM-SHA384",
	"AES128-SHA",
	"AES256-SHA",
}

// ClaudeCurveList mirrors the curvesList "X25519MLKEM768:X25519:P-256:P-384".
var ClaudeCurveList = []tls.CurveID{tls.X25519MLKEM768, tls.X25519, tls.CurveP256, tls.CurveP384}

// OpencodeCipherList mirrors OPENCODE_CIPHER_LIST — the BoringSSL/Chrome-family
// list Bun sends; only its hash is compared, so it must stay verbatim.
var OpencodeCipherList = []string{
	"TLS_AES_128_GCM_SHA256",
	"TLS_AES_256_GCM_SHA384",
	"TLS_CHACHA20_POLY1305_SHA256",
	"ECDHE-ECDSA-AES128-GCM-SHA256",
	"ECDHE-RSA-AES128-GCM-SHA256",
	"ECDHE-ECDSA-AES256-GCM-SHA384",
	"ECDHE-RSA-AES256-GCM-SHA384",
	"ECDHE-ECDSA-CHACHA20-POLY1305",
	"ECDHE-RSA-CHACHA20-POLY1305",
	"ECDHE-ECDSA-AES128-SHA",
	"ECDHE-RSA-AES128-SHA",
	"ECDHE-ECDSA-AES256-SHA",
	"ECDHE-RSA-AES256-SHA",
	"AES128-GCM-SHA256",
	"AES256-GCM-SHA384",
	"AES128-SHA",
	"AES256-SHA",
}

// GrokTLSUserAgent must match the browser that earned a pasted cf_clearance
// cookie (grokTlsClient.js GROK_TLS_USER_AGENT).
const GrokTLSUserAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/155.0.0.0 Safari/537.36"

// GrokTLSBrowser / GrokTLSOS are the emulated browser/os handled by wreq-js;
// recorded here as policy (Go cannot emit the handshake).
const (
	GrokTLSBrowser = "chrome_146"
	GrokTLSOs      = "macos"
)

// ClaudeCodeHeaderOrder is CLAUDE_CODE_HEADER_ORDER — the request-header order
// and casing Claude Code 2.1.337 writes. Unknown headers retain their order
// after these.
var ClaudeCodeHeaderOrder = []string{
	"Accept",
	"Authorization",
	"Content-Type",
	"User-Agent",
	"X-Claude-Code-Session-Id",
	"X-Stainless-Arch",
	"X-Stainless-Lang",
	"X-Stainless-OS",
	"X-Stainless-Package-Version",
	"X-Stainless-Retry-Count",
	"X-Stainless-Runtime",
	"X-Stainless-Runtime-Version",
	"X-Stainless-Timeout",
	"anthropic-beta",
	"anthropic-dangerous-direct-browser-access",
	"anthropic-dispatch-id",
	"anthropic-version",
	"x-app",
	"x-claude-1p-request-class",
	"x-claude-code-prompt-id",
	"x-claude-code-request-class",
	"x-claude-code-sandy-plover",
	"x-client-request-id",
	"Connection",
	"Host",
	"Accept-Encoding",
	"Content-Length",
}

// ClaudeCodeAcceptEncoding is CLAUDE_CODE_ACCEPT_ENCODING.
const ClaudeCodeAcceptEncoding = "gzip, deflate, br, zstd"

// ClaudeCodePoolIdleTimeout wraps CLAUDE_TLS_POOL_IDLE_TIMEOUT_MS (env override
// not wired in Go) — idle TTL for the Claude pool.
const ClaudeCodePoolIdleTimeout = 90 * time.Second

// NameValue is an ordered header pair.
type NameValue struct {
	Name  string
	Value string
}

var canonicalClaudeName = map[string]string{}
var claudeHeaderOrderLower = make([]string, 0, len(ClaudeCodeHeaderOrder))

func init() {
	for _, n := range ClaudeCodeHeaderOrder {
		l := strings.ToLower(n)
		canonicalClaudeName[l] = n
		claudeHeaderOrderLower = append(claudeHeaderOrderLower, l)
	}
}

// OrderClaudeHeaders mirrors orderClaudeHeaders: group headers by lowercased
// name, fill Host / Connection / Accept-Encoding / Content-Length, then emit in
// Claude Code's order (unknowns after, canonicalized).
func OrderClaudeHeaders(h http.Header, host string, body []byte) []NameValue {
	byName := map[string]NameValue{}
	for name, values := range h {
		if len(values) == 0 {
			continue
		}
		byName[strings.ToLower(name)] = NameValue{Name: name, Value: values[0]}
	}
	if _, ok := byName["connection"]; !ok {
		byName["connection"] = NameValue{Name: "Connection", Value: "keep-alive"}
	}
	if host != "" {
		byName["host"] = NameValue{Name: "Host", Value: host}
	}
	if _, ok := byName["accept-encoding"]; !ok {
		byName["accept-encoding"] = NameValue{Name: "Accept-Encoding", Value: ClaudeCodeAcceptEncoding}
	}
	if body != nil {
		byName["content-length"] = NameValue{Name: "Content-Length", Value: itoa(len(body))}
	}

	ordered := make([]NameValue, 0, len(byName))
	for i, lower := range claudeHeaderOrderLower {
		if e, ok := byName[lower]; ok {
			ordered = append(ordered, NameValue{Name: ClaudeCodeHeaderOrder[i], Value: e.Value})
			delete(byName, lower)
		}
	}
	for lower, e := range byName {
		name := e.Name
		if c, ok := canonicalClaudeName[lower]; ok {
			name = c
		}
		ordered = append(ordered, NameValue{Name: name, Value: e.Value})
	}
	return ordered
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

// ── Proxy keying (opencodeTlsClient.js / claudeTlsClient.js proxyKey) ────────

// ProxyKey normalizes a proxy URL to scheme://host:port, stripping credentials
// so identity never surfaces in cache keys or logs. "" is the direct path.
func ProxyKey(proxyURL string) string {
	raw := strings.TrimSpace(proxyURL)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "proxy" // unverifiable — treat raw as its own key
	}
	key := u.Scheme + "://" + u.Hostname()
	if u.Port() != "" {
		key += ":" + u.Port()
	}
	return key
}

// ── TLS client builders ──────────────────────────────────────────────────────

// NewClaudeTLSClient builds an *http.Client for api.anthropic.com carrying the
// Claude Code TLS policy (TLS 1.2–1.3, captured cipher/curve set, HTTP/1.1
// ALPN) plus a proxy-following transport.
//
// ponytail: the ClientHello wire bytes diverge from Claude Code (Go builds its
// own handshake); the list/order policy is preserved. Wire a utls transport to
// restore fingerprint parity.
func NewClaudeTLSClient(idle time.Duration, proxy func(*http.Request) (*url.URL, error)) *http.Client {
	transport := &http.Transport{
		TLSClientConfig:    tlsConfigFromLists(ClaudeCipherList, ClaudeCurveList, true),
		MaxIdleConns:       100,
		IdleConnTimeout:    idle,
		Proxy:              proxy,
		ForceAttemptHTTP2:  false,
		DisableCompression: true,
	}
	return &http.Client{Transport: transport, Timeout: 0}
}

// NewOpencodeTLSClient builds a client for the opencode free tier carrying the
// OPENCODE_CIPHER_LIST policy. proxyUrl, when set, routes the TLS connection
// through that proxy (wreq-js tunneled at the transport; here via http.ProxyURL).
//
// ponytail: JA4 cipher-list hash 5b57614c22b0 is not reproducible; Go emits its
// own cipher ordering. Wire a utls transport to restore the gate pass.
func NewOpencodeTLSClient(proxyUrl string, timeout time.Duration) *http.Client {
	transport := &http.Transport{
		TLSClientConfig:    tlsConfigFromLists(OpencodeCipherList, nil, false),
		IdleConnTimeout:    90 * time.Second,
		DisableCompression: true,
		Proxy:              func(*http.Request) (*url.URL, error) { return proxyURL(proxyUrl), nil },
	}
	return &http.Client{Transport: transport, Timeout: timeout}
}

// ── Tooling ──────────────────────────────────────────────────────────────────

var cloudflareChallenge = regexp.MustCompile(`(?i)just a moment|attention required|cf-mitigated`)

// IsCloudflareChallenge mirrors grokTlsClient.js isCloudflareChallenge: true
// when a response body is a Cloudflare interstitial marker.
func IsCloudflareChallenge(text string) bool {
	return cloudflareChallenge.MatchString(text)
}

// tlsConfigFromLists maps the source cipher-name list onto a stock Go
// tls.Config. TLS 1.3 suites are included by name so Go sends them (its own
// order); the rest populate CipherSuites for TLS 1.2.
func tlsConfigFromLists(cipherNames []string, curves []tls.CurveID, tls12to13 bool) *tls.Config {
	idOf := map[string]uint16{
		"TLS_AES_128_GCM_SHA256":        tls.TLS_AES_128_GCM_SHA256,
		"TLS_AES_256_GCM_SHA384":        tls.TLS_AES_256_GCM_SHA384,
		"TLS_CHACHA20_POLY1305_SHA256":  tls.TLS_CHACHA20_POLY1305_SHA256,
		"ECDHE-ECDSA-AES128-GCM-SHA256": tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256,
		"ECDHE-RSA-AES128-GCM-SHA256":   tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256,
		"ECDHE-ECDSA-AES256-GCM-SHA384": tls.TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384,
		"ECDHE-RSA-AES256-GCM-SHA384":   tls.TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384,
		"ECDHE-ECDSA-CHACHA20-POLY1305": tls.TLS_ECDHE_ECDSA_WITH_CHACHA20_POLY1305_SHA256,
		"ECDHE-RSA-CHACHA20-POLY1305":   tls.TLS_ECDHE_RSA_WITH_CHACHA20_POLY1305_SHA256,
		"ECDHE-ECDSA-AES128-SHA":        tls.TLS_ECDHE_ECDSA_WITH_AES_128_CBC_SHA,
		"ECDHE-RSA-AES128-SHA":          tls.TLS_ECDHE_RSA_WITH_AES_128_CBC_SHA,
		"ECDHE-ECDSA-AES256-SHA":        tls.TLS_ECDHE_ECDSA_WITH_AES_256_CBC_SHA,
		"ECDHE-RSA-AES256-SHA":          tls.TLS_ECDHE_RSA_WITH_AES_256_CBC_SHA,
		"AES128-GCM-SHA256":             tls.TLS_RSA_WITH_AES_128_GCM_SHA256,
		"AES256-GCM-SHA384":             tls.TLS_RSA_WITH_AES_256_GCM_SHA384,
		"AES128-SHA":                    tls.TLS_RSA_WITH_AES_128_CBC_SHA,
		"AES256-SHA":                    tls.TLS_RSA_WITH_AES_256_CBC_SHA,
	}
	cfg := &tls.Config{}
	if tls12to13 {
		cfg.MinVersion = tls.VersionTLS12
		cfg.MaxVersion = tls.VersionTLS13
	}
	if curves != nil {
		cfg.CurvePreferences = curves
	}
	for _, name := range cipherNames {
		if id, ok := idOf[name]; ok {
			cfg.CipherSuites = append(cfg.CipherSuites, id)
		}
	}
	cfg.NextProtos = []string{"http/1.1"}
	return cfg
}

// proxyURL returns a proxied-URL func for the resolved proxy scheme.
func proxyURL(raw string) *url.URL {
	r := strings.TrimSpace(raw)
	if r == "" {
		return nil
	}
	u, err := url.Parse(r)
	if err != nil {
		return nil
	}
	return u
}
