// DPoP (RFC 9449) proof helpers for Google AI plan (ES256 / P-256 device key).
package oauth

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net/url"
)

// isDpopJwk returns true when v is a P-256 EC private JWK (mirror isDpopPrivateJwk).
func isDpopJwk(v map[string]any) bool {
	if v == nil {
		return false
	}
	return v["kty"] == "EC" && v["crv"] == "P-256" &&
		asStr(v["x"]) != "" && asStr(v["y"]) != "" && asStr(v["d"]) != ""
}

func asStr(v any) string {
	s, _ := v.(string)
	return s
}

func b64url(b []byte) string {
	return base64.RawURLEncoding.EncodeToString(b)
}

func randomJti() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	return b64url(b)
}

func sha256Base64Url(s string) string {
	h := sha256.Sum256([]byte(s))
	return b64url(h[:])
}

func fill32(n *big.Int) []byte {
	out := make([]byte, 32)
	n.FillBytes(out)
	return out
}

// generateDpopKey creates a fresh P-256 device key; returns the private JWK map
// (for storage) and the Go key (for immediate signing). Mirrors generateDpopKey.
func generateDpopKey() (map[string]any, *ecdsa.PrivateKey, error) {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	jwk := map[string]any{
		"kty": "EC", "crv": "P-256",
		"x": b64url(fill32(k.X)),
		"y": b64url(fill32(k.Y)),
		"d": b64url(fill32(k.D)),
	}
	return jwk, k, nil
}

// dpopProof builds and signs an ES256 DPoP proof. Mirrors signDpopProof. The
// jwk map carries only public members in the header (d dropped), per RFC 9449.
func dpopProof(jwk map[string]any, tokenURL, jti string, iat int64, nonce string) (string, error) {
	header, _ := json.Marshal(map[string]any{
		"typ": "dpop+jwt", "alg": "ES256",
		"jwk": map[string]string{"kty": "EC", "crv": "P-256", "x": asStr(jwk["x"]), "y": asStr(jwk["y"])},
	})
	u, err := url.Parse(tokenURL)
	if err != nil {
		return "", err
	}
	claims := map[string]any{"jti": jti, "htm": "POST", "htu": u.Scheme + "://" + u.Host + u.Path, "iat": iat}
	if nonce != "" {
		claims["nonce"] = nonce
	}
	cd, _ := json.Marshal(claims)
	signingInput := b64url(header) + "." + b64url(cd)
	priv := keyFromJWK(jwk)
	if priv == nil {
		return "", errors.New("dpop: invalid private key")
	}
	h := sha256.Sum256([]byte(signingInput))
	r, s, err := ecdsa.Sign(rand.Reader, priv, h[:])
	if err != nil {
		return "", err
	}
	sig := b64url(append(fill32(r), fill32(s)...))
	return signingInput + "." + sig, nil
}

func keyFromJWK(jwk map[string]any) *ecdsa.PrivateKey {
	dx := decodeB64(asStr(jwk["x"]))
	dy := decodeB64(asStr(jwk["y"]))
	dd := decodeB64(asStr(jwk["d"]))
	if dx == nil || dy == nil || dd == nil {
		return nil
	}
	return &ecdsa.PrivateKey{
		PublicKey: ecdsa.PublicKey{Curve: elliptic.P256(), X: new(big.Int).SetBytes(dx), Y: new(big.Int).SetBytes(dy)},
		D:         new(big.Int).SetBytes(dd),
	}
}

func decodeB64(s string) []byte {
	if s == "" {
		return nil
	}
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return nil
	}
	return b
}
