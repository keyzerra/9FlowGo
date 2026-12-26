package upstream

import (
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// windsurfGolden is produced by testdata/gen_windsurf.mjs, which runs the
// original open-sse/executors/windsurf.js.
type windsurfGolden struct {
	Models   map[string]string `json:"models"`
	Requests []struct {
		APIKey   string `json:"apiKey"`
		Model    string `json:"model"`
		Messages []struct {
			Role       string `json:"role"`
			Content    string `json:"content"`
			ToolCallID string `json:"toolCallId"`
		} `json:"messages"`
		Session string `json:"session"`
		Cascade string `json:"cascade"`
		Payload string `json:"payload"`
		Framed  string `json:"framed"`
	} `json:"requests"`
	Chunks []struct {
		Name    string `json:"name"`
		Payload string `json:"payload"`
		Decoded struct {
			Kind             string `json:"kind"`
			Text             string `json:"text"`
			PromptTokens     int64  `json:"promptTokens"`
			CompletionTokens int64  `json:"completionTokens"`
			Message          string `json:"message"`
		} `json:"decoded"`
	} `json:"chunks"`
	Streams []struct {
		Name  string   `json:"name"`
		Parts []string `json:"parts"`
		SSE   string   `json:"sse"`
	} `json:"streams"`
}

func loadWindsurfGolden(t *testing.T) windsurfGolden {
	t.Helper()
	b, err := os.ReadFile("testdata/windsurf.json")
	if err != nil {
		t.Fatal(err)
	}
	var g windsurfGolden
	if err := json.Unmarshal(b, &g); err != nil {
		t.Fatal(err)
	}
	return g
}

func mustHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestWindsurfModelAlias(t *testing.T) {
	g := loadWindsurfGolden(t)
	if len(g.Models) == 0 {
		t.Fatal("golden holds no models")
	}
	for id, want := range g.Models {
		if got := ResolveWindsurfModelID(id); got != want {
			t.Errorf("ResolveWindsurfModelID(%q) = %q want %q", id, got, want)
		}
	}
}

// The protobuf request must be byte-identical: upstream parses it.
func TestWindsurfRequestEncoding(t *testing.T) {
	g := loadWindsurfGolden(t)
	if len(g.Requests) == 0 {
		t.Fatal("golden holds no requests")
	}
	for i, c := range g.Requests {
		msgs := make([]WindsurfMessage, 0, len(c.Messages))
		for _, m := range c.Messages {
			msgs = append(msgs, WindsurfMessage{Role: m.Role, Content: m.Content, ToolCallID: m.ToolCallID})
		}
		got := BuildWindsurfChatRequest(c.APIKey, c.Model, c.Session, c.Cascade, msgs)
		if h := hex.EncodeToString(got); h != c.Payload {
			t.Errorf("request %d payload:\n got %s\nwant %s", i, h, c.Payload)
		}
		if h := hex.EncodeToString(GRPCWebFrame(got)); h != c.Framed {
			t.Errorf("request %d frame:\n got %s\nwant %s", i, h, c.Framed)
		}
	}
}

func TestWindsurfChunkDecoding(t *testing.T) {
	g := loadWindsurfGolden(t)
	if len(g.Chunks) == 0 {
		t.Fatal("golden holds no chunks")
	}
	for _, c := range g.Chunks {
		got := DecodeWindsurfChunk(mustHex(t, c.Payload))
		w := c.Decoded
		if got.Kind != w.Kind || got.Text != w.Text || got.Message != w.Message ||
			got.Prompt != w.PromptTokens || got.Completion != w.CompletionTokens {
			t.Errorf("%s: got %+v want %+v", c.Name, got, w)
		}
	}
}

// The SSE bytes must match the original's, field order included.
func TestWindsurfSSE(t *testing.T) {
	g := loadWindsurfGolden(t)
	if len(g.Streams) == 0 {
		t.Fatal("golden holds no streams")
	}
	for _, s := range g.Streams {
		pr, pw := io.Pipe()
		go func() {
			for _, part := range s.Parts {
				pw.Write(mustHex(t, part))
			}
			pw.Close()
		}()
		out, err := io.ReadAll(windsurfSSE(pr, "swe-1.6", time.UnixMilli(0)))
		if err != nil {
			t.Fatalf("%s: %v", s.Name, err)
		}
		if got := string(out); got != s.SSE {
			t.Errorf("%s:\n got %q\nwant %q", s.Name, got, s.SSE)
		}
	}
}

// End to end through the executor: the gRPC-web request reaches upstream with
// the official client headers, and the answer comes back as OpenAI SSE.
func TestWindsurfExecutor(t *testing.T) {
	enc := func(parts ...[]byte) []byte {
		var out []byte
		for _, p := range parts {
			out = append(out, GRPCWebFrame(p)...)
		}
		return out
	}
	content := pbField(1, pbString(1, "hello"))
	done := pbField(3, pbField(1, append(append([]byte{}, 0x08, 0x03), 0x10, 0x02)))

	var gotHeader http.Header
	var gotBody []byte
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHeader = r.Header.Clone()
		gotBody, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/grpc-web+proto")
		w.Write(enc(content, done))
	}))
	defer up.Close()

	e := NewHTTPExecutorWithClient(up.Client())
	// The URL is a constant in the original, so the test server stands in for it
	// by way of a rewriting transport.
	e.Client = &http.Client{Transport: rewriteHost{up.URL, up.Client().Transport}}

	body, _ := json.Marshal(map[string]any{"model": "swe-1.6", "messages": []any{
		map[string]any{"role": "user", "content": []any{map[string]any{"type": "text", "text": "hi"}}},
	}})
	resp, err := e.Execute(t.Context(), port.UpstreamCall{
		Provider: catalog.Provider{ID: "windsurf", Executor: catalog.ExecutorWindsurf, Format: shared.FormatOpenAI},
		Model:    "swe-1.6", Secret: "sk-ws-test", Bearer: true, Body: body, Stream: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Status != 200 || resp.ContentType != "text/event-stream" {
		t.Fatalf("status %d %s", resp.Status, resp.ContentType)
	}
	out, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(out), `"content":"hello"`) ||
		!strings.Contains(string(out), `"finish_reason":"stop"`) ||
		!strings.Contains(string(out), `"total_tokens":5`) ||
		!strings.HasSuffix(string(out), "data: [DONE]\n\n") {
		t.Fatalf("sse: %s", out)
	}
	if gotHeader.Get("Content-Type") != "application/grpc-web+proto" ||
		gotHeader.Get("Accept") != "application/grpc-web+proto" ||
		gotHeader.Get("X-Grpc-Web") != "1" ||
		gotHeader.Get("Authorization") != "Bearer sk-ws-test" ||
		gotHeader.Get("User-Agent") != "windsurf/3.14.0" {
		t.Fatalf("headers: %v", gotHeader)
	}
	// The body is one gRPC-web frame holding the protobuf request, and the
	// api key is repeated in Metadata.api_key.
	if len(gotBody) < 5 || gotBody[0] != 0 {
		t.Fatalf("body frame: %x", gotBody)
	}
	if !strings.Contains(string(gotBody), "sk-ws-test") || !strings.Contains(string(gotBody), "swe-1-6") {
		t.Fatalf("body: %x", gotBody)
	}
}

// rewriteHost sends every request to base instead of its own host.
type rewriteHost struct {
	base string
	next http.RoundTripper
}

func (r rewriteHost) RoundTrip(req *http.Request) (*http.Response, error) {
	u := *req.URL
	base := strings.TrimPrefix(r.base, "http://")
	u.Scheme, u.Host = "http", base
	clone := req.Clone(req.Context())
	clone.URL = &u
	clone.Host = ""
	return r.next.RoundTrip(clone)
}
