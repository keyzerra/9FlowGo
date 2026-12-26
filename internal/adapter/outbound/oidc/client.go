// Package oidc is a minimal OpenID Connect relying-party client built on the
// standard library: discovery, code exchange (client_secret_post + PKCE) and
// ID-token verification (RS256/RS384/RS512/PS256/ES256/ES384 via JWKS).
package oidc

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/dashauth"
)

// Client implements dashauth.OIDC.
type Client struct {
	HTTP *http.Client
	Now  func() time.Time

	mu   sync.Mutex
	disc map[string]cachedDisc
	jwks map[string]cachedKeys
}

type cachedDisc struct {
	d     dashauth.Discovery
	until time.Time
}

type cachedKeys struct {
	keys  map[string]crypto.PublicKey
	until time.Time
}

var _ dashauth.OIDC = (*Client)(nil)

const cacheTTL = 10 * time.Minute

func (c *Client) http() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 10 * time.Second}
}

func (c *Client) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// secureURL checks an endpoint. Plain http is the operator's choice, for
// identity providers inside their network.
func secureURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return fmt.Errorf("invalid URL %q", raw)
	}
	return nil
}

func (c *Client) getJSON(ctx context.Context, raw string, v any) error {
	if err := secureURL(raw); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.http().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s: HTTP %d", raw, resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(v)
}

func (c *Client) Discover(ctx context.Context, issuer string) (dashauth.Discovery, error) {
	issuer = strings.TrimRight(issuer, "/")
	c.mu.Lock()
	if e, ok := c.disc[issuer]; ok && c.now().Before(e.until) {
		c.mu.Unlock()
		return e.d, nil
	}
	c.mu.Unlock()
	var d dashauth.Discovery
	if err := c.getJSON(ctx, issuer+"/.well-known/openid-configuration", &d); err != nil {
		return d, fmt.Errorf("OIDC discovery: %w", err)
	}
	// The provider may be reached under another name than it gives itself (an
	// internal address); tokens must carry its own name.
	if d.Issuer == "" {
		d.Issuer = issuer
	}
	for _, u := range []string{d.AuthorizationEndpoint, d.TokenEndpoint, d.JWKSURI} {
		if err := secureURL(u); err != nil {
			return d, fmt.Errorf("OIDC discovery: %w", err)
		}
	}
	c.mu.Lock()
	if c.disc == nil {
		c.disc = map[string]cachedDisc{}
	}
	c.disc[issuer] = cachedDisc{d, c.now().Add(cacheTTL)}
	c.mu.Unlock()
	return d, nil
}

func (c *Client) Exchange(ctx context.Context, d dashauth.Discovery, clientID, clientSecret, code, redirectURI, verifier string) (string, error) {
	form := url.Values{"grant_type": {"authorization_code"}, "client_id": {clientID}, "code": {code},
		"redirect_uri": {redirectURI}, "code_verifier": {verifier}}
	if clientSecret != "" {
		form.Set("client_secret", clientSecret)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.TokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := c.http().Do(req)
	if err != nil {
		return "", fmt.Errorf("token exchange: %w", err)
	}
	defer resp.Body.Close()
	var body struct {
		IDToken string `json:"id_token"`
		Error   string `json:"error"`
		Desc    string `json:"error_description"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body)
	if resp.StatusCode != http.StatusOK {
		msg := body.Desc
		if msg == "" {
			msg = body.Error
		}
		return "", fmt.Errorf("token exchange failed (%d): %s", resp.StatusCode, truncate(msg, 200))
	}
	if body.IDToken == "" {
		return "", errors.New("identity provider returned no id_token")
	}
	return body.IDToken, nil
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// ---- ID token verification ----

type jwk struct {
	Kty string `json:"kty"`
	Kid string `json:"kid"`
	Use string `json:"use"`
	N   string `json:"n"`
	E   string `json:"e"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
}

var b64 = base64.RawURLEncoding

func parseJWK(k jwk) (crypto.PublicKey, error) {
	switch k.Kty {
	case "RSA":
		n, err1 := b64.DecodeString(k.N)
		e, err2 := b64.DecodeString(k.E)
		if err1 != nil || err2 != nil || len(e) > 4 || len(n) < 256 {
			return nil, errors.New("bad RSA key")
		}
		var exp int
		for _, b := range e {
			exp = exp<<8 | int(b)
		}
		return &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: exp}, nil
	case "EC":
		var curve elliptic.Curve
		switch k.Crv {
		case "P-256":
			curve = elliptic.P256()
		case "P-384":
			curve = elliptic.P384()
		case "P-521":
			curve = elliptic.P521()
		default:
			return nil, errors.New("unsupported curve")
		}
		x, err1 := b64.DecodeString(k.X)
		y, err2 := b64.DecodeString(k.Y)
		if err1 != nil || err2 != nil {
			return nil, errors.New("bad EC key")
		}
		size := (curve.Params().BitSize + 7) / 8
		if len(x) != size || len(y) != size {
			return nil, errors.New("bad EC key size")
		}
		raw := append([]byte{4}, append(x, y...)...)
		pk, err := ecdsa.ParseUncompressedPublicKey(curve, raw)
		if err != nil {
			return nil, err
		}
		return pk, nil
	}
	return nil, errors.New("unsupported key type")
}

func (c *Client) keys(ctx context.Context, jwksURI string, refresh bool) (map[string]crypto.PublicKey, error) {
	c.mu.Lock()
	if e, ok := c.jwks[jwksURI]; ok && !refresh && c.now().Before(e.until) {
		c.mu.Unlock()
		return e.keys, nil
	}
	c.mu.Unlock()
	var set struct {
		Keys []jwk `json:"keys"`
	}
	if err := c.getJSON(ctx, jwksURI, &set); err != nil {
		return nil, fmt.Errorf("JWKS: %w", err)
	}
	keys := map[string]crypto.PublicKey{}
	for _, k := range set.Keys {
		if k.Use != "" && k.Use != "sig" {
			continue
		}
		if pk, err := parseJWK(k); err == nil {
			keys[k.Kid] = pk
		}
	}
	c.mu.Lock()
	if c.jwks == nil {
		c.jwks = map[string]cachedKeys{}
	}
	c.jwks[jwksURI] = cachedKeys{keys, c.now().Add(cacheTTL)}
	c.mu.Unlock()
	return keys, nil
}

func verifySig(alg string, key crypto.PublicKey, signed, sig []byte) error {
	var h crypto.Hash
	switch alg {
	case "RS256", "PS256", "ES256":
		h = crypto.SHA256
	case "RS384", "PS384", "ES384":
		h = crypto.SHA384
	case "RS512", "PS512", "ES512":
		h = crypto.SHA512
	default:
		return fmt.Errorf("unsupported alg %q", alg)
	}
	var digest []byte
	switch h {
	case crypto.SHA256:
		d := sha256.Sum256(signed)
		digest = d[:]
	case crypto.SHA384:
		d := sha512.Sum384(signed)
		digest = d[:]
	default:
		d := sha512.Sum512(signed)
		digest = d[:]
	}
	switch k := key.(type) {
	case *rsa.PublicKey:
		if strings.HasPrefix(alg, "RS") {
			return rsa.VerifyPKCS1v15(k, h, digest, sig)
		}
		if strings.HasPrefix(alg, "PS") {
			return rsa.VerifyPSS(k, h, digest, sig, nil)
		}
	case *ecdsa.PublicKey:
		size := (k.Curve.Params().BitSize + 7) / 8
		if !strings.HasPrefix(alg, "ES") || len(sig) != 2*size {
			break
		}
		r, s := new(big.Int).SetBytes(sig[:size]), new(big.Int).SetBytes(sig[size:])
		if ecdsa.Verify(k, digest, r, s) {
			return nil
		}
		return errors.New("bad signature")
	}
	return fmt.Errorf("key type does not match alg %q", alg)
}

type audience []string

func (a *audience) UnmarshalJSON(b []byte) error {
	var one string
	if json.Unmarshal(b, &one) == nil {
		*a = []string{one}
		return nil
	}
	var many []string
	if err := json.Unmarshal(b, &many); err != nil {
		return err
	}
	*a = many
	return nil
}

type idClaims struct {
	Iss           string   `json:"iss"`
	Sub           string   `json:"sub"`
	Aud           audience `json:"aud"`
	Azp           string   `json:"azp"`
	Exp           float64  `json:"exp"`
	Iat           float64  `json:"iat"`
	Nonce         string   `json:"nonce"`
	Email         string   `json:"email"`
	EmailVerified any      `json:"email_verified"`
	Name          string   `json:"name"`
	PreferredUser string   `json:"preferred_username"`
	GivenName     string   `json:"given_name"`
}

const skew = 60 * time.Second

func (c *Client) Verify(ctx context.Context, d dashauth.Discovery, raw, clientID, nonce string) (dashauth.IDToken, error) {
	var out dashauth.IDToken
	parts := strings.Split(raw, ".")
	if len(parts) != 3 || len(raw) > 16<<10 {
		return out, errors.New("malformed id_token")
	}
	hb, err := b64.DecodeString(parts[0])
	if err != nil {
		return out, errors.New("malformed id_token header")
	}
	var hdr struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := json.Unmarshal(hb, &hdr); err != nil {
		return out, errors.New("malformed id_token header")
	}
	sig, err := b64.DecodeString(parts[2])
	if err != nil {
		return out, errors.New("malformed id_token signature")
	}
	signed := []byte(parts[0] + "." + parts[1])
	check := func(refresh bool) error {
		keys, err := c.keys(ctx, d.JWKSURI, refresh)
		if err != nil {
			return err
		}
		if k, ok := keys[hdr.Kid]; ok {
			return verifySig(hdr.Alg, k, signed, sig)
		}
		if hdr.Kid == "" && len(keys) == 1 {
			for _, k := range keys {
				return verifySig(hdr.Alg, k, signed, sig)
			}
		}
		return errors.New("signing key not found")
	}
	if err := check(false); err != nil {
		// Key rotation: refetch the JWKS once.
		if err2 := check(true); err2 != nil {
			return out, fmt.Errorf("id_token signature: %v", err2)
		}
	}
	pb, err := b64.DecodeString(parts[1])
	if err != nil {
		return out, errors.New("malformed id_token payload")
	}
	var cl idClaims
	if err := json.Unmarshal(pb, &cl); err != nil {
		return out, errors.New("malformed id_token payload")
	}
	now := c.now()
	switch {
	case strings.TrimRight(cl.Iss, "/") != strings.TrimRight(d.Issuer, "/"):
		return out, errors.New("id_token issuer mismatch")
	case !contains(cl.Aud, clientID):
		return out, errors.New("id_token audience mismatch")
	case len(cl.Aud) > 1 && cl.Azp != "" && cl.Azp != clientID:
		return out, errors.New("id_token azp mismatch")
	case cl.Exp == 0 || now.After(time.Unix(int64(cl.Exp), 0).Add(skew)):
		return out, errors.New("id_token expired")
	case cl.Iat != 0 && time.Unix(int64(cl.Iat), 0).After(now.Add(skew)):
		return out, errors.New("id_token issued in the future")
	case nonce == "" || cl.Nonce != nonce:
		return out, errors.New("id_token nonce mismatch")
	case cl.Sub == "":
		return out, errors.New("id_token has no subject")
	}
	out.Subject, out.Email = cl.Sub, cl.Email
	out.EmailVerified = cl.EmailVerified == true || cl.EmailVerified == "true"
	out.Name = firstNonEmpty(cl.PreferredUser, cl.Email, cl.Name, cl.GivenName, cl.Sub)
	return out, nil
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// ProbeSecret posts a dummy authorization code with the client secret: an
// invalid_client style error means the secret was refused, any other error
// (invalid_grant) means it was accepted (from 9router src/lib/auth/oidc.js
// probeOidcClientSecret). The secret goes only to the discovered token
// endpoint, which must be https.
func (c *Client) ProbeSecret(ctx context.Context, d dashauth.Discovery, clientID, clientSecret, redirectURI string) (*bool, string) {
	if err := secureURL(d.TokenEndpoint); err != nil {
		return nil, "token endpoint is not usable: " + err.Error()
	}
	form := url.Values{"grant_type": {"authorization_code"}, "client_id": {clientID}, "client_secret": {clientSecret},
		"code": {"__oidc_test_invalid_code__"}, "redirect_uri": {redirectURI}, "code_verifier": {"__oidc_test_invalid_verifier__"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.TokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err.Error()
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := c.http().Do(req)
	if err != nil {
		return nil, "token endpoint unreachable"
	}
	defer resp.Body.Close()
	var body struct {
		Error string `json:"error"`
		Desc  string `json:"error_description"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body)
	yes, no := true, false
	if resp.StatusCode/100 == 2 {
		return &yes, "Client secret was accepted by the token endpoint."
	}
	code := strings.ToLower(body.Error)
	desc := body.Desc
	if desc == "" {
		desc = body.Error
	}
	if code == "invalid_client" || code == "unauthorized_client" || clientErrRe.MatchString(desc) {
		return &no, truncate(firstNonEmpty(desc, "client authentication failed"), 200)
	}
	if code == "invalid_grant" || code == "invalid_code" || grantErrRe.MatchString(desc) {
		return &yes, "Client secret was accepted; the token exchange failed only because the test authorization code is invalid."
	}
	return nil, truncate(firstNonEmpty(desc, fmt.Sprintf("token endpoint responded with %d", resp.StatusCode)), 200)
}

var grantErrRe = regexp.MustCompile(`(?i)grant|code`)

var clientErrRe = regexp.MustCompile(`(?i)client.*(invalid|failed|mismatch)`)

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}
