// Package dashauth implements dashboard login: password with a progressive
// lockout, HS256 session tokens (sent as an HttpOnly cookie), OpenID Connect
// (authorization code + PKCE, ID token verified against JWKS) and SAML 2.0
// (SP-initiated, signed responses only).
package dashauth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"

	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/auth"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// SessionTTL matches the original (24h).
const SessionTTL = 24 * time.Hour

// Claims are carried in the session token.
type Claims struct {
	Authenticated bool   `json:"authenticated"`
	Method        string `json:"method"` // password | oidc | saml
	Sub           string `json:"sub,omitempty"`
	Email         string `json:"email,omitempty"`
	Name          string `json:"name,omitempty"`
	IssuedAt      int64  `json:"iat"`
	ExpiresAt     int64  `json:"exp"`
	// Gen invalidates every session when the password changes.
	Gen string `json:"gen,omitempty"`
}

// Discovery is the subset of the OIDC discovery document used here.
type Discovery struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	JWKSURI               string `json:"jwks_uri"`
}

// IDToken holds the verified claims of an ID token.
type IDToken struct {
	Subject       string
	Email         string
	EmailVerified bool
	Name          string
}

// OIDC is the driven port for the identity provider.
type OIDC interface {
	Discover(ctx context.Context, issuer string) (Discovery, error)
	// Exchange trades the code for tokens and returns the raw ID token.
	Exchange(ctx context.Context, d Discovery, clientID, clientSecret, code, redirectURI, verifier string) (string, error)
	// Verify checks signature (JWKS), issuer, audience, expiry and nonce.
	Verify(ctx context.Context, d Discovery, rawIDToken, clientID, nonce string) (IDToken, error)
}

// LoginError carries the details the HTTP layer reports.
type LoginError struct {
	Err        error
	RetryAfter time.Duration
	Remaining  int
	MustChange bool // the default password, from another machine
	Message    string
}

func (e *LoginError) Error() string { return e.Message }
func (e *LoginError) Unwrap() error { return e.Err }

// Service is the dashboard auth use case.
type Service struct {
	Repo            port.AuthConfigRepository
	Secret          []byte // HS256 key (JWT_SECRET or generated file)
	InitialPassword string // INITIAL_PASSWORD env
	Clock           port.Clock
	Limiter         *auth.Limiter
	OIDC            OIDC                  // optional
	SAML            SAML                  // optional
	Keys            port.APIKeyRepository // optional; for sign-in with an API key

	mu      sync.Mutex
	pending map[string]oidcPending
}

type oidcPending struct {
	nonce, verifier, redirect string
	until                     time.Time
}

const maxPending = 512

// ---- session tokens ----

var b64 = base64.RawURLEncoding

func (s *Service) sign(c Claims) (string, error) {
	h := b64.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))
	p, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	msg := h + "." + b64.EncodeToString(p)
	mac := hmac.New(sha256.New, s.Secret)
	mac.Write([]byte(msg))
	return msg + "." + b64.EncodeToString(mac.Sum(nil)), nil
}

// generation derives a value that changes with the password hash, so a
// password change revokes every existing session.
func generation(cfg auth.Config) string {
	if cfg.PasswordHash == "" && cfg.Epoch == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(cfg.PasswordHash + cfg.Epoch))
	return b64.EncodeToString(sum[:8])
}

// parse checks the signature and the lifetime of a token, not whose it is.
func (s *Service) parse(token string) (*Claims, bool) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 || len(token) > 8192 {
		return nil, false
	}
	if hb, err := b64.DecodeString(parts[0]); err != nil || string(hb) != `{"alg":"HS256","typ":"JWT"}` {
		return nil, false
	}
	mac := hmac.New(sha256.New, s.Secret)
	mac.Write([]byte(parts[0] + "." + parts[1]))
	sig, err := b64.DecodeString(parts[2])
	if err != nil || !hmac.Equal(sig, mac.Sum(nil)) {
		return nil, false
	}
	pb, err := b64.DecodeString(parts[1])
	if err != nil {
		return nil, false
	}
	var c Claims
	if err := json.Unmarshal(pb, &c); err != nil || !c.Authenticated {
		return nil, false
	}
	now := s.Clock.Now().Unix()
	if now >= c.ExpiresAt || c.IssuedAt > now+60 {
		return nil, false
	}
	return &c, true
}

// Verify checks a dashboard session token and returns its claims.
func (s *Service) Verify(ctx context.Context, token string) (*Claims, bool) {
	c, ok := s.parse(token)
	if !ok {
		return nil, false
	}
	cfg, err := s.Repo.Get(ctx)
	if err != nil {
		return nil, false
	}
	switch c.Method {
	case "password":
		// Changing the login method keeps the admin signed in, so a wrong SSO
		// setting can still be corrected; changing the password does not.
		if c.Gen != generation(cfg) {
			return nil, false
		}
	case "oidc", "saml":
	default:
		return nil, false
	}
	return c, true
}

func (s *Service) issue(c Claims) (string, error) {
	now := s.Clock.Now()
	c.Authenticated, c.IssuedAt, c.ExpiresAt = true, now.Unix(), now.Add(SessionTTL).Unix()
	return s.sign(c)
}

// ExportSecrets returns the login secrets for a backup file. A password hash
// 9router cannot check is made again from password, or left out without it.
func (s *Service) ExportSecrets(ctx context.Context, password string) (hash, clientSecret string, err error) {
	cfg, err := s.Repo.Get(ctx)
	if err != nil {
		return "", "", err
	}
	hash = cfg.PasswordHash
	if hash != "" && !auth.PortableHash(hash) {
		if password == "" || !auth.VerifyPassword(hash, password) {
			return "", cfg.OIDC.ClientSecret, nil
		}
		if hash, err = auth.HashPassword(password); err != nil {
			return "", "", err
		}
	}
	return hash, cfg.OIDC.ClientSecret, nil
}

// Renew issues the session again, for after a restore changed the password.
func (s *Service) Renew(ctx context.Context, c Claims) (string, error) {
	cfg, err := s.Repo.Get(ctx)
	if err != nil {
		return "", err
	}
	if c.Method == "password" {
		c.Gen = generation(cfg)
	}
	return s.issue(c)
}

// ---- password login ----

// Status describes the login options for the login page.
type Status struct {
	PasswordEnabled bool   `json:"passwordEnabled"`
	OIDCEnabled     bool   `json:"oidcEnabled"`
	OIDCLabel       string `json:"oidcLoginLabel,omitempty"`
	SAMLEnabled     bool   `json:"samlEnabled"`
	SAMLLabel       string `json:"samlLoginLabel,omitempty"`
	DefaultPassword bool   `json:"usingDefaultPassword"`
}

func (s *Service) Status(ctx context.Context) (Status, error) {
	cfg, err := s.Repo.Get(ctx)
	if err != nil {
		return Status{}, err
	}
	st := Status{PasswordEnabled: cfg.PasswordEnabled(), OIDCEnabled: cfg.OIDCEnabled() && s.OIDC != nil,
		DefaultPassword: cfg.PasswordHash == "" && s.InitialPassword == ""}
	if st.OIDCEnabled {
		st.OIDCLabel = cfg.OIDC.LoginLabel
	}
	if st.SAMLEnabled = cfg.SAMLEnabled() && s.SAML != nil; st.SAMLEnabled {
		st.SAMLLabel = firstNonEmpty(cfg.SAML.LoginLabel, "Sign in with SAML SSO")
	}
	return st, nil
}

// ResetHint tells how to get back in without the password.
const ResetHint = "Forgot password? Run \"9flow-go reset-password\" on the machine running the router."

func tooMany(wait time.Duration) string {
	return fmt.Sprintf("Too many failed attempts. Try again in %ds. %s", int(wait.Seconds()+0.999), ResetHint)
}

// Login checks the password. local is true for requests from this machine;
// the well-known default password is refused for everyone else.
func (s *Service) Login(ctx context.Context, ip string, local bool, password string) (string, error) {
	now := s.Clock.Now()
	if wait := s.Limiter.Locked(ip, now); wait > 0 {
		return "", &LoginError{Err: shared.ErrTooManyRequests, RetryAfter: wait,
			Message: tooMany(wait)}
	}
	cfg, err := s.Repo.Get(ctx)
	if err != nil {
		return "", err
	}
	if !cfg.PasswordEnabled() {
		return "", &LoginError{Err: shared.ErrForbidden, Message: "Password login is disabled. Use " + strings.ToUpper(cfg.SSOKind()) + " sign in."}
	}
	ok, usingDefault := false, false
	switch {
	case cfg.PasswordHash != "":
		ok, usingDefault = auth.VerifyPassword(cfg.PasswordHash, password), password == auth.DefaultPassword
	case s.InitialPassword != "":
		ok = hmac.Equal([]byte(password), []byte(s.InitialPassword))
	default:
		ok, usingDefault = hmac.Equal([]byte(password), []byte(auth.DefaultPassword)), true
	}
	if !ok {
		left := s.Limiter.Fail(ip, now)
		if wait := s.Limiter.Locked(ip, now); wait > 0 {
			return "", &LoginError{Err: shared.ErrTooManyRequests, RetryAfter: wait,
				Message: tooMany(wait)}
		}
		return "", &LoginError{Err: shared.ErrUnauthorized, Remaining: left,
			Message: fmt.Sprintf("Invalid password. %d attempt(s) left before lockout.", left)}
	}
	s.Limiter.Success(ip)
	if usingDefault && !local {
		return "", &LoginError{Err: shared.ErrForbidden, MustChange: true,
			Message: "Default password must be changed before remote access. Change it from the local machine (or set INITIAL_PASSWORD)."}
	}
	return s.issue(Claims{Method: "password", Gen: generation(cfg)})
}

// ChangePassword verifies the current password and stores a new hash. It
// returns a fresh session token (older sessions are revoked).
func (s *Service) ChangePassword(ctx context.Context, current, next string) (string, error) {
	cfg, err := s.Repo.Get(ctx)
	if err != nil {
		return "", err
	}
	ok := false
	switch {
	case cfg.PasswordHash != "":
		ok = auth.VerifyPassword(cfg.PasswordHash, current)
	default: // the first password: nothing of the admin's to check yet
		ok = current == "" || hmac.Equal([]byte(current), []byte(auth.DefaultPassword)) ||
			s.InitialPassword != "" && hmac.Equal([]byte(current), []byte(s.InitialPassword))
	}
	if !ok {
		if current == "" {
			return "", fmt.Errorf("%w: Current password required", shared.ErrInvalid)
		}
		return "", fmt.Errorf("%w: Invalid current password", shared.ErrForbidden)
	}
	h := "" // back to the default password
	if next != auth.DefaultPassword || s.InitialPassword != "" {
		if h, err = auth.HashPassword(next); err != nil {
			return "", err
		}
	}
	cfg.PasswordHash = h
	if h == "" {
		cfg.Epoch = rand.Text()
	}
	if err := s.Repo.Save(ctx, cfg); err != nil {
		return "", err
	}
	return s.issue(Claims{Method: "password", Gen: generation(cfg)})
}

// ---- configuration (secrets never returned) ----

// PublicConfig is the auth configuration without secrets.
type PublicConfig struct {
	Mode            auth.Mode       `json:"mode"`
	SSOType         string          `json:"ssoType"`
	LoginOff        bool            `json:"loginOff"`
	KeyLogin        bool            `json:"keyLogin"`
	OIDC            auth.OIDCConfig `json:"oidc"`
	SAML            auth.SAMLConfig `json:"saml"`
	HasClientSecret bool            `json:"hasClientSecret"`
	HasPassword     bool            `json:"hasPassword"`
}

func public(c auth.Config) PublicConfig {
	p := PublicConfig{Mode: c.Mode, SSOType: c.SSOKind(), LoginOff: c.LoginOff, KeyLogin: c.KeyLogin, OIDC: c.OIDC, SAML: c.SAML, HasClientSecret: c.OIDC.ClientSecret != "", HasPassword: c.PasswordHash != ""}
	p.OIDC.ClientSecret = ""
	return p
}

func (s *Service) Config(ctx context.Context) (PublicConfig, error) {
	c, err := s.Repo.Get(ctx)
	return public(c), err
}

// ConfigInput updates the auth configuration. A nil ClientSecret keeps the
// stored one; an empty string clears it.
type ConfigInput struct {
	Mode         *auth.Mode `json:"mode"`
	SSOType      *string    `json:"ssoType"`
	LoginOff     *bool      `json:"loginOff"`
	KeyLogin     *bool      `json:"keyLogin"`
	IssuerURL    *string    `json:"issuerUrl"`
	ClientID     *string    `json:"clientId"`
	ClientSecret *string    `json:"clientSecret"`
	Scopes       *string    `json:"scopes"`
	LoginLabel   *string    `json:"loginLabel"`
	Allowed      *string    `json:"allowedEmails"`
	SAML         *SAMLInput `json:"saml"`
}

// SAMLInput updates the SAML settings; IdPMetadataXML, when given, fills
// entity ID, entry point and certificate from the IdP's metadata.
type SAMLInput struct {
	EntryPoint     *string `json:"entryPoint"`
	IdPEntityID    *string `json:"idpEntityId"`
	IdPCert        *string `json:"idpCert"`
	SPEntityID     *string `json:"spEntityId"`
	LoginLabel     *string `json:"loginLabel"`
	AttributeEmail *string `json:"attributeEmail"`
	AttributeName  *string `json:"attributeName"`
	AllowedEmails  *string `json:"allowedEmails"`
	IdPMetadataXML string  `json:"idpMetadataXml"`
}

func (s *Service) UpdateConfig(ctx context.Context, in ConfigInput) (PublicConfig, error) {
	c, err := s.Repo.Get(ctx)
	if err != nil {
		return PublicConfig{}, err
	}
	set := func(dst *string, v *string) {
		if v != nil {
			*dst = strings.TrimSpace(*v)
		}
	}
	if in.Mode != nil {
		c.Mode = *in.Mode
	}
	if in.SSOType != nil && (*in.SSOType == "oidc" || *in.SSOType == "saml") {
		c.SSOType = *in.SSOType
	}
	if in.LoginOff != nil {
		c.LoginOff = *in.LoginOff
	}
	if in.KeyLogin != nil {
		c.KeyLogin = *in.KeyLogin
	}
	set(&c.OIDC.IssuerURL, in.IssuerURL)
	set(&c.OIDC.ClientID, in.ClientID)
	set(&c.OIDC.ClientSecret, in.ClientSecret)
	set(&c.OIDC.Scopes, in.Scopes)
	set(&c.OIDC.LoginLabel, in.LoginLabel)
	set(&c.OIDC.AllowedEmails, in.Allowed)
	c.OIDC.IssuerURL = strings.TrimRight(c.OIDC.IssuerURL, "/")
	if in.SAML != nil {
		sm := in.SAML
		if x := strings.TrimSpace(sm.IdPMetadataXML); x != "" {
			if s.SAML == nil {
				return PublicConfig{}, fmt.Errorf("%w: SAML is not available", shared.ErrInvalid)
			}
			if len(x) > 1<<20 {
				return PublicConfig{}, fmt.Errorf("%w: metadata too large", shared.ErrInvalid)
			}
			md, err := s.SAML.ParseIdPMetadata([]byte(x))
			if err != nil {
				return PublicConfig{}, fmt.Errorf("%w: idp metadata: %v", shared.ErrInvalid, err)
			}
			c.SAML.IdPEntityID, c.SAML.EntryPoint, c.SAML.IdPCert = md.EntityID, md.EntryPoint, md.CertPEM
		}
		set(&c.SAML.EntryPoint, sm.EntryPoint)
		set(&c.SAML.IdPEntityID, sm.IdPEntityID)
		set(&c.SAML.IdPCert, sm.IdPCert)
		set(&c.SAML.SPEntityID, sm.SPEntityID)
		set(&c.SAML.LoginLabel, sm.LoginLabel)
		set(&c.SAML.AttributeEmail, sm.AttributeEmail)
		set(&c.SAML.AttributeName, sm.AttributeName)
		set(&c.SAML.AllowedEmails, sm.AllowedEmails)
	}
	if err := c.Validate(); err != nil {
		return PublicConfig{}, err
	}
	if err := s.Repo.Save(ctx, c); err != nil {
		return PublicConfig{}, err
	}
	return public(c), nil
}

// ---- OIDC ----

func randomString(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return b64.EncodeToString(b)
}

// OIDCStart returns the authorization URL and the state to bind to the
// browser (as a cookie) for the callback.
func (s *Service) OIDCStart(ctx context.Context, redirectURI string) (authURL, state string, err error) {
	cfg, err := s.Repo.Get(ctx)
	if err != nil {
		return "", "", err
	}
	if !cfg.OIDCEnabled() || s.OIDC == nil {
		return "", "", fmt.Errorf("%w: OIDC login is not configured", shared.ErrInvalid)
	}
	d, err := s.OIDC.Discover(ctx, cfg.OIDC.IssuerURL)
	if err != nil {
		return "", "", fmt.Errorf("%w: %v", shared.ErrUnavailable, err)
	}
	state, nonce, verifier := randomString(24), randomString(24), randomString(32)
	sum := sha256.Sum256([]byte(verifier))
	now := s.Clock.Now()
	s.mu.Lock()
	if s.pending == nil {
		s.pending = map[string]oidcPending{}
	}
	for k, p := range s.pending {
		if now.After(p.until) {
			delete(s.pending, k)
		}
	}
	if len(s.pending) >= maxPending {
		s.mu.Unlock()
		return "", "", fmt.Errorf("%w: too many pending sign-ins", shared.ErrTooManyRequests)
	}
	s.pending[state] = oidcPending{nonce: nonce, verifier: verifier, redirect: redirectURI, until: now.Add(10 * time.Minute)}
	s.mu.Unlock()

	q := map[string]string{
		"response_type": "code", "client_id": cfg.OIDC.ClientID, "redirect_uri": redirectURI,
		"scope": firstNonEmpty(cfg.OIDC.Scopes, "openid profile email"), "state": state, "nonce": nonce,
		"code_challenge": b64.EncodeToString(sum[:]), "code_challenge_method": "S256",
	}
	return addQuery(d.AuthorizationEndpoint, q), state, nil
}

// OIDCCallback completes the login. cookieState is the state bound to the
// browser; it must equal the returned state (login CSRF protection).
func (s *Service) OIDCCallback(ctx context.Context, cookieState, state, code string) (string, error) {
	if state == "" || code == "" || !hmac.Equal([]byte(cookieState), []byte(state)) {
		return "", fmt.Errorf("%w: invalid OIDC state", shared.ErrForbidden)
	}
	s.mu.Lock()
	p, ok := s.pending[state]
	delete(s.pending, state) // single use
	s.mu.Unlock()
	if !ok || s.Clock.Now().After(p.until) {
		return "", fmt.Errorf("%w: OIDC sign-in expired; start again", shared.ErrForbidden)
	}
	cfg, err := s.Repo.Get(ctx)
	if err != nil {
		return "", err
	}
	if !cfg.OIDCEnabled() || s.OIDC == nil {
		return "", fmt.Errorf("%w: OIDC login is not configured", shared.ErrInvalid)
	}
	d, err := s.OIDC.Discover(ctx, cfg.OIDC.IssuerURL)
	if err != nil {
		return "", fmt.Errorf("%w: %v", shared.ErrUnavailable, err)
	}
	raw, err := s.OIDC.Exchange(ctx, d, cfg.OIDC.ClientID, cfg.OIDC.ClientSecret, code, p.redirect, p.verifier)
	if err != nil {
		return "", fmt.Errorf("%w: %v", shared.ErrUnauthorized, err)
	}
	id, err := s.OIDC.Verify(ctx, d, raw, cfg.OIDC.ClientID, p.nonce)
	if err != nil {
		return "", fmt.Errorf("%w: %v", shared.ErrUnauthorized, err)
	}
	if !cfg.OIDC.EmailAllowed(id.Email, id.EmailVerified) {
		return "", fmt.Errorf("%w: this account is not allowed to sign in", shared.ErrForbidden)
	}
	return s.issue(Claims{Method: "oidc", Sub: id.Subject, Email: id.Email, Name: id.Name})
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}

// addQuery appends parameters to an endpoint URL (keeping existing ones).
func addQuery(endpoint string, q map[string]string) string {
	u, err := url.Parse(endpoint)
	if err != nil {
		return endpoint
	}
	v := u.Query()
	for k, val := range q {
		v.Set(k, val)
	}
	u.RawQuery = v.Encode()
	return u.String()
}

// Reauth checks the dashboard password again before a sensitive action
// (database export/import), also when the login itself is by SSO. It shares
// the login rate limiter.
func (s *Service) Reauth(ctx context.Context, ip, password string) error {
	now := s.Clock.Now()
	if wait := s.Limiter.Locked(ip, now); wait > 0 {
		return &LoginError{Err: shared.ErrTooManyRequests, RetryAfter: wait, Message: "too many failed attempts"}
	}
	cfg, err := s.Repo.Get(ctx)
	if err != nil {
		return err
	}
	ok := false
	switch {
	case cfg.PasswordHash != "":
		ok = auth.VerifyPassword(cfg.PasswordHash, password)
	case s.InitialPassword != "":
		ok = hmac.Equal([]byte(password), []byte(s.InitialPassword))
	default:
		ok = hmac.Equal([]byte(password), []byte(auth.DefaultPassword))
	}
	if !ok {
		s.Limiter.Fail(ip, now)
		return &LoginError{Err: shared.ErrUnauthorized, Message: "Invalid password"}
	}
	s.Limiter.Success(ip)
	return nil
}
