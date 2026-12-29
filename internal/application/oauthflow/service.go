// Package oauthflow runs OAuth logins that create OAuth connections: the
// authorization-code flow (with PKCE) and the device-code flow. Pending
// logins live in memory with a short TTL and are single-use.
package oauthflow

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/connection"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// StateTTL bounds how long an authorization-code login may take.
const StateTTL = 10 * time.Minute

// maxPending bounds the number of concurrent pending logins.
const maxPending = 256

// ProviderResolver finds providers (built-in or node).
type ProviderResolver interface {
	Provider(ctx context.Context, token string) (catalog.Provider, bool, error)
}

// Service is the OAuth login use case.
type Service struct {
	Client      port.OAuthClient
	Providers   ProviderResolver
	Connections port.ConnectionRepository
	Clock       port.Clock
	NewID       func() string

	mu      sync.Mutex
	codes   map[string]*codeLogin   // by state
	devices map[string]*deviceLogin // by flow id
}

type codeLogin struct {
	provider    catalog.Provider
	name        string
	redirectURI string
	verifier    string
	expires     time.Time
}

type deviceLogin struct {
	provider   catalog.Provider
	name       string
	deviceCode string
	interval   time.Duration
	nextPoll   time.Time
	expires    time.Time
	extra      map[string]any
}

// DeviceStart is what the operator needs to finish a device login.
type DeviceStart struct {
	FlowID                  string        `json:"flowId"`
	UserCode                string        `json:"userCode"`
	VerificationURI         string        `json:"verificationUri"`
	VerificationURIComplete string        `json:"verificationUriComplete,omitempty"`
	ExpiresIn               time.Duration `json:"-"`
	Interval                time.Duration `json:"-"`
}

// PollStatus values.
const (
	StatusPending  = "pending"
	StatusComplete = "complete"
)

func randomToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func (s *Service) provider(ctx context.Context, id string) (catalog.Provider, error) {
	p, ok, err := s.Providers.Provider(ctx, id)
	if err != nil {
		return p, err
	}
	if !ok {
		return p, fmt.Errorf("%w: unknown provider %q", shared.ErrInvalid, id)
	}
	if p.OAuth == nil && p.ID != "gitlab" { // each GitLab sign-in brings its own application
		return p, fmt.Errorf("%w: provider %q has no OAuth configuration (add it to oauth-providers.json)", shared.ErrInvalid, p.ID)
	}
	return p, nil
}

// gc drops expired logins. Caller holds mu.
type optionsKey struct{}

// WithOptions passes sign-in options of one login: Kiro's IAM Identity Center
// (startUrl, region, authMethod) and a GitLab instance with its application
// (baseUrl, clientId, clientSecret).
func WithOptions(ctx context.Context, opts map[string]string) context.Context {
	return context.WithValue(ctx, optionsKey{}, opts)
}

// withOptions returns p configured for the options in ctx.
func withOptions(ctx context.Context, p catalog.Provider) (catalog.Provider, error) {
	opts, _ := ctx.Value(optionsKey{}).(map[string]string)
	web := func(raw, what string) (string, error) {
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return "", fmt.Errorf("%w: %s must be an http(s) URL", shared.ErrInvalid, what)
		}
		return strings.TrimRight(raw, "/"), nil
	}
	switch {
	case p.ID == "gitlab":
		base, err := web(cmp.Or(strings.TrimSpace(opts["baseUrl"]), "https://gitlab.com"), "GitLab URL")
		if err != nil {
			return p, err
		}
		if opts["clientId"] == "" {
			return p, fmt.Errorf("%w: Client ID is required", shared.ErrInvalid)
		}
		p.OAuth = &catalog.OAuthConfig{ClientID: opts["clientId"], ClientSecret: opts["clientSecret"], UsePKCE: true,
			AuthorizeURL: base + "/oauth/authorize", TokenURL: base + "/oauth/token", Scopes: []string{"api", "read_user"}}
	case p.ID == "kiro" && p.OAuth != nil && len(opts) > 0:
		if opts["startUrl"] != "" {
			if _, err := web(opts["startUrl"], "Start URL"); err != nil {
				return p, err
			}
		}
		o := *p.OAuth
		o.ExtraAuthParams = opts
		p.OAuth = &o
	}
	return p, nil
}

func (s *Service) gc(now time.Time) {
	if s.codes == nil {
		s.codes, s.devices = map[string]*codeLogin{}, map[string]*deviceLogin{}
	}
	for k, v := range s.codes {
		if now.After(v.expires) {
			delete(s.codes, k)
		}
	}
	for k, v := range s.devices {
		if now.After(v.expires) {
			delete(s.devices, k)
		}
	}
}

// StartCode returns the URL the operator opens to log in.
func (s *Service) StartCode(ctx context.Context, providerID, name, redirectURI string) (string, error) {
	u, _, err := s.StartLogin(ctx, providerID, name, redirectURI)
	return u, err
}

// StartLogin is StartCode that also returns the login state, for callbacks
// that do not carry it (Zed).
func (s *Service) StartLogin(ctx context.Context, providerID, name, redirectURI string) (authURL, loginState string, err error) {
	p, err := s.provider(ctx, providerID)
	if err != nil {
		return "", "", err
	}
	if p, err = withOptions(ctx, p); err != nil {
		return "", "", err
	}
	if !p.OAuth.SupportsCode() {
		return "", "", fmt.Errorf("%w: provider %q supports only the device flow", shared.ErrInvalid, p.ID)
	}
	state := randomToken()
	verifier, challenge := "", ""
	if p.OAuth.UsePKCE {
		verifier = randomToken()
		sum := sha256.Sum256([]byte(verifier))
		challenge = base64.RawURLEncoding.EncodeToString(sum[:])
	}
	u, err := s.Client.AuthorizeURL(p, redirectURI, state, challenge)
	if err != nil {
		return "", "", err
	}
	now := s.Clock.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gc(now)
	if len(s.codes) >= maxPending {
		return "", "", fmt.Errorf("%w: too many pending logins", shared.ErrConflict)
	}
	s.codes[state] = &codeLogin{provider: p, name: name, redirectURI: redirectURI, verifier: verifier, expires: now.Add(StateTTL)}
	return u, state, nil
}

// Callback completes an authorization-code login. The state is consumed
// whether or not the exchange succeeds.
func (s *Service) Callback(ctx context.Context, state, code string) (*connection.Connection, error) {
	now := s.Clock.Now()
	s.mu.Lock()
	s.gc(now)
	l, ok := s.codes[state]
	delete(s.codes, state)
	s.mu.Unlock()
	if !ok || state == "" {
		return nil, fmt.Errorf("%w: unknown or expired login state", shared.ErrInvalid)
	}
	if code == "" {
		return nil, fmt.Errorf("%w: missing authorization code", shared.ErrInvalid)
	}
	t, err := s.Client.ExchangeCode(ctx, l.provider, code, l.redirectURI, l.verifier, state)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", shared.ErrInvalid, err)
	}
	return s.save(ctx, l.provider, l.name, t)
}

// Exchange completes a login from a pasted token or callback URL, for
// providers whose paste carries everything (no pending login needed).
func (s *Service) Exchange(ctx context.Context, providerID, code string) (*connection.Connection, error) {
	p, err := s.provider(ctx, providerID)
	if err != nil {
		return nil, err
	}
	t, err := s.Client.ExchangeCode(ctx, p, code, "", "", "")
	if err != nil {
		return nil, fmt.Errorf("%w: %v", shared.ErrInvalid, err)
	}
	return s.save(ctx, p, "", t)
}

type reconnectKey struct{}

// WithReconnect makes a login finished under the returned context refresh the
// credentials of an existing connection instead of adding a new one, so its
// id, name, priority and settings survive signing in again.
func WithReconnect(ctx context.Context, connectionID string) context.Context {
	if connectionID == "" {
		return ctx
	}
	return context.WithValue(ctx, reconnectKey{}, connectionID)
}

// ErrReconnectNotFound: the connection to sign in again is gone or belongs to
// another provider.
var ErrReconnectNotFound = fmt.Errorf("%w: Connection to reconnect not found for this provider", shared.ErrNotFound)

func (s *Service) reconnect(ctx context.Context, id string, fresh *connection.Connection) (*connection.Connection, error) {
	old, err := s.Connections.Get(ctx, id)
	if err != nil || old.Provider != fresh.Provider {
		return nil, ErrReconnectNotFound
	}
	old.AuthType, old.AccessToken, old.ExpiresAt = fresh.AuthType, fresh.AccessToken, fresh.ExpiresAt
	if fresh.RefreshToken != "" {
		old.RefreshToken = fresh.RefreshToken
	}
	if fresh.APIKey != "" {
		old.APIKey = fresh.APIKey
	}
	if old.Options == nil {
		old.Options = map[string]string{}
	}
	for k, v := range fresh.Options {
		if k != connection.OAuthPSDOptionsKey && v != "" {
			old.Options[k] = v
		}
	}
	psd := map[string]any{}
	for _, c := range []*connection.Connection{old, fresh} {
		if raw := c.Options[connection.OAuthPSDOptionsKey]; raw != "" {
			_ = json.Unmarshal([]byte(raw), &psd)
		}
	}
	if len(psd) > 0 {
		connection.SetPSD(old, psd)
	}
	old.Status, old.LastError, old.LastErrorStatus, old.BackoffLevel = fresh.Status, "", 0, 0
	old.UpdatedAt = s.Clock.Now()
	return old, s.Connections.Save(ctx, old)
}

// StartDevice begins a device-code login.
func (s *Service) StartDevice(ctx context.Context, providerID, name string) (DeviceStart, error) {
	p, err := s.provider(ctx, providerID)
	if err != nil {
		return DeviceStart{}, err
	}
	if p, err = withOptions(ctx, p); err != nil {
		return DeviceStart{}, err
	}
	if !p.OAuth.SupportsDevice() {
		return DeviceStart{}, fmt.Errorf("%w: provider %q has no device flow", shared.ErrInvalid, p.ID)
	}
	d, err := s.Client.StartDevice(ctx, p)
	if err != nil {
		return DeviceStart{}, fmt.Errorf("%w: %v", shared.ErrInvalid, err)
	}
	now := s.Clock.Now()
	id := randomToken()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gc(now)
	if len(s.devices) >= maxPending {
		return DeviceStart{}, fmt.Errorf("%w: too many pending logins", shared.ErrConflict)
	}
	s.devices[id] = &deviceLogin{provider: p, name: name, deviceCode: d.DeviceCode, interval: d.Interval,
		nextPoll: now, expires: now.Add(d.ExpiresIn), extra: d.Internal}
	return DeviceStart{FlowID: id, UserCode: d.UserCode, VerificationURI: d.VerificationURI,
		VerificationURIComplete: d.VerificationURIComplete, ExpiresIn: d.ExpiresIn, Interval: d.Interval}, nil
}

// PollDevice checks a device login once. It returns StatusPending until the
// user approves, then the new connection. Polling faster than the provider's
// interval is answered locally without calling the provider.
func (s *Service) PollDevice(ctx context.Context, flowID string) (string, *connection.Connection, error) {
	now := s.Clock.Now()
	s.mu.Lock()
	s.gc(now)
	l, ok := s.devices[flowID]
	if ok && now.Before(l.nextPoll) {
		s.mu.Unlock()
		return StatusPending, nil, nil
	}
	if ok {
		l.nextPoll = now.Add(l.interval)
	}
	s.mu.Unlock()
	if !ok {
		return "", nil, fmt.Errorf("%w: unknown or expired device login", shared.ErrNotFound)
	}

	t, err := s.Client.PollDevice(ctx, l.provider, l.deviceCode, l.extra)
	switch {
	case errors.Is(err, port.ErrAuthorizationPending):
		return StatusPending, nil, nil
	case errors.Is(err, port.ErrSlowDown):
		// GitHub raises its required interval by five seconds for every poll
		// that arrives too early. Adding five to our own interval is not
		// enough when the provider advertises a larger one: we would keep
		// lagging behind and never reach the approved token. Take whichever
		// is larger, with a bound so a bad value cannot outlive the device code.
		s.mu.Lock()
		delay := l.interval + 5*time.Second
		var slow port.SlowDownError
		if errors.As(err, &slow) && slow.RetryAfter > delay {
			delay = slow.RetryAfter
		}
		if delay > 60*time.Second {
			delay = 60 * time.Second
		}
		l.interval = delay
		l.nextPoll = s.Clock.Now().Add(l.interval)
		s.mu.Unlock()
		return StatusPending, nil, nil
	case err != nil:
		s.forget(flowID)
		return "", nil, fmt.Errorf("%w: %v", shared.ErrInvalid, err)
	}
	s.forget(flowID)
	c, err := s.save(ctx, l.provider, l.name, t)
	if err != nil {
		return "", nil, err
	}
	return StatusComplete, c, nil
}

// DeviceInterval reports the pacing currently used for a device login, in
// seconds. Zero means the flow is unknown or already finished. The dashboard
// uses it to match the server-side backoff instead of polling at a fixed rate.
func (s *Service) DeviceInterval(flowID string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.devices[flowID]
	if l == nil {
		return 0
	}
	return int(l.interval / time.Second)
}

func (s *Service) forget(flowID string) {
	s.mu.Lock()
	delete(s.devices, flowID)
	s.mu.Unlock()
}

func (s *Service) save(ctx context.Context, p catalog.Provider, name string, l port.OAuthLogin) (*connection.Connection, error) {
	c, err := connection.NewOAuth(s.NewID(), p.ID, name, l.Tokens, s.Clock.Now())
	if err != nil {
		return nil, err
	}
	if l.APIKey != "" {
		c.APIKey = l.APIKey
	}
	if l.Email != "" {
		if c.Options == nil {
			c.Options = map[string]string{}
		}
		c.Options["email"] = l.Email
	}
	if l.DisplayName != "" {
		if c.Options == nil {
			c.Options = map[string]string{}
		}
		c.Options["displayName"] = l.DisplayName
	}
	if l.ProjectID != "" {
		if c.Options == nil {
			c.Options = map[string]string{}
		}
		c.Options["projectId"] = l.ProjectID
	}
	if l.PSD != nil {
		connection.SetPSD(c, l.PSD)
	}
	if id, _ := ctx.Value(reconnectKey{}).(string); id != "" {
		return s.reconnect(ctx, id, c)
	}
	return c, s.Connections.Save(ctx, c)
}

// Import stores an externally obtained OAuth credential set (bulk / token
// imports) as a new connection of providerID.
func (s *Service) Import(ctx context.Context, providerID, name string, l port.OAuthLogin) (*connection.Connection, error) {
	p, err := s.provider(ctx, providerID)
	if err != nil {
		return nil, err
	}
	return s.save(ctx, p, name, l)
}

// ImportLease adds a connection that borrows the MiniMax Code desktop app's
// sign-in. There is one per provider and data directory: an existing one is
// returned with reused set.
func (s *Service) ImportLease(ctx context.Context, providerID, name, dataDir string, dirOf func(override string) string) (c *connection.Connection, reused bool, err error) {
	p, err := s.provider(ctx, providerID)
	if err != nil {
		return nil, false, err
	}
	all, err := s.Connections.List(ctx)
	if err != nil {
		return nil, false, err
	}
	for _, c := range all {
		if c.Provider == p.ID && c.AuthType == connection.AuthLease {
			var psd struct {
				Dir string `json:"mcodeDataDir"`
			}
			_ = json.Unmarshal([]byte(c.Options[connection.OAuthPSDOptionsKey]), &psd)
			if dirOf(psd.Dir) == dataDir {
				return c, true, nil
			}
		}
	}
	if c, err = connection.NewLease(s.NewID(), p.ID, name, dataDir, s.Clock.Now()); err != nil {
		return nil, false, err
	}
	return c, false, s.Connections.Save(ctx, c)
}
