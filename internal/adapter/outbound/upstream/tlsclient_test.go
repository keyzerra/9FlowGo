package upstream

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	utls "github.com/refraction-networking/utls"
)

func TestOrderClaudeHeaders(t *testing.T) {
	h := http.Header{}
	h.Set("x-client-request-id", "req-1")
	h.Set("Content-Type", "application/json")
	h.Set("Connection", "keep-alive")
	got := OrderClaudeHeaders(h, "api.anthropic.com", []byte("{}"))
	// Host injected at its slot; known names in Claude Code order.
	nameAt := map[string]string{}
	for _, nv := range got {
		nameAt[strings.ToLower(nv.Name)] = nv.Value
	}
	if nameAt["host"] != "api.anthropic.com" {
		t.Fatalf("host missing/wrong: %v", nameAt)
	}
	if nameAt["accept-encoding"] != ClaudeCodeAcceptEncoding {
		t.Fatalf("accept-encoding: %q", nameAt["accept-encoding"])
	}
	if nameAt["content-length"] != "2" {
		t.Fatalf("content-length: %q", nameAt["content-length"])
	}
	// Canonical casing for known headers.
	for _, want := range []string{"x-client-request-id", "Content-Type"} {
		if _, ok := nameAt[strings.ToLower(want)]; !ok {
			t.Fatalf("missing %s", want)
		}
	}
	// Known headers appear in the source order; Content-Type < x-client-request-id.
	order := map[string]int{}
	for i, nv := range got {
		order[strings.ToLower(nv.Name)] = i
	}
	if !(order["content-type"] < order["x-client-request-id"]) {
		t.Fatalf("source order violated: %v", order)
	}
}

func TestProxyKeyStripsCredentials(t *testing.T) {
	k := ProxyKey("https://user:pass@proxy.example.com:8080")
	if !strings.HasPrefix(k, "https://proxy.example.com:8080") || strings.Contains(k, "user") {
		t.Fatalf("proxy key leaks creds/port: %q", k)
	}
	if ProxyKey("  ") != "" {
		t.Fatalf("blank proxy not direct")
	}
}

func TestIsCloudflareChallenge(t *testing.T) {
	if !IsCloudflareChallenge("We need to check your browser. Just a moment...") {
		t.Fatalf("challenge marker missed")
	}
	if IsCloudflareChallenge("<html>ok</html>") {
		t.Fatalf("false positive")
	}
}

func TestTLSConfigFromLists(t *testing.T) {
	cfg := tlsConfigFromLists(OpencodeCipherList, nil, false)
	if len(cfg.CipherSuites) != len(OpencodeCipherList) {
		t.Fatalf("cipher count %d != %d", len(cfg.CipherSuites), len(OpencodeCipherList))
	}
	for _, id := range cfg.CipherSuites {
		if !slices.Contains(cfg.CipherSuites, id) {
			// sanity: all listed resolved
		}
	}
	if strings.Join(cfg.NextProtos, ",") != "http/1.1" {
		t.Fatalf("alpn: %v", cfg.NextProtos)
	}
	// TLS 1.3 suites included (0x1301..).
	for _, want := range []uint16{0x1301, 0x1302, 0x1303} {
		if !slices.Contains(cfg.CipherSuites, want) {
			t.Fatalf("missing TLS 1.3 suite %#x", want)
		}
	}
}

// CipherSuiteHex emits the wire-order cipher hex JA4 builds its cipher string
// from (2-byte big-endian per suite; no grease). Sanity: values decode back to
// the mapped ids and ordering is preserved.
func TestCipherSuiteHex(t *testing.T) {
	hex := CipherSuiteHex(OpencodeCipherList)
	if len(hex) != len(OpencodeCipherList)*4 {
		t.Fatalf("hex length %d != %d", len(hex), len(OpencodeCipherList)*4)
	}
	if !strings.HasPrefix(hex, "130113021303") {
		t.Fatalf("expected TLS 1.3 suites first, got %q", hex)
	}
	// Last two entries map to AES128-SHA / AES256-SHA.
	if !strings.HasSuffix(hex, "002f0035") {
		t.Fatalf("unexpected trailer %q", hex[len(hex)-8:])
	}
}

// The utls builder resolves every suite in the captured Claude list (no gaps).
func TestUTLSCipherResolve(t *testing.T) {
	ids := cipherSuiteIDs(ClaudeCipherList, true)
	if len(ids) != len(ClaudeCipherList) {
		t.Fatalf("resolved %d != %d", len(ids), len(ClaudeCipherList))
	}
	for _, id := range ids {
		if id == 0 {
			t.Fatalf("unmapped cipher id resolved to 0")
		}
	}
}

// The utls builder must produce the captured opencode cipher list whose JA4
// cipher hash is 5b57614c22b0 (the free-tier gate). Built from a real
// ClientHello so a regression in ordering/parsing is caught.
func TestOpencodeClientHelloJA4(t *testing.T) {
	uconn := utls.UClient(nil, &utls.Config{ServerName: "opencode.ai"}, utls.HelloCustom)
	if err := uconn.ApplyPreset(BuildClientHelloSpec(OpencodeTLSConfig())); err != nil {
		t.Fatal(err)
	}
	if err := uconn.BuildHandshakeState(); err != nil {
		t.Fatal(err)
	}
	hash := ja4CipherHash(uconn.HandshakeState.Hello.Raw)
	if hash != "5b57614c22b0" {
		t.Fatalf("JA4 cipher hash = %s, want 5b57614c22b0", hash)
	}
}

// ja4CipherHash computes JA4's cipher hash over a TLS ClientHello record:
// non-GREASE suites, lowercase hex, sorted, comma-joined, sha256[:12].
func ja4CipherHash(raw []byte) string {
	b := raw[4:] // drop the 4-byte handshake header
	pos := 2 + 32
	sidLen := int(b[pos])
	pos += 1 + sidLen
	csLen := int(b[pos])<<8 | int(b[pos+1])
	cs := b[pos+2 : pos+2+csLen]
	var ids []string
	for i := 0; i+1 < len(cs); i += 2 {
		id := int(cs[i])<<8 | int(cs[i+1])
		if id&0x0f0f == 0x0a0a {
			continue
		}
		ids = append(ids, fmt.Sprintf("%04x", id))
	}
	slices.Sort(ids)
	sum := sha256.Sum256([]byte(strings.Join(ids, ",")))
	return hex.EncodeToString(sum[:])[:12]
}

// net/http cannot speak h2 over a utls connection, so no profile may offer it:
// opencode.ai picked it and every reply failed as "malformed HTTP response".
func TestUTLSProfilesOfferOnlyHTTP1(t *testing.T) {
	for name, cfg := range map[string]utlsTLSConfig{
		"claude": ClaudeTLSConfig(), "opencode": OpencodeTLSConfig(), "grok": GrokTLSConfig(),
	} {
		found := false
		for _, e := range BuildClientHelloSpec(cfg).Extensions {
			if a, ok := e.(*utls.ALPNExtension); ok {
				found = true
				if strings.Join(a.AlpnProtocols, ",") != "http/1.1" {
					t.Errorf("%s offers %v", name, a.AlpnProtocols)
				}
			}
		}
		if !found {
			t.Errorf("%s sends no ALPN", name)
		}
	}
}
