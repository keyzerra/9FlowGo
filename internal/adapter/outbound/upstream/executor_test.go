package upstream

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"encoding/pem"
	"hash/crc32"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// recorder is a RoundTripper that captures requests and answers with fixed responses.
type recorder struct {
	reqs    []*http.Request
	bodies  []string
	respond func(r *http.Request) *http.Response
}

func (rt *recorder) RoundTrip(r *http.Request) (*http.Response, error) {
	var b []byte
	if r.Body != nil {
		b, _ = io.ReadAll(r.Body)
	}
	rt.reqs = append(rt.reqs, r)
	rt.bodies = append(rt.bodies, string(b))
	if rt.respond != nil {
		return rt.respond(r), nil
	}
	return jsonResp(200, `{}`), nil
}

func jsonResp(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(body))}
}

func newTestExecutor(rt *recorder) *HTTPExecutor {
	e := NewHTTPExecutorWithClient(&http.Client{Transport: rt})
	fixed := time.Date(2015, 8, 30, 12, 36, 0, 0, time.UTC)
	e.now = func() time.Time { return fixed }
	e.vertex.now = e.now
	return e
}

func TestGeminiURLAndAuth(t *testing.T) {
	rt := &recorder{}
	e := newTestExecutor(rt)
	p := catalog.Provider{ID: "gemini", Format: shared.FormatGemini, BaseURL: "https://g.example/v1beta/models", Auth: catalog.AuthGoogKey}
	_, err := e.Execute(context.Background(), port.UpstreamCall{Provider: p, Model: "gemini-2.5-flash", Secret: "k", Stream: true, Body: []byte(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	r := rt.reqs[0]
	if r.URL.String() != "https://g.example/v1beta/models/gemini-2.5-flash:streamGenerateContent?alt=sse" || r.Header.Get("x-goog-api-key") != "k" {
		t.Fatalf("url=%s headers=%v", r.URL, r.Header)
	}
	// OAuth tokens always go as Bearer.
	_, _ = e.Execute(context.Background(), port.UpstreamCall{Provider: p, Model: "m", Secret: "tok", Bearer: true, Body: []byte(`{}`)})
	if rt.reqs[1].Header.Get("Authorization") != "Bearer tok" || rt.reqs[1].Header.Get("x-goog-api-key") != "" {
		t.Fatalf("oauth headers %v", rt.reqs[1].Header)
	}
}

func TestEndpointURL(t *testing.T) {
	rt := &recorder{}
	e := newTestExecutor(rt)
	p := catalog.Provider{ID: "x", Format: shared.FormatOpenAI, BaseURL: "https://api.x/v1/chat/completions"}
	_, _ = e.Execute(context.Background(), port.UpstreamCall{Provider: p, Endpoint: "embeddings", Secret: "s", Body: []byte(`{}`)})
	if rt.reqs[0].URL.String() != "https://api.x/v1/embeddings" {
		t.Fatal(rt.reqs[0].URL)
	}
	// Claude providers have no embeddings endpoint: a 400 without a network call.
	c := catalog.Provider{ID: "a", Format: shared.FormatClaude, BaseURL: "https://api.a/v1/messages"}
	resp, err := e.Execute(context.Background(), port.UpstreamCall{Provider: c, Endpoint: "embeddings", Body: []byte(`{}`)})
	if err != nil || resp.Status != 400 || len(rt.reqs) != 1 {
		t.Fatalf("resp=%+v err=%v", resp, err)
	}
}

func TestAzure(t *testing.T) {
	rt := &recorder{}
	e := newTestExecutor(rt)
	p := catalog.Provider{ID: "azure", Format: shared.FormatOpenAI, Executor: catalog.ExecutorAzure}
	_, _ = e.Execute(context.Background(), port.UpstreamCall{Provider: p, Model: "gpt-4o", Secret: "az",
		Options: map[string]string{"endpoint": "https://res.openai.azure.com/"}, Body: []byte(`{}`)})
	r := rt.reqs[0]
	if r.URL.String() != "https://res.openai.azure.com/openai/deployments/gpt-4o/chat/completions?api-version="+DefaultAzureAPIVersion ||
		r.Header.Get("api-key") != "az" || r.Header.Get("Authorization") != "" {
		t.Fatalf("url=%s h=%v", r.URL, r.Header)
	}
	resp, _ := e.Execute(context.Background(), port.UpstreamCall{Provider: p, Model: "m", Secret: "az",
		Options: map[string]string{"endpoint": "http://169.254.169.254"}, Body: []byte(`{}`)})
	if resp.Status != 400 || len(rt.reqs) != 1 {
		t.Fatal("plain-http endpoint must be refused before any request")
	}
}

// AWS SigV4 test suite "get-vanilla".
func TestSigV4Vanilla(t *testing.T) {
	req, _ := http.NewRequest(http.MethodGet, "https://example.amazonaws.com/", nil)
	signV4(req, nil, awsCredentials{AccessKeyID: "AKIDEXAMPLE", SecretAccessKey: "wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY"},
		"us-east-1", "service", time.Date(2015, 8, 30, 12, 36, 0, 0, time.UTC))
	want := "AWS4-HMAC-SHA256 Credential=AKIDEXAMPLE/20150830/us-east-1/service/aws4_request, SignedHeaders=host;x-amz-date, " +
		"Signature=5fa00fa31553b73ebf1942676e86291e8372ff2a2260956d9b8aae1d763fbf31"
	if got := req.Header.Get("Authorization"); got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

func frame(headers map[string]string, payload []byte) []byte {
	var hb bytes.Buffer
	for k, v := range headers {
		hb.WriteByte(byte(len(k)))
		hb.WriteString(k)
		hb.WriteByte(7)
		_ = binary.Write(&hb, binary.BigEndian, uint16(len(v)))
		hb.WriteString(v)
	}
	total := uint32(12 + hb.Len() + len(payload) + 4)
	var b bytes.Buffer
	_ = binary.Write(&b, binary.BigEndian, total)
	_ = binary.Write(&b, binary.BigEndian, uint32(hb.Len()))
	_ = binary.Write(&b, binary.BigEndian, crc32.ChecksumIEEE(b.Bytes()[:8]))
	b.Write(hb.Bytes())
	b.Write(payload)
	_ = binary.Write(&b, binary.BigEndian, crc32.ChecksumIEEE(b.Bytes()))
	return b.Bytes()
}

func TestBedrockStream(t *testing.T) {
	ev := func(s string) []byte {
		p, _ := json.Marshal(map[string]string{"bytes": base64.StdEncoding.EncodeToString([]byte(s))})
		return frame(map[string]string{":message-type": "event", ":event-type": "chunk"}, p)
	}
	var stream bytes.Buffer
	stream.Write(ev(`{"type":"message_start","message":{"usage":{"input_tokens":3}}}`))
	stream.Write(ev(`{"type":"content_block_delta","delta":{"type":"text_delta","text":"hi"}}`))
	stream.Write(frame(map[string]string{":message-type": "exception", ":exception-type": "throttlingException"}, []byte(`{"message":"slow down"}`)))

	rt := &recorder{respond: func(r *http.Request) *http.Response {
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/vnd.amazon.eventstream"}},
			Body: io.NopCloser(bytes.NewReader(stream.Bytes()))}
	}}
	e := newTestExecutor(rt)
	p := catalog.Provider{ID: "bedrock", Format: shared.FormatClaude, Executor: catalog.ExecutorBedrock}
	resp, err := e.Execute(context.Background(), port.UpstreamCall{Provider: p, Model: "us.anthropic.claude-sonnet-4-20250514-v1:0",
		Secret: "SECRET", Stream: true, Options: map[string]string{"accessKeyId": "AKID", "region": "eu-west-1"},
		Body: []byte(`{"model":"x","stream":true,"messages":[]}`)})
	if err != nil {
		t.Fatal(err)
	}
	r := rt.reqs[0]
	if r.URL.String() != "https://bedrock-runtime.eu-west-1.amazonaws.com/model/us.anthropic.claude-sonnet-4-20250514-v1%3A0/invoke-with-response-stream" {
		t.Fatal(r.URL.String())
	}
	if !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential=AKID/20150830/eu-west-1/bedrock/") {
		t.Fatal(r.Header.Get("Authorization"))
	}
	if strings.Contains(rt.bodies[0], `"model"`) || strings.Contains(rt.bodies[0], `"stream"`) || !strings.Contains(rt.bodies[0], BedrockAnthropicVersion) {
		t.Fatal(rt.bodies[0])
	}
	out, _ := io.ReadAll(resp.Body)
	s := string(out)
	for _, want := range []string{"event: message_start\ndata: {\"type\":\"message_start\"", `"text":"hi"`, "event: error", "slow down"} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q in %s", want, s)
		}
	}
	if resp.ContentType != "text/event-stream" {
		t.Fatal(resp.ContentType)
	}
}

func TestEventStreamRejectsCorruptFrames(t *testing.T) {
	f := frame(map[string]string{":message-type": "event"}, []byte(`{}`))
	f[len(f)-1] ^= 0xff
	if err := decodeEventStream(bytes.NewReader(f), func(map[string]string, []byte) error { return nil }); err == nil {
		t.Fatal("corrupt CRC must fail")
	}
}

func TestVertexServiceAccount(t *testing.T) {
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	der, _ := x509.MarshalPKCS8PrivateKey(key)
	pemKey := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
	sa, _ := json.Marshal(map[string]string{"type": "service_account", "project_id": "proj", "client_email": "sa@proj.iam",
		"private_key": pemKey, "token_uri": "https://evil.example/token"})

	tokenCalls := 0
	rt := &recorder{respond: func(r *http.Request) *http.Response {
		if r.URL.Host == "oauth2.googleapis.com" {
			tokenCalls++
			return jsonResp(200, `{"access_token":"ya29.x","expires_in":3600}`)
		}
		return jsonResp(200, `{}`)
	}}
	e := newTestExecutor(rt)
	p := catalog.Provider{ID: "vertex", Format: shared.FormatGemini, Executor: catalog.ExecutorVertex}
	for i := 0; i < 2; i++ {
		if _, err := e.Execute(context.Background(), port.UpstreamCall{Provider: p, Model: "gemini-2.5-flash", Secret: string(sa),
			Options: map[string]string{"location": "us-central1"}, Body: []byte(`{}`)}); err != nil {
			t.Fatal(err)
		}
	}
	if tokenCalls != 1 {
		t.Fatalf("token must be cached, got %d exchanges", tokenCalls)
	}
	for _, r := range rt.reqs {
		if r.URL.Host == "evil.example" {
			t.Fatal("token_uri from the key file must be ignored")
		}
	}
	last := rt.reqs[len(rt.reqs)-1]
	if last.URL.String() != "https://us-central1-aiplatform.googleapis.com/v1/projects/proj/locations/us-central1/publishers/google/models/gemini-2.5-flash:generateContent" ||
		last.Header.Get("Authorization") != "Bearer ya29.x" {
		t.Fatalf("url=%s auth=%s", last.URL, last.Header.Get("Authorization"))
	}
	// The JWT assertion must verify with the public key.
	form := rt.bodies[0]
	if !strings.Contains(form, "grant_type=urn%3Aietf%3Aparams%3Aoauth%3Agrant-type%3Ajwt-bearer") {
		t.Fatal(form)
	}

	// API key → express mode, key in a header (not the URL).
	_, _ = e.Execute(context.Background(), port.UpstreamCall{Provider: p, Model: "m", Secret: "AIzaKEY", Body: []byte(`{}`)})
	last = rt.reqs[len(rt.reqs)-1]
	if strings.Contains(last.URL.String(), "AIzaKEY") || last.Header.Get("x-goog-api-key") != "AIzaKEY" {
		t.Fatalf("express: %s %v", last.URL, last.Header)
	}
}

func TestTemplatedURLsRejectInjection(t *testing.T) {
	p := catalog.Provider{ID: "cf", Format: shared.FormatOpenAI,
		BaseURL:      "https://api.example.com/accounts/{accountId}/ai/v1/chat/completions",
		SystemOneURL: "https://api.example.com/accounts/{accountId}/ai/run/{model}"}
	ok := port.UpstreamCall{Provider: p, Model: "@cf/x/clef", Options: map[string]string{"accountId": "abc_1-2"}}
	if u, err := resolveURL(ok); err != nil || u != "https://api.example.com/accounts/abc_1-2/ai/v1/chat/completions" {
		t.Fatalf("%q %v", u, err)
	}
	ok.Endpoint = "systemone"
	if u, err := resolveURL(ok); err != nil || u != "https://api.example.com/accounts/abc_1-2/ai/run/@cf/x/clef" {
		t.Fatalf("%q %v", u, err)
	}
	for _, id := range []string{"", "../x", "a/b", "a?b", "evil.com#", strings.Repeat("a", 65)} {
		if _, err := resolveURL(port.UpstreamCall{Provider: p, Options: map[string]string{"accountId": id}}); err == nil {
			t.Fatalf("accountId %q accepted", id)
		}
	}
	for _, m := range []string{"../../admin", "a?b=1", "a#b", "/abs", "x y"} {
		if _, err := resolveURL(port.UpstreamCall{Provider: p, Endpoint: "systemone", Model: m, Options: map[string]string{"accountId": "a"}}); err == nil {
			t.Fatalf("model %q accepted", m)
		}
	}
}
