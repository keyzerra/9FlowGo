// Package auth holds dashboard authentication rules: the auth configuration
// (password hash, OIDC and SAML settings), password hashing and the login
// limiter.
package auth

import (
	"crypto/pbkdf2"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// Mode selects the dashboard login methods.
type Mode string

const (
	ModePassword Mode = "password"
	// ModeSSO allows single sign-on (OIDC and/or SAML) only. ModeOIDC is
	// the older name of the same mode.
	ModeSSO  Mode = "sso"
	ModeOIDC Mode = "oidc"
	ModeSAML Mode = "saml" // SSO only, with SAML
	ModeBoth Mode = "both"
)

// DefaultPassword is the original's first-boot password. It is accepted only
// from the local machine (a remote client must not log in with a password
// everyone knows).
const DefaultPassword = "123456"

// OIDCConfig configures OpenID Connect login.
type OIDCConfig struct {
	IssuerURL    string `json:"issuerUrl"`
	ClientID     string `json:"clientId"`
	ClientSecret string `json:"clientSecret,omitempty"`
	Scopes       string `json:"scopes"`
	LoginLabel   string `json:"loginLabel"`
	// AllowedEmails restricts who may log in: comma-separated addresses or
	// "@domain" suffixes; requires a verified email claim. Empty allows any
	// user the identity provider authenticates for this client.
	AllowedEmails string `json:"allowedEmails"`
}

// SAMLConfig configures SAML 2.0 login (SP-initiated, HTTP-POST binding).
// The IdP certificate is public; responses must be signed with it.
type SAMLConfig struct {
	EntryPoint     string `json:"entryPoint"`  // IdP single sign-on URL
	IdPEntityID    string `json:"idpEntityId"` // must equal the response Issuer
	IdPCert        string `json:"idpCert"`     // PEM or base64 X.509
	SPEntityID     string `json:"spEntityId"`
	LoginLabel     string `json:"loginLabel"`
	AttributeEmail string `json:"attributeEmail"`
	AttributeName  string `json:"attributeName"`
	AllowedEmails  string `json:"allowedEmails"`
}

// DefaultSPEntityID is used when SPEntityID is empty.
const DefaultSPEntityID = "urn:9router:sp"

// Config is the aggregate (one row). It is stored apart from the general
// settings so the password hash and client secret never leave the server.
type Config struct {
	Mode Mode `json:"mode"`
	// SSOType is the provider kind in use, "oidc" or "saml"; the settings of
	// the other one are only kept.
	SSOType string `json:"ssoType,omitempty"`
	// LoginOff opens the dashboard without signing in (requireLogin false).
	LoginOff bool `json:"loginOff,omitempty"`
	// KeyLogin lets holders of an API key that allows it into the portal.
	KeyLogin     bool   `json:"keyLogin,omitempty"`
	PasswordHash string `json:"passwordHash,omitempty"`
	// Epoch changes when the password goes back to the first one: that leaves
	// no hash, which alone would let the sessions from before it in again.
	Epoch string     `json:"epoch,omitempty"`
	OIDC  OIDCConfig `json:"oidc"`
	SAML  SAMLConfig `json:"saml"`
}

// Default is the first-boot configuration.
func Default() Config {
	return Config{Mode: ModePassword, OIDC: OIDCConfig{Scopes: "openid profile email", LoginLabel: "Sign in with OIDC"},
		SAML: SAMLConfig{SPEntityID: DefaultSPEntityID, LoginLabel: "Sign in with SAML SSO"}}
}

func (c Config) ssoOnly() bool    { return c.Mode == ModeSSO || c.Mode == ModeOIDC || c.Mode == ModeSAML }
func (c Config) ssoAllowed() bool { return c.ssoOnly() || c.Mode == ModeBoth }

// SSOKind is the provider kind in use, "oidc" or "saml".
func (c Config) SSOKind() string {
	switch {
	case c.SSOType != "":
		return c.SSOType
	case c.Mode == ModeSAML, c.SAMLConfigured() && !c.OIDCConfigured():
		return "saml"
	}
	return "oidc"
}

// SAMLConfigured reports whether SAML has the minimum settings.
func (c Config) SAMLConfigured() bool {
	return strings.TrimSpace(c.SAML.EntryPoint) != "" && strings.TrimSpace(c.SAML.IdPCert) != ""
}

// SAMLEnabled reports whether the SAML login button is offered.
func (c Config) SAMLEnabled() bool {
	return c.ssoAllowed() && c.SAMLConfigured() && c.SSOKind() == "saml"
}

// SPEntity returns the configured SP entity id or the default.
func (s SAMLConfig) SPEntity() string {
	if v := strings.TrimSpace(s.SPEntityID); v != "" {
		return v
	}
	return DefaultSPEntityID
}

// EmailAllowed applies the AllowedEmails list.
func (s SAMLConfig) EmailAllowed(email string) bool {
	return emailAllowed(s.AllowedEmails, email, true)
}

// NormalizeCert returns the certificate as PEM, or an error if it is not a
// parseable X.509 certificate.
func NormalizeCert(in string) (string, error) {
	in = strings.TrimSpace(in)
	if in == "" {
		return "", nil
	}
	if b, _ := pem.Decode([]byte(in)); b != nil {
		in = base64.StdEncoding.EncodeToString(b.Bytes)
	}
	clean := strings.Map(func(r rune) rune {
		if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '+' || r == '/' || r == '=' {
			return r
		}
		return -1
	}, in)
	der, err := base64.StdEncoding.DecodeString(clean)
	if err != nil {
		return "", fmt.Errorf("%w: idpCert is not a base64 X.509 certificate", shared.ErrInvalid)
	}
	if _, err := x509.ParseCertificate(der); err != nil {
		return "", fmt.Errorf("%w: idpCert is not a valid X.509 certificate", shared.ErrInvalid)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})), nil
}

// OIDCConfigured reports whether OIDC has the minimum settings.
func (c Config) OIDCConfigured() bool {
	return strings.TrimSpace(c.OIDC.IssuerURL) != "" && strings.TrimSpace(c.OIDC.ClientID) != ""
}

// OIDCEnabled reports whether the OIDC login button is offered.
func (c Config) OIDCEnabled() bool {
	return c.ssoAllowed() && c.OIDCConfigured() && c.SSOKind() == "oidc"
}

// PasswordEnabled reports whether password login is accepted. SSO-only mode
// disables it once an SSO method is actually configured (never lock
// everyone out).
func (c Config) PasswordEnabled() bool {
	return !c.ssoOnly() || !(c.OIDCEnabled() || c.SAMLEnabled())
}

// Validate enforces invariants.
func (c Config) Validate() error {
	switch c.Mode {
	case ModePassword, ModeSSO, ModeOIDC, ModeSAML, ModeBoth:
	default:
		return fmt.Errorf("%w: unknown auth mode %q", shared.ErrInvalid, c.Mode)
	}
	if iss := strings.TrimSpace(c.OIDC.IssuerURL); iss != "" {
		u, err := url.Parse(iss)
		if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
			return fmt.Errorf("%w: Issuer URL must be a valid URL", shared.ErrInvalid)
		}
	}
	if len(c.OIDC.ClientSecret) > 4096 || len(c.OIDC.ClientID) > 1024 || len(c.OIDC.AllowedEmails) > 8192 {
		return fmt.Errorf("%w: oidc value too long", shared.ErrInvalid)
	}
	if ep := strings.TrimSpace(c.SAML.EntryPoint); ep != "" {
		u, err := url.Parse(ep)
		if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
			return fmt.Errorf("%w: Single Sign-On Service URL must be a valid URL", shared.ErrInvalid)
		}
	}
	if len(c.SAML.IdPCert) > 16384 || len(c.SAML.IdPEntityID) > 1024 || len(c.SAML.SPEntityID) > 1024 ||
		len(c.SAML.AllowedEmails) > 8192 || len(c.SAML.AttributeEmail) > 512 || len(c.SAML.AttributeName) > 512 {
		return fmt.Errorf("%w: saml value too long", shared.ErrInvalid)
	}
	return nil
}

// EmailAllowed applies the AllowedEmails list.
func (o OIDCConfig) EmailAllowed(email string, verified bool) bool {
	return emailAllowed(o.AllowedEmails, email, verified)
}

func emailAllowed(list, email string, verified bool) bool {
	list = strings.TrimSpace(list)
	if list == "" {
		return true
	}
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" || !verified {
		return false
	}
	for _, e := range strings.Split(list, ",") {
		e = strings.ToLower(strings.TrimSpace(e))
		switch {
		case e == "":
		case strings.HasPrefix(e, "@"):
			if strings.HasSuffix(email, e) {
				return true
			}
		case e == email:
			return true
		}
	}
	return false
}

// ---- password hashing (bcrypt, as in 9router: a backup moves between both) ----

const maxPassword = 1024

// bcryptInput cuts the password where bcrypt does, like 9router's library.
func bcryptInput(pw string) []byte { return []byte(pw[:min(len(pw), 72)]) }

// HashPassword returns a bcrypt hash.
func HashPassword(pw string) (string, error) {
	if pw == "" {
		return "", fmt.Errorf("%w: New password is required", shared.ErrInvalid)
	}
	if len(pw) > maxPassword {
		return "", fmt.Errorf("%w: password too long", shared.ErrInvalid)
	}
	h, err := bcrypt.GenerateFromPassword(bcryptInput(pw), bcrypt.DefaultCost)
	return string(h), err
}

// PortableHash reports whether 9router can check the hash.
func PortableHash(hash string) bool { return strings.HasPrefix(hash, "$2") }

// VerifyPassword checks pw against a hash from HashPassword, 9router or an
// older 9FlowGo (PBKDF2).
func VerifyPassword(hash, pw string) bool {
	if PortableHash(hash) {
		return len(pw) <= maxPassword && bcrypt.CompareHashAndPassword([]byte(hash), bcryptInput(pw)) == nil
	}
	parts := strings.Split(hash, "$")
	if len(parts) != 4 || parts[0] != "pbkdf2-sha256" || len(pw) > 1024 {
		return false
	}
	iter, err := strconv.Atoi(parts[1])
	if err != nil || iter < 100_000 || iter > 10_000_000 {
		return false
	}
	enc := base64.RawURLEncoding
	salt, err1 := enc.DecodeString(parts[2])
	want, err2 := enc.DecodeString(parts[3])
	if err1 != nil || err2 != nil || len(want) == 0 {
		return false
	}
	got, err := pbkdf2.Key(sha256.New, pw, salt, iter, len(want))
	return err == nil && subtle.ConstantTimeCompare(got, want) == 1
}

// ---- login limiter (progressive lockout per client IP, in memory) ----

const (
	maxFailsBeforeLock = 5
	failWindow         = time.Hour
	maxTrackedIPs      = 10_000
)

var lockSteps = []time.Duration{30 * time.Second, 2 * time.Minute, 10 * time.Minute, 30 * time.Minute}

type attempt struct {
	fails     int
	lockLevel int
	lockUntil time.Time
	lastFail  time.Time
}

// Limiter mirrors the original loginLimiter: 5 failures lock the IP for
// 30s, then 2m, 10m, 30m; an hour without failures resets it.
type Limiter struct {
	mu sync.Mutex
	m  map[string]*attempt
}

func NewLimiter() *Limiter { return &Limiter{m: map[string]*attempt{}} }

func (l *Limiter) entry(ip string, now time.Time) *attempt {
	a := l.m[ip]
	if a != nil && now.Sub(a.lastFail) > failWindow && !now.Before(a.lockUntil) {
		delete(l.m, ip)
		return nil
	}
	return a
}

// Locked returns the remaining lock time (0 if not locked).
func (l *Limiter) Locked(ip string, now time.Time) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	if a := l.entry(ip, now); a != nil && now.Before(a.lockUntil) {
		return a.lockUntil.Sub(now)
	}
	return 0
}

// Fail records a failure and returns attempts left before the next lock.
func (l *Limiter) Fail(ip string, now time.Time) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	a := l.entry(ip, now)
	if a == nil {
		if len(l.m) >= maxTrackedIPs {
			l.evict(now)
		}
		a = &attempt{}
		l.m[ip] = a
	}
	a.fails++
	a.lastFail = now
	if a.fails >= maxFailsBeforeLock {
		a.lockUntil = now.Add(lockSteps[min(a.lockLevel, len(lockSteps)-1)])
		a.lockLevel++
		a.fails = 0
	}
	return maxFailsBeforeLock - a.fails
}

// Success clears the IP's record.
func (l *Limiter) Success(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.m, ip)
}

// evict drops expired entries, then (if still full) unlocked ones, so a flood
// of addresses cannot grow memory without bound.
func (l *Limiter) evict(now time.Time) {
	for ip, a := range l.m {
		if now.Sub(a.lastFail) > failWindow && !now.Before(a.lockUntil) {
			delete(l.m, ip)
		}
	}
	if len(l.m) < maxTrackedIPs {
		return
	}
	for ip, a := range l.m {
		if !now.Before(a.lockUntil) {
			delete(l.m, ip)
		}
	}
}
