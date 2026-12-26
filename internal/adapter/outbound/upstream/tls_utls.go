package upstream

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	utls "github.com/refraction-networking/utls"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/proxypool"
)

// This file is the utls ClientHello builder for the three "wire-faithful" TLS
// clients of 9router (claudeTlsClient.js, opencodeTlsClient.js,
// grokTlsClient.js). wreq-js (BoringSSL) emits the captured ClientHello of each
// client; utls is Go's BoringSSL-family ClientHello builder and lets us pin
// cipher order, curve order, extension order and grease presence, which is what
// JA4 keys on.
//
// The spec below is assembled from the JS TLS options, in the order the source
// lists them (extensionPermutation), with the grease/permute knobs honoured.

// utlsTLSConfig mirrors the TLS option block of the JS client.
type utlsTLSConfig struct {
	CipherNames     []string
	Curves          []utls.CurveID
	SignatureAlgs   []utls.SignatureScheme
	ExtensionOrder  []uint16
	ALPN            []string
	EnableGrease    bool
	PermuteExts     bool
	TLSVersions     []uint16
	ServerName      string
	CertCompression []utls.CertCompressionAlgo
	EnableSCT       bool
	EnableOCSP      bool
	EnableTicket    bool
	EnablePSK       bool
	EnablePSKMode   bool
	EnableReneg     bool
	EnableEMS       bool
	EnableECHGrease bool
}

// ClaudeTLSConfig is the CLAUDE_CODE_TLS_OPTIONS block of claudeTlsClient.js.
func ClaudeTLSConfig() utlsTLSConfig {
	return utlsTLSConfig{
		CipherNames:    ClaudeCipherList,
		Curves:         []utls.CurveID{utls.X25519MLKEM768, utls.X25519, utls.CurveP256, utls.CurveP384},
		SignatureAlgs:  claudeSignatureAlgs,
		ExtensionOrder: []uint16{0, 23, 65281, 10, 11, 35, 16, 5, 13, 18, 51, 45, 43},
		ALPN:           []string{"http/1.1"},
		EnableGrease:   false,
		PermuteExts:    false,
		EnableSCT:      true,
		EnableOCSP:     true,
		EnableTicket:   true,
		EnablePSK:      true,
		EnablePSKMode:  true,
		EnableReneg:    true,
		EnableEMS:      true,
		TLSVersions:    []uint16{utls.VersionTLS12, utls.VersionTLS13},
	}
}

// claudeSignatureAlgs is sigalgsList from claudeTlsClient.js.
// ecdsa_secp256r1_sha256:rsa_pss_rsae_sha256:rsa_pkcs1_sha256:
// ecdsa_secp384r1_sha384:rsa_pss_rsae_sha384:rsa_pkcs1_sha384:
// rsa_pss_rsae_sha512:rsa_pkcs1_sha512:ed25519:ecdsa_secp521r1_sha512:rsa_pkcs1_sha1
var claudeSignatureAlgs = []utls.SignatureScheme{
	utls.ECDSAWithP256AndSHA256,
	utls.PSSWithSHA256,
	utls.PKCS1WithSHA256,
	utls.ECDSAWithP384AndSHA384,
	utls.PSSWithSHA384,
	utls.PKCS1WithSHA384,
	utls.PSSWithSHA512,
	utls.PKCS1WithSHA512,
	utls.Ed25519,
	utls.ECDSAWithP521AndSHA512,
	utls.PKCS1WithSHA1,
}

// OpencodeTLSConfig is the OPENCODE_CIPHER_LIST block of opencodeTlsClient.js:
// only cipherList is pinned there; wreq-js fills the rest with its BoringSSL
// defaults (the Bun/Chrome family greeting). The list order is all JA4 checks.
func OpencodeTLSConfig() utlsTLSConfig {
	return utlsTLSConfig{
		CipherNames:   OpencodeCipherList,
		Curves:        []utls.CurveID{utls.X25519MLKEM768, utls.X25519, utls.CurveP256, utls.CurveP384},
		SignatureAlgs: chromeSignatureAlgs,
		ALPN:          []string{"http/1.1"}, // see utlsDialer: no h2 on this path
		EnableGrease:  true,
		PermuteExts:   true,
		EnableSCT:     true,
		EnableOCSP:    true,
		EnableTicket:  true,
		EnablePSKMode: true,
		EnableReneg:   true,
		EnableEMS:     true,
		TLSVersions:   []uint16{utls.VersionTLS13, utls.VersionTLS12},
	}
}

// chromeSignatureAlgs is the Chrome/BoringSSL default order.
var chromeSignatureAlgs = []utls.SignatureScheme{
	utls.ECDSAWithP256AndSHA256,
	utls.PSSWithSHA256,
	utls.PKCS1WithSHA256,
	utls.ECDSAWithP384AndSHA384,
	utls.PSSWithSHA384,
	utls.PKCS1WithSHA384,
	utls.PSSWithSHA512,
	utls.PKCS1WithSHA512,
	utls.PKCS1WithSHA1,
	utls.ECDSAWithSHA1,
}

// BuildClientHelloSpec assembles the utls spec for cfg. Extension order is the
// source's extensionPermutation when set (the captured Claude Code wire); when
// unset the Chrome-family order is used with random grease.
func BuildClientHelloSpec(cfg utlsTLSConfig) *utls.ClientHelloSpec {
	spec := &utls.ClientHelloSpec{
		TLSVersMin:         utls.VersionTLS12,
		TLSVersMax:         utls.VersionTLS13,
		CipherSuites:       cipherSuiteIDs(cfg.CipherNames, true),
		CompressionMethods: []byte{0},
	}
	if len(cfg.TLSVersions) > 0 {
		spec.TLSVersMin = cfg.TLSVersions[len(cfg.TLSVersions)-1]
		spec.TLSVersMax = cfg.TLSVersions[0]
		if spec.TLSVersMin > spec.TLSVersMax {
			spec.TLSVersMin, spec.TLSVersMax = spec.TLSVersMax, spec.TLSVersMin
		}
	}

	ext := func(id uint16) utls.TLSExtension {
		switch id {
		case 0: // server_name
			return &utls.SNIExtension{ServerName: cfg.ServerName}
		case 5: // status_request
			return &utls.StatusRequestExtension{}
		case 10: // supported_groups
			return &utls.SupportedCurvesExtension{Curves: curvesOrDefault(cfg.Curves)}
		case 11: // ec_point_formats
			return &utls.SupportedPointsExtension{SupportedPoints: []byte{0}}
		case 13: // signature_algorithms
			return &utls.SignatureAlgorithmsExtension{SupportedSignatureAlgorithms: sigsOrDefault(cfg.SignatureAlgs)}
		case 16: // application_layer_protocol_negotiation
			return &utls.ALPNExtension{AlpnProtocols: alpnOrDefault(cfg.ALPN)}
		case 18: // signed_certificate_timestamp
			return &utls.SCTExtension{}
		case 23: // extended_master_secret
			return &utls.ExtendedMasterSecretExtension{}
		case 35: // session_ticket
			return &utls.SessionTicketExtension{}
		case 43: // supported_versions
			return &utls.SupportedVersionsExtension{Versions: supportedVersions(cfg.TLSVersions)}
		case 45: // psk_key_exchange_modes
			return &utls.PSKKeyExchangeModesExtension{Modes: []uint8{utls.PskModeDHE}}
		case 51: // key_share
			return &utls.KeyShareExtension{KeyShares: keysharesOrDefault(cfg.Curves)}
		case 65281: // renegotiation_info
			return &utls.RenegotiationInfoExtension{Renegotiation: utls.RenegotiateOnceAsClient}
		}
		return nil
	}

	order := cfg.ExtensionOrder
	if len(order) == 0 {
		// Chrome-family order (wreq-js default for the opencode/grok clients).
		order = []uint16{0, 10, 11, 35, 16, 5, 13, 51, 45, 43, 18, 23, 65281}
	}
	for _, id := range order {
		if id == 18 && !cfg.EnableSCT {
			continue
		}
		if id == 5 && !cfg.EnableOCSP {
			continue
		}
		if id == 35 && !cfg.EnableTicket {
			continue
		}
		if id == 43 && len(cfg.TLSVersions) == 0 {
			continue
		}
		if e := ext(id); e != nil {
			spec.Extensions = append(spec.Extensions, e)
		}
	}
	if cfg.EnableGrease {
		// Chrome-family stamps a grease extension at the head and tail; the
		// utls preset path does that through the GREASE placeholders below.
		spec.CipherSuites = append([]uint16{utls.GREASE_PLACEHOLDER}, spec.CipherSuites...)
	}
	return spec
}

func curvesOrDefault(curves []utls.CurveID) []utls.CurveID {
	if len(curves) > 0 {
		return curves
	}
	return []utls.CurveID{utls.X25519, utls.CurveP256, utls.CurveP384}
}

func sigsOrDefault(sigs []utls.SignatureScheme) []utls.SignatureScheme {
	if len(sigs) > 0 {
		return sigs
	}
	return chromeSignatureAlgs
}

func alpnOrDefault(alpn []string) []string {
	if len(alpn) > 0 {
		return alpn
	}
	return []string{"http/1.1"}
}

func supportedVersions(versions []uint16) []uint16 {
	if len(versions) > 0 {
		return versions
	}
	return []uint16{utls.VersionTLS13, utls.VersionTLS12}
}

func keysharesOrDefault(curves []utls.CurveID) []utls.KeyShare {
	curves = curvesOrDefault(curves)
	// One key share per advertised group, in curve order (what BoringSSL
	// sends for the hybrid X25519MLKEM768 + X25519 pair).
	out := make([]utls.KeyShare, 0, len(curves))
	for _, c := range curves {
		out = append(out, utls.KeyShare{Group: c, Data: []byte{0}})
	}
	return out
}

// utlsDialer returns a DialTLSContext func that performs a utls ClientHello
// from cfg. The nil-extension shape of the JS clients is preserved by
// BuildClientHelloSpec (no padding, no fake channel id, no ECH).
//
// net/http speaks HTTP/2 only over its own *tls.Conn, so a config used here must
// never offer "h2": the server would pick it and its SETTINGS frame would be
// read as a malformed HTTP/1.1 response.
func utlsDialer(cfg utlsTLSConfig) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, _, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, fmt.Errorf("utls: split %q: %w", addr, err)
		}
		specCfg := cfg
		if specCfg.ServerName == "" {
			specCfg.ServerName = host
		}
		raw, err := (&net.Dialer{Timeout: 30 * time.Second}).DialContext(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		uconn := utls.UClient(raw, &utls.Config{ServerName: host}, utls.HelloCustom)
		spec := BuildClientHelloSpec(specCfg)
		if err := uconn.ApplyPreset(spec); err != nil {
			raw.Close()
			return nil, fmt.Errorf("utls ApplyPreset: %w", err)
		}
		if err := uconn.HandshakeContext(ctx); err != nil {
			raw.Close()
			return nil, fmt.Errorf("utls handshake: %w", err)
		}
		return uconn, nil
	}
}

// utlsCipherID maps cipher names to wire ids (identical in uTLS / BoringSSL).
var utlsCipherID = map[string]uint16{
	"TLS_AES_128_GCM_SHA256":        0x1301,
	"TLS_AES_256_GCM_SHA384":        0x1302,
	"TLS_CHACHA20_POLY1305_SHA256":  0x1303,
	"ECDHE-ECDSA-AES128-GCM-SHA256": 0xc02b,
	"ECDHE-RSA-AES128-GCM-SHA256":   0xc02f,
	"ECDHE-ECDSA-AES256-GCM-SHA384": 0xc02c,
	"ECDHE-RSA-AES256-GCM-SHA384":   0xc030,
	"ECDHE-ECDSA-CHACHA20-POLY1305": 0xcca9,
	"ECDHE-RSA-CHACHA20-POLY1305":   0xcca8,
	"ECDHE-ECDSA-AES128-SHA":        0xc009,
	"ECDHE-RSA-AES128-SHA":          0xc013,
	"ECDHE-ECDSA-AES256-SHA":        0xc00a,
	"ECDHE-RSA-AES256-SHA":          0xc014,
	"AES128-GCM-SHA256":             0x009c,
	"AES256-GCM-SHA384":             0x009d,
	"AES128-SHA":                    0x002f,
	"AES256-SHA":                    0x0035,
}

// cipherSuiteIDs maps the source cipher-name list onto utls wire ids.
func cipherSuiteIDs(names []string, tls12to13 bool) []uint16 {
	out := make([]uint16, 0, len(names))
	for _, n := range names {
		if id, ok := utlsCipherID[n]; ok {
			out = append(out, id)
		}
	}
	return out
}

// CipherSuiteHex returns the 2-byte big-endian hex of each cipher suite in
// wire order (the material JA4's cipher string is built from).
func CipherSuiteHex(names []string) string {
	var b []byte
	const hexd = "0123456789abcdef"
	for _, n := range names {
		if id, ok := utlsCipherID[n]; ok {
			b = append(b, hexd[id>>12], hexd[(id>>8)&0xf], hexd[(id>>4)&0xf], hexd[id&0xf])
		}
	}
	return string(b)
}

// NewClaudeUTLSClient builds an *http.Client whose TLS dial runs the utls
// builder with the captured Claude Code cipher/curve set (JA4-faithful).
func NewClaudeUTLSClient(idle time.Duration, proxy func(*http.Request) (*url.URL, error)) *http.Client {
	t := &http.Transport{
		MaxIdleConns:       100,
		IdleConnTimeout:    idle,
		Proxy:              proxy,
		ForceAttemptHTTP2:  false,
		DisableCompression: true,
	}
	t.DialTLSContext = utlsDialer(ClaudeTLSConfig())
	return &http.Client{Transport: t, Timeout: 0}
}

// NewOpencodeUTLSClient builds an *http.Client whose TLS dial runs the utls
// builder with OPENCODE_CIPHER_LIST (Bun/Chrome family, JA4 5b57614c22b0).
func NewOpencodeUTLSClient(proxyUrl string, timeout time.Duration) *http.Client {
	t := &http.Transport{
		IdleConnTimeout:    90 * time.Second,
		DisableCompression: true,
		Proxy:              func(*http.Request) (*url.URL, error) { return proxyURL(proxyUrl), nil },
	}
	t.DialTLSContext = utlsDialer(OpencodeTLSConfig())
	return &http.Client{Transport: t, Timeout: timeout}
}

// GrokTLSConfig is the grok.com Chrome-TLS profile (grokTlsClient.js):
// browser chrome_146 / macos with a Chrome-family greeting and extension
// permutation (grease enabled, as in wreq-js).
func GrokTLSConfig() utlsTLSConfig {
	return utlsTLSConfig{
		CipherNames:   OpencodeCipherList,
		Curves:        []utls.CurveID{utls.X25519MLKEM768, utls.X25519, utls.CurveP256, utls.CurveP384},
		SignatureAlgs: chromeSignatureAlgs,
		ALPN:          []string{"http/1.1"}, // see utlsDialer: no h2 on this path
		EnableGrease:  true,
		PermuteExts:   true,
		EnableSCT:     true,
		EnableOCSP:    true,
		EnableTicket:  true,
		EnablePSKMode: true,
		EnableReneg:   true,
		EnableEMS:     true,
		TLSVersions:   []uint16{utls.VersionTLS13, utls.VersionTLS12},
	}
}

// utlsProfile picks the impersonated ClientHello for a call, or "" when the
// provider uses stock TLS. Mirrors default.js usesClaudeCodeWire (official
// Anthropic only) and opencode.js's unconditional directFetch TLS client.
func utlsProfile(call port.UpstreamCall) string {
	if call.Provider.Executor == catalog.ExecutorOpenCode {
		return "opencode"
	}
	if call.Provider.ID == "claude" {
		if u, err := url.Parse(call.Provider.BaseURL); err == nil && strings.EqualFold(u.Hostname(), "api.anthropic.com") {
			return "claude"
		}
	}
	return ""
}

var utlsClients sync.Map

// utlsClientFor returns a cached *http.Client that dials TLS with the
// profile's ClientHello, honouring the route's HTTP proxy (serverless relays
// carry their own headers and stay on the stock path). proxied matches
// routeClient's semantics.
func utlsClientFor(profile string, route *port.ProxyRoute, host string) (*http.Client, bool, error) {
	if profile == "" {
		return nil, false, nil
	}
	proxyKey := ""
	var proxyFn func(*http.Request) (*url.URL, error) = http.ProxyFromEnvironment
	proxied := false
	if route != nil && route.Relay {
		return nil, false, nil
	}
	if route != nil && route.URL != "" {
		if host != "" && proxypool.Bypass(route.NoProxy, host) {
			return utlsClientFor(profile, route.Bypassed(), host)
		} else {
			norm, err := proxypool.NormalizeURL(route.URL)
			u, perr := url.Parse(norm)
			if err != nil || perr != nil {
				if route.Strict {
					return nil, false, errStrictProxy
				}
			} else {
				proxyFn = http.ProxyURL(u)
				proxyKey = route.URL
				proxied = true
			}
		}
	} else if route != nil && route.Strict && route.URL == "" && !envProxied(host) {
		return nil, false, errStrictProxy
	}
	key := profile + "|" + proxyKey
	if c, ok := utlsClients.Load(key); ok {
		return c.(*http.Client), proxied, nil
	}
	var cfg utlsTLSConfig
	switch profile {
	case "claude":
		cfg = ClaudeTLSConfig()
	case "opencode":
		cfg = OpencodeTLSConfig()
	default:
		return nil, false, nil
	}
	tr := &http.Transport{
		Proxy:               proxyFn,
		IdleConnTimeout:     90 * time.Second,
		ForceAttemptHTTP2:   false,
		DisableCompression:  true,
		MaxIdleConnsPerHost: 8,
	}
	tr.DialTLSContext = utlsDialer(cfg)
	c := &http.Client{Transport: tr}
	actual, _ := utlsClients.LoadOrStore(key, c)
	return actual.(*http.Client), proxied, nil
}
