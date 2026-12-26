package dashauth

import (
	"context"
	"fmt"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/domain/auth"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// SAMLAssertion holds the verified subject of a SAML response.
type SAMLAssertion struct {
	NameID     string
	Attributes map[string][]string // by Name and by FriendlyName
}

// IdPMetadata is what an IdP metadata document provides.
type IdPMetadata struct {
	EntityID   string
	EntryPoint string
	CertPEM    string
}

// SAML is the driven port for the SAML service provider library.
type SAML interface {
	// AuthnRequest builds the HTTP-Redirect URL to the IdP and returns the
	// request ID the response must answer.
	AuthnRequest(cfg auth.SAMLConfig, acsURL string) (redirectURL, requestID string, err error)
	// ParseResponse verifies a base64 SAMLResponse (signature with the IdP
	// certificate, issuer, audience, destination, time window, replay, and
	// InResponseTo one of requestIDs, or any when there are none) and returns
	// the assertion subject.
	ParseResponse(cfg auth.SAMLConfig, acsURL, samlResponse string, requestIDs []string) (SAMLAssertion, error)
	// Metadata returns the SP metadata XML.
	Metadata(cfg auth.SAMLConfig, acsURL string) ([]byte, error)
	// ParseIdPMetadata extracts entity ID, SSO URL and signing certificate.
	ParseIdPMetadata(xml []byte) (IdPMetadata, error)
}

var samlEmailKeys = []string{
	"email", "emailAddress", "mail", "upn",
	"http://schemas.xmlsoap.org/ws/2005/05/identity/claims/emailaddress",
	"http://schemas.xmlsoap.org/ws/2005/05/identity/claims/upn",
	"urn:oid:0.9.2342.19200300.100.1.3",
}

var samlNameKeys = []string{
	"displayName", "name", "cn", "commonName",
	"http://schemas.xmlsoap.org/ws/2005/05/identity/claims/name",
	"http://schemas.xmlsoap.org/ws/2005/05/identity/claims/givenname",
	"urn:oid:2.16.840.1.113730.3.1.241",
}

func firstAttr(a SAMLAssertion, custom string, keys []string) string {
	if custom != "" {
		if v := a.Attributes[custom]; len(v) > 0 {
			return v[0]
		}
	}
	for _, k := range keys {
		if v := a.Attributes[k]; len(v) > 0 && strings.TrimSpace(v[0]) != "" {
			return v[0]
		}
	}
	return ""
}

// PickEmail mirrors the original's claim lookup, down to the NameID.
func PickEmail(a SAMLAssertion, cfg auth.SAMLConfig) string {
	if e := firstAttr(a, cfg.AttributeEmail, samlEmailKeys); e != "" {
		return strings.TrimSpace(e)
	}
	return strings.TrimSpace(a.NameID)
}

func pickName(a SAMLAssertion, cfg auth.SAMLConfig, email string) string {
	if n := firstAttr(a, cfg.AttributeName, samlNameKeys); n != "" {
		return n
	}
	g, sn := firstAttr(a, "", []string{"givenName"}), firstAttr(a, "", []string{"sn", "surname"})
	if n := strings.TrimSpace(g + " " + sn); n != "" {
		return n
	}
	return firstNonEmpty(email, "SAML user")
}

// SAMLStart returns the IdP redirect URL and the request ID to bind to the
// browser (as a cookie) for the assertion consumer service.
func (s *Service) SAMLStart(ctx context.Context, acsURL string) (string, string, error) {
	cfg, err := s.Repo.Get(ctx)
	if err != nil {
		return "", "", err
	}
	if !cfg.SAMLEnabled() || s.SAML == nil {
		return "", "", fmt.Errorf("%w: SAML login is not configured", shared.ErrInvalid)
	}
	u, id, err := s.SAML.AuthnRequest(cfg.SAML, acsURL)
	if err != nil {
		return "", "", fmt.Errorf("%w: %v", shared.ErrUnavailable, err)
	}
	return u, id, nil
}

// SAMLCallback verifies the IdP's response. cookieID is the request ID bound
// to the browser, which the response must answer. Without one the login was
// started at the IdP (its app launcher), or the browser kept the cookie back
// on the cross-site POST: the signature and single use still protect it.
func (s *Service) SAMLCallback(ctx context.Context, ip, cookieID, samlResponse, acsURL string) (string, error) {
	now := s.Clock.Now()
	if wait := s.Limiter.Locked(ip, now); wait > 0 {
		return "", &LoginError{Err: shared.ErrTooManyRequests, RetryAfter: wait,
			Message: tooMany(wait)}
	}
	fail := func(err error) (string, error) {
		s.Limiter.Fail(ip, now)
		return "", err
	}
	if samlResponse == "" || len(samlResponse) > 1<<20 {
		return fail(fmt.Errorf("%w: missing SAMLResponse", shared.ErrInvalid))
	}
	cfg, err := s.Repo.Get(ctx)
	if err != nil {
		return "", err
	}
	if !cfg.SAMLEnabled() || s.SAML == nil {
		return "", fmt.Errorf("%w: SAML login is not configured", shared.ErrInvalid)
	}
	var ids []string
	if cookieID != "" {
		ids = []string{cookieID}
	}
	a, err := s.SAML.ParseResponse(cfg.SAML, acsURL, samlResponse, ids)
	if err != nil {
		return fail(fmt.Errorf("%w: SAML response rejected: %v", shared.ErrUnauthorized, err))
	}
	email := PickEmail(a, cfg.SAML)
	if !cfg.SAML.EmailAllowed(email) {
		return fail(fmt.Errorf("%w: this account is not allowed to sign in", shared.ErrForbidden))
	}
	s.Limiter.Success(ip)
	return s.issue(Claims{Method: "saml", Sub: a.NameID, Email: email, Name: pickName(a, cfg.SAML, email)})
}

// SAMLMetadata returns the SP metadata for the IdP administrator.
func (s *Service) SAMLMetadata(ctx context.Context, acsURL string) ([]byte, error) {
	if s.SAML == nil {
		return nil, fmt.Errorf("%w: SAML is not available", shared.ErrInvalid)
	}
	cfg, err := s.Repo.Get(ctx)
	if err != nil {
		return nil, err
	}
	return s.SAML.Metadata(cfg.SAML, acsURL)
}
