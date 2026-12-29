package dashauth

import (
	"cmp"
	"context"
	"crypto/rand"
	"fmt"
	"net/url"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/domain/auth"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// Configuration tests (from 9router src/app/api/auth/{oidc,saml}/test):
// check the values the admin is about to save without logging in.

// SecretProber is an optional OIDC adapter capability: it posts a dummy
// authorization code to the token endpoint and tells from the error whether
// the client secret was accepted.
type SecretProber interface {
	ProbeSecret(ctx context.Context, d Discovery, clientID, clientSecret, redirectURI string) (valid *bool, message string)
}

// OIDCTestInput overrides the saved values; nil keeps the saved one.
type OIDCTestInput struct {
	IssuerURL    *string `json:"issuerUrl"`
	ClientID     *string `json:"clientId"`
	ClientSecret *string `json:"clientSecret"`
	Scopes       *string `json:"scopes"`
}

// OIDCTestResult never carries the secret.
type OIDCTestResult struct {
	OK                    bool   `json:"ok"`
	DiscoveryOK           bool   `json:"discoveryOk"`
	ClientSecretTested    bool   `json:"clientSecretTested"`
	ClientSecretValid     *bool  `json:"clientSecretValid"`
	IssuerURL             string `json:"issuerUrl"`
	ClientID              string `json:"clientId"`
	Scopes                string `json:"scopes"`
	RedirectURI           string `json:"redirectUri"`
	AuthorizationEndpoint string `json:"authorizationEndpoint"`
	TokenEndpoint         string `json:"tokenEndpoint"`
	JWKSURI               string `json:"jwksUri"`
	Message               string `json:"message,omitempty"`
	Error                 string `json:"error,omitempty"`
}

func pick(override *string, saved string) string {
	if override != nil && strings.TrimSpace(*override) != "" {
		return strings.TrimSpace(*override)
	}
	return strings.TrimSpace(saved)
}

// TestOIDC runs discovery and, when a secret is known, probes it.
func (s *Service) TestOIDC(ctx context.Context, in OIDCTestInput, redirectURI string) (OIDCTestResult, error) {
	if s.OIDC == nil {
		return OIDCTestResult{}, fmt.Errorf("%w: OIDC is not available", shared.ErrInvalid)
	}
	cfg, err := s.Repo.Get(ctx)
	if err != nil {
		return OIDCTestResult{}, err
	}
	r := OIDCTestResult{
		IssuerURL: pick(in.IssuerURL, cfg.OIDC.IssuerURL), ClientID: pick(in.ClientID, cfg.OIDC.ClientID),
		Scopes: pick(in.Scopes, cfg.OIDC.Scopes), RedirectURI: redirectURI,
	}
	if r.Scopes == "" {
		r.Scopes = "openid profile email"
	}
	secret := strings.TrimSpace(cfg.OIDC.ClientSecret)
	if in.ClientSecret != nil {
		secret = strings.TrimSpace(*in.ClientSecret)
	}
	if r.IssuerURL == "" {
		return r, fmt.Errorf("%w: Issuer URL is required", shared.ErrInvalid)
	}
	if r.ClientID == "" {
		return r, fmt.Errorf("%w: Client ID is required", shared.ErrInvalid)
	}
	d, err := s.OIDC.Discover(ctx, r.IssuerURL)
	if err != nil {
		return r, fmt.Errorf("Failed to load OIDC discovery document from %s/.well-known/openid-configuration (%w)", strings.TrimRight(r.IssuerURL, "/"), err)
	}
	r.DiscoveryOK, r.AuthorizationEndpoint, r.TokenEndpoint, r.JWKSURI = true, d.AuthorizationEndpoint, d.TokenEndpoint, d.JWKSURI
	r.OK = true
	if secret == "" {
		r.Message = "No client secret was provided, so secret validation was skipped."
		return r, nil
	}
	p, ok := s.OIDC.(SecretProber)
	if !ok {
		r.Message = "Discovery loaded; the client secret was not tested."
		return r, nil
	}
	valid, msg := p.ProbeSecret(ctx, d, r.ClientID, secret, redirectURI)
	r.ClientSecretTested, r.ClientSecretValid, r.Message = true, valid, msg
	if valid != nil && !*valid {
		r.OK, r.Error = false, "Discovery loaded, but the client secret is not valid: "+msg
	}
	return r, nil
}

// SAMLTestInput overrides the saved values; nil keeps the saved one.
type SAMLTestInput struct {
	EntryPoint *string `json:"entryPoint"`
	SPEntityID *string `json:"spEntityId"`
	IdPCert    *string `json:"idpCert"`
	// The names the settings page uses.
	PageEntryPoint *string `json:"samlEntryPoint"`
	PageIssuer     *string `json:"samlIssuer"`
	PageCert       *string `json:"samlCert"`
}

// TestSAML validates the SAML values offline.
func (s *Service) TestSAML(ctx context.Context, in SAMLTestInput, acsURL, metadataURL string) (map[string]any, error) {
	cfg, err := s.Repo.Get(ctx)
	if err != nil {
		return nil, err
	}
	in.EntryPoint, in.SPEntityID, in.IdPCert = cmp.Or(in.PageEntryPoint, in.EntryPoint), cmp.Or(in.PageIssuer, in.SPEntityID), cmp.Or(in.PageCert, in.IdPCert)
	entry := pick(in.EntryPoint, cfg.SAML.EntryPoint)
	issuer := pick(in.SPEntityID, cfg.SAML.SPEntityID)
	if issuer == "" {
		issuer = auth.DefaultSPEntityID
	}
	cert := strings.TrimSpace(cfg.SAML.IdPCert)
	if in.IdPCert != nil {
		cert = strings.TrimSpace(*in.IdPCert)
	}
	if entry == "" {
		return nil, fmt.Errorf("%w: Single Sign-On Service URL (samlEntryPoint) is required", shared.ErrInvalid)
	}
	if u, err := url.Parse(entry); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return nil, fmt.Errorf("%w: Single Sign-On Service URL must be a valid URL", shared.ErrInvalid)
	}
	if cert == "" {
		return nil, fmt.Errorf("%w: IdP X.509 Certificate (samlCert) is required", shared.ErrInvalid)
	}
	if _, err := auth.NormalizeCert(cert); err != nil {
		return nil, fmt.Errorf("%w: Invalid IdP X.509 Certificate format", shared.ErrInvalid)
	}
	return map[string]any{"ok": true, "entryPoint": entry, "spEntityId": issuer, "samlEntryPoint": entry, "samlIssuer": issuer, "certValid": true,
		"acsUrl": acsURL, "metadataUrl": metadataURL, "message": "SAML 2.0 configuration verified successfully."}, nil
}

// ResetPassword clears the stored password hash (from 9router
// src/app/api/auth/reset-password): login falls back to INITIAL_PASSWORD or
// the default password, and every session is revoked. In SSO-only mode
// password login is turned back on (SSO stays allowed).
func (s *Service) ResetPassword(ctx context.Context) error {
	cfg, err := s.Repo.Get(ctx)
	if err != nil {
		return err
	}
	cfg.PasswordHash, cfg.Epoch = "", rand.Text()
	if !cfg.PasswordEnabled() {
		cfg.Mode = auth.ModeBoth // SSO-only lockout: password login comes back
	}
	return s.Repo.Save(ctx, cfg)
}
