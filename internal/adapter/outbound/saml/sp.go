// Package saml implements the dashauth.SAML port with
// github.com/crewjam/saml: SP-initiated login over HTTP-Redirect (request)
// and HTTP-POST (response). Responses must be signed by the configured IdP
// certificate, and an assertion is accepted once.
package saml

import (
	"bytes"
	"cmp"
	"encoding/base64"
	"encoding/pem"
	"encoding/xml"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	crewsaml "github.com/crewjam/saml"

	"github.com/keyzerra/9FlowGo/internal/application/dashauth"
	"github.com/keyzerra/9FlowGo/internal/domain/auth"
)

// SP is the adapter. One SP value is shared by all requests so the replay
// cache covers every login.
type SP struct {
	replay replayCache
}

var _ dashauth.SAML = (*SP)(nil)

// replayCache remembers accepted assertion IDs until they expire.
type replayCache struct {
	mu   sync.Mutex
	seen map[string]time.Time
}

func (c *replayCache) Consume(id string, expiresAt time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	if c.seen == nil {
		c.seen = map[string]time.Time{}
	}
	for k, t := range c.seen {
		if now.After(t) {
			delete(c.seen, k)
		}
	}
	if _, ok := c.seen[id]; ok {
		return crewsaml.ErrAssertionReplayed
	}
	if len(c.seen) >= 100_000 {
		return errors.New("replay cache full")
	}
	c.seen[id] = expiresAt
	return nil
}

func certBase64(pemCert string) (string, error) {
	norm, err := auth.NormalizeCert(pemCert)
	if err != nil {
		return "", err
	}
	b, _ := pem.Decode([]byte(norm))
	if b == nil {
		return "", errors.New("invalid IdP certificate")
	}
	return base64.StdEncoding.EncodeToString(b.Bytes), nil
}

func (p *SP) provider(cfg auth.SAMLConfig, acsURL string) (*crewsaml.ServiceProvider, error) {
	acs, err := url.Parse(acsURL)
	if err != nil {
		return nil, err
	}
	meta := *acs
	meta.Path = strings.TrimSuffix(meta.Path, "/acs") + "/metadata"
	sp := &crewsaml.ServiceProvider{
		EntityID:                         cfg.SPEntity(),
		AcsURL:                           *acs,
		MetadataURL:                      meta,
		AllowIDPInitiated:                false,
		AssertionConsumerServiceBindings: []string{crewsaml.HTTPPostBinding},
		AuthnNameIDFormat:                crewsaml.EmailAddressNameIDFormat,
		ReplayCache:                      &p.replay,
		// The browser may reach us through a proxy or tunnel; the
		// SubjectConfirmation Address (rarely sent) is not checked.
		ClientAddress: nil,
	}
	if cfg.IdPCert != "" || cfg.EntryPoint != "" {
		cert, err := certBase64(cfg.IdPCert)
		if err != nil {
			return nil, err
		}
		sp.IDPMetadata = &crewsaml.EntityDescriptor{
			EntityID: cfg.IdPEntityID,
			IDPSSODescriptors: []crewsaml.IDPSSODescriptor{{
				SSODescriptor: crewsaml.SSODescriptor{RoleDescriptor: crewsaml.RoleDescriptor{
					ProtocolSupportEnumeration: "urn:oasis:names:tc:SAML:2.0:protocol",
					KeyDescriptors: []crewsaml.KeyDescriptor{{
						Use:     "signing",
						KeyInfo: crewsaml.KeyInfo{X509Data: crewsaml.X509Data{X509Certificates: []crewsaml.X509Certificate{{Data: cert}}}},
					}},
				}},
				SingleSignOnServices: []crewsaml.Endpoint{{Binding: crewsaml.HTTPRedirectBinding, Location: cfg.EntryPoint}},
			}},
		}
	}
	return sp, nil
}

func (p *SP) AuthnRequest(cfg auth.SAMLConfig, acsURL string) (string, string, error) {
	sp, err := p.provider(cfg, acsURL)
	if err != nil {
		return "", "", err
	}
	if sp.IDPMetadata == nil {
		return "", "", errors.New("SAML is not configured")
	}
	req, err := sp.MakeAuthenticationRequest(cfg.EntryPoint, crewsaml.HTTPRedirectBinding, crewsaml.HTTPPostBinding)
	if err != nil {
		return "", "", err
	}
	u, err := req.Redirect("", sp)
	if err != nil {
		return "", "", err
	}
	return u.String(), req.ID, nil
}

func (p *SP) ParseResponse(cfg auth.SAMLConfig, acsURL, samlResponse string, requestIDs []string) (dashauth.SAMLAssertion, error) {
	sp, err := p.provider(cfg, acsURL)
	if err != nil {
		return dashauth.SAMLAssertion{}, err
	}
	if sp.IDPMetadata == nil {
		return dashauth.SAMLAssertion{}, errors.New("SAML is not configured")
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(samlResponse))
	if err != nil {
		return dashauth.SAMLAssertion{}, errors.New("SAMLResponse is not base64")
	}
	issuer, answers := responseHead(raw)
	if cfg.IdPEntityID == "" { // not set: any issuer the certificate vouches for
		sp.IDPMetadata.EntityID = issuer
	}
	if len(requestIDs) == 0 {
		sp.AllowIDPInitiated = true
		if answers != "" { // to a request this browser has no cookie for
			requestIDs = []string{answers}
		}
	}
	a, err := sp.ParseXMLResponse(raw, requestIDs, sp.AcsURL)
	if err != nil {
		var ire *crewsaml.InvalidResponseError
		if errors.As(err, &ire) && ire.PrivateErr != nil {
			return dashauth.SAMLAssertion{}, ire.PrivateErr
		}
		return dashauth.SAMLAssertion{}, err
	}
	out := dashauth.SAMLAssertion{Attributes: map[string][]string{}}
	if a.Subject != nil && a.Subject.NameID != nil {
		out.NameID = a.Subject.NameID.Value
	}
	for _, st := range a.AttributeStatements {
		for _, at := range st.Attributes {
			var vals []string
			for _, v := range at.Values {
				if v.Value != "" {
					vals = append(vals, v.Value)
				}
			}
			for _, k := range []string{at.Name, at.FriendlyName} {
				if k != "" {
					out.Attributes[k] = append(out.Attributes[k], vals...)
				}
			}
		}
	}
	return out, nil
}

// responseHead reads who sent a response and the request it answers.
func responseHead(raw []byte) (issuer, inResponseTo string) {
	var r struct {
		InResponseTo string `xml:"InResponseTo,attr"`
		Issuer       string `xml:"urn:oasis:names:tc:SAML:2.0:assertion Issuer"`
		Assertion    struct {
			Issuer string `xml:"urn:oasis:names:tc:SAML:2.0:assertion Issuer"`
		} `xml:"urn:oasis:names:tc:SAML:2.0:assertion Assertion"`
	}
	_ = xml.Unmarshal(raw, &r)
	return strings.TrimSpace(cmp.Or(r.Assertion.Issuer, r.Issuer)), r.InResponseTo
}

func (p *SP) Metadata(cfg auth.SAMLConfig, acsURL string) ([]byte, error) {
	sp, err := p.provider(auth.SAMLConfig{SPEntityID: cfg.SPEntityID}, acsURL)
	if err != nil {
		return nil, err
	}
	b, err := xml.MarshalIndent(sp.Metadata(), "", "  ")
	if err != nil {
		return nil, err
	}
	return append([]byte(xml.Header), b...), nil
}

func (p *SP) ParseIdPMetadata(raw []byte) (dashauth.IdPMetadata, error) {
	var ed crewsaml.EntityDescriptor
	dec := xml.NewDecoder(bytes.NewReader(raw))
	dec.Strict = true
	if err := dec.Decode(&ed); err != nil {
		var eds crewsaml.EntitiesDescriptor
		if err2 := xml.Unmarshal(raw, &eds); err2 != nil || len(eds.EntityDescriptors) == 0 {
			return dashauth.IdPMetadata{}, fmt.Errorf("not SAML metadata: %v", err)
		}
		ed = eds.EntityDescriptors[0]
	}
	if len(ed.IDPSSODescriptors) == 0 {
		return dashauth.IdPMetadata{}, errors.New("no IDPSSODescriptor")
	}
	d := ed.IDPSSODescriptors[0]
	out := dashauth.IdPMetadata{EntityID: ed.EntityID}
	for _, s := range d.SingleSignOnServices {
		if s.Binding == crewsaml.HTTPRedirectBinding {
			out.EntryPoint = s.Location
		}
	}
	if out.EntryPoint == "" {
		return dashauth.IdPMetadata{}, errors.New("no HTTP-Redirect SingleSignOnService")
	}
	for _, k := range d.KeyDescriptors {
		if (k.Use == "" || k.Use == "signing") && len(k.KeyInfo.X509Data.X509Certificates) > 0 {
			pemCert, err := auth.NormalizeCert(k.KeyInfo.X509Data.X509Certificates[0].Data)
			if err != nil {
				return dashauth.IdPMetadata{}, err
			}
			out.CertPEM = pemCert
			break
		}
	}
	if out.CertPEM == "" || out.EntityID == "" {
		return dashauth.IdPMetadata{}, errors.New("metadata lacks an entityID or a signing certificate")
	}
	return out, nil
}
