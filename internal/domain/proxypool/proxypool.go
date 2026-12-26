// Package proxypool holds the ProxyPool aggregate: a named outbound proxy
// (HTTP, HTTPS or SOCKS5) that connections route their upstream calls through.
package proxypool

import (
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// None is the connection option value that explicitly disables a pool.
const None = "__none__"

// OptionKey is the connection option that selects a pool.
const OptionKey = "proxyPoolId"

// Test status values.
const (
	TestUnknown = "unknown"
	TestOK      = "active"
	TestFailed  = "error"
)

// Pool types. TypeHTTP is a forward proxy (http/https/socks5); the others
// are serverless relays: an HTTPS endpoint running the router's relay
// worker, which forwards a request to the target named in x-relay-target.
// Unlike the original's, a relay deployed by 9FlowGo requires a shared
// secret (x-relay-auth), so it is never an open relay; relays without one
// (deployed by 9router) work too.
const (
	TypeHTTP       = "http"
	TypeVercel     = "vercel"
	TypeCloudflare = "cloudflare"
	TypeDeno       = "deno"
	TypeNetlify    = "netlify"
	TypeRelay      = "relay" // self-hosted relay worker
)

// MinRelaySecret is the minimum relay secret length.
const MinRelaySecret = 32

// IsRelayType reports whether t names a relay pool type.
func IsRelayType(t string) bool {
	switch t {
	case TypeVercel, TypeCloudflare, TypeDeno, TypeNetlify, TypeRelay:
		return true
	}
	return false
}

// Pool is the aggregate root.
type Pool struct {
	ID       string
	Name     string
	Type     string // TypeHTTP or a relay type
	ProxyURL string // proxy URL, or the relay endpoint URL
	// RelaySecret authenticates the router to its relay worker. Never
	// returned by the API.
	RelaySecret string
	// NoProxy is a comma-separated host list that bypasses the proxy
	// ("*", "example.com", ".example.com").
	NoProxy string
	Active  bool
	// Strict forbids falling back to a direct connection when the proxy
	// fails or the pool is unusable: the request fails instead of leaving
	// over the host's own IP.
	Strict bool

	TestStatus   string
	LastError    string
	LastTestedAt *time.Time
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// Input is the editable part of a pool.
type Input struct {
	Name        string
	Type        string
	RelaySecret string
	ProxyURL    string
	NoProxy     string
	Active      bool
	Strict      bool
}

// New validates and creates a pool.
func New(id string, in Input, now time.Time) (*Pool, error) {
	p := &Pool{ID: id, TestStatus: TestUnknown, CreatedAt: now}
	if err := p.Update(in, now); err != nil {
		return nil, err
	}
	return p, nil
}

// Update replaces the editable fields. Like the original it takes any
// non-empty URL as it was typed: the connectivity test tells whether it works.
func (p *Pool) Update(in Input, now time.Time) error {
	name, u := strings.TrimSpace(in.Name), strings.TrimSpace(in.ProxyURL)
	switch {
	case name == "":
		return fmt.Errorf("%w: Name is required", shared.ErrInvalid)
	case u == "":
		return fmt.Errorf("%w: Proxy URL is required", shared.ErrInvalid)
	case len(name) > 1024 || len(u) > 8192 || len(in.NoProxy) > 65536:
		return fmt.Errorf("%w: value too long", shared.ErrInvalid)
	}
	typ := in.Type
	if !IsRelayType(typ) {
		typ, in.RelaySecret = TypeHTTP, ""
	}
	// A relay deployed by 9router has no secret; ours always do.
	if n := len(in.RelaySecret); n > 0 && (n < MinRelaySecret || n > 256 || strings.ContainsAny(in.RelaySecret, "\r\n\x00")) {
		return fmt.Errorf("%w: relaySecret must have %d to 256 characters", shared.ErrInvalid, MinRelaySecret)
	}
	p.Name, p.Type, p.RelaySecret, p.ProxyURL = name, typ, in.RelaySecret, u
	p.NoProxy, p.Active, p.Strict = strings.TrimSpace(in.NoProxy), in.Active, in.Strict
	p.UpdatedAt = now
	return nil
}

// Endpoint returns the pool's URL ready for use.
func (p *Pool) Endpoint() (string, error) {
	if p.IsRelay() {
		return NormalizeRelayURL(p.ProxyURL)
	}
	return NormalizeURL(p.ProxyURL)
}

// RecordTest stores the outcome of a connectivity test.
func (p *Pool) RecordTest(ok bool, errMsg string, now time.Time) {
	p.TestStatus, p.LastError = TestFailed, errMsg
	if ok {
		p.TestStatus, p.LastError = TestOK, ""
	}
	p.LastTestedAt, p.UpdatedAt = &now, now
}

// IsRelay reports whether the pool is a relay.
func (p *Pool) IsRelay() bool { return p != nil && IsRelayType(p.Type) }

// Input returns the pool's editable fields.
func (p *Pool) Input() Input {
	return Input{Name: p.Name, Type: p.Type, RelaySecret: p.RelaySecret, ProxyURL: p.ProxyURL,
		NoProxy: p.NoProxy, Active: p.Active, Strict: p.Strict}
}

// NormalizeRelayURL validates a relay endpoint: http(s) without credentials; a
// path is allowed (Netlify serves functions under /.netlify/functions/<name>).
func NormalizeRelayURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" {
		return "", fmt.Errorf("%w: invalid relay URL", shared.ErrInvalid)
	}
	if (u.Scheme != "https" && u.Scheme != "http") || u.User != nil {
		return "", fmt.Errorf("%w: relay URL must be http(s) without credentials", shared.ErrInvalid)
	}
	u.Fragment = ""
	u.Path = strings.TrimRight(u.Path, "/")
	return u.String(), nil
}

// Usable reports whether the pool can carry traffic.
func (p *Pool) Usable() bool { return p != nil && p.Active && p.ProxyURL != "" }

// NormalizeURL validates a proxy URL. "host:port" is accepted as http://.
// Supported schemes: http, https, socks5, socks5h (socks4 is not supported
// by Go's transport and is rejected rather than silently sent direct).
func NormalizeURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", fmt.Errorf("%w: proxyUrl is required", shared.ErrInvalid)
	}
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("%w: invalid proxyUrl", shared.ErrInvalid)
	}
	if strings.EqualFold(u.Scheme, "socks") {
		u.Scheme = "socks5"
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "socks5", "socks5h":
	default:
		return "", fmt.Errorf("%w: unsupported proxy scheme %q (use http, https, socks5 or socks5h)", shared.ErrInvalid, u.Scheme)
	}
	if u.Hostname() == "" {
		return "", fmt.Errorf("%w: proxyUrl needs a host", shared.ErrInvalid)
	}
	u.Scheme = strings.ToLower(u.Scheme)
	u.Path, u.RawPath, u.RawQuery, u.Fragment = "", "", "", "" // of no use to a proxy
	return u.String(), nil
}

// RedactURL hides credentials in a proxy URL for display and logs.
func RedactURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	if u.User != nil {
		if _, has := u.User.Password(); has {
			user := url.User(u.User.Username()).String()
			u.User = nil
			return strings.Replace(u.String(), "://", "://"+user+":****@", 1)
		}
	}
	return u.String()
}

// Bypass reports whether host matches the noProxy list (same rules as the
// original: "*" matches all; ".a.com" matches a.com and subdomains; "a.com"
// matches a.com and subdomains).
func Bypass(noProxy, host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if host == "" {
		return false
	}
	for _, pat := range strings.Split(noProxy, ",") {
		pat = strings.ToLower(strings.TrimSpace(pat))
		switch {
		case pat == "":
		case pat == "*":
			return true
		case strings.HasPrefix(pat, "."):
			if strings.HasSuffix(host, pat) || host == pat[1:] {
				return true
			}
		case host == pat || strings.HasSuffix(host, "."+pat):
			return true
		}
	}
	return false
}
