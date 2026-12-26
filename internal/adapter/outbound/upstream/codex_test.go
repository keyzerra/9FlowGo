package upstream

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/catalog"
	"github.com/keyzerra/9FlowGo/internal/application/port"
	domaincat "github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/connection"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

func codexTestProvider(t *testing.T) domaincat.Provider {
	t.Helper()
	ps, err := catalog.Builtin()
	if err != nil {
		t.Fatal(err)
	}
	p, ok := ps.Lookup("cx")
	if !ok {
		t.Fatal("codex provider missing")
	}
	return p
}

// The wanted bodies were produced by 9router's CodexExecutor.transformRequest.
func TestCodexTransformMatchesSource(t *testing.T) {
	b, err := os.ReadFile("testdata/codex_transform.json")
	if err != nil {
		t.Fatal(err)
	}
	def, _ := json.Marshal(CodexDefaultInstructions)
	b = []byte(strings.ReplaceAll(string(b), `"<<DEFAULT>>"`, string(def)))
	var cases []struct {
		Model   string
		Body    map[string]any
		Headers map[string]string
		Want    map[string]any
	}
	if err := json.Unmarshal(b, &cases); err != nil {
		t.Fatal(err)
	}
	p := codexTestProvider(t)
	for i, c := range cases {
		call := port.UpstreamCall{Provider: p, Model: c.Model, ConnectionID: "conn-1", ClientBody: c.Body,
			SourceFormat: shared.FormatOpenAIResponses, ClientHeaders: c.Headers,
			Options: map[string]string{connection.OAuthPSDOptionsKey: `{"workspaceId":"ws-1"}`}}
		r := transformCodexRequest(call, deepCopyV(c.Body).(map[string]any), codexScope(call))
		raw, _ := json.Marshal(r.body)
		var got map[string]any
		_ = json.Unmarshal(raw, &got)
		if !reflect.DeepEqual(got, c.Want) {
			want, _ := json.Marshal(c.Want)
			t.Errorf("case %d (%s)\n got %.900s\nwant %.900s", i, c.Model, raw, want)
		}
	}
}

func codexRun(t *testing.T, body string, accounts int, h http.HandlerFunc) *port.UpstreamResponse {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	p := codexTestProvider(t)
	p.BaseURL = srv.URL
	resp, err := NewHTTPExecutor(5*time.Second).Execute(context.Background(), port.UpstreamCall{Provider: p, Model: "gpt-6.2-sol", Secret: "tok", Stream: true,
		ConnectionID: "c-codex", AvailableAccounts: accounts, SourceFormat: shared.FormatOpenAIResponses, Body: []byte(body),
		Options: map[string]string{connection.OAuthPSDOptionsKey: `{"workspaceId":"ws-9"}`}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func TestCodexHeadersAndStream(t *testing.T) {
	const sse = "event: response.created\ndata: {\"type\":\"response.created\"}\n\nevent: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"hi\"}\n\n"
	resp := codexRun(t, `{"model":"gpt-6.2-sol","input":"x"}`, 2, func(w http.ResponseWriter, r *http.Request) {
		for k, want := range map[string]string{"Authorization": "Bearer tok", "Originator": "codex_cli_rs", "Version": "0.177.1",
			"Chatgpt-Account-Id": "ws-9", "X-Openai-Internal-Codex-Responses-Lite": "true", "Accept": "text/event-stream"} {
			if got := r.Header.Get(k); got != want {
				t.Errorf("%s = %q, want %q", k, got, want)
			}
		}
		if r.Header.Get("session_id") == "" {
			t.Error("session_id missing")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, sse)
	})
	b, _ := io.ReadAll(resp.Body)
	if resp.Status != 200 || string(b) != sse {
		t.Fatalf("status %d body %q", resp.Status, b)
	}
}

func TestCodexOverloadFailsOver(t *testing.T) {
	calls := 0
	resp := codexRun(t, `{"model":"gpt-6.2-sol","input":"x"}`, 2, func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "event: response.failed\ndata: {\"type\":\"response.failed\",\"response\":{\"error\":{\"code\":\"server_is_overloaded\",\"message\":\"busy\"}}}\n\n")
	})
	b, _ := io.ReadAll(resp.Body)
	if resp.Status != 503 || calls != 1 || !strings.Contains(string(b), `"busy"`) {
		t.Fatalf("status %d calls %d body %s", resp.Status, calls, b)
	}
}

func TestCodexInvalidReasoningRecoversOnce(t *testing.T) {
	// A Fernet-shaped value: 57 bytes of overhead plus one 16-byte block.
	enc := codexPrefix + strings.Repeat("A", 98-len(codexPrefix))
	if !nativeEnvelope(enc) {
		t.Fatal("test value is not a native envelope")
	}
	calls := 0
	body := `{"model":"gpt-6.2-sol","input":[{"type":"reasoning","encrypted_content":"` + enc + `","summary":[]},{"role":"user","content":"x"}]}`
	resp := codexRun(t, body, 1, func(w http.ResponseWriter, r *http.Request) {
		calls++
		b, _ := io.ReadAll(r.Body)
		if had := strings.Contains(string(b), enc); had != (calls == 1) {
			t.Errorf("call %d carries reasoning = %v", calls, had)
		}
		if calls == 1 {
			w.WriteHeader(400)
			io.WriteString(w, `{"error":{"code":"invalid_encrypted_content","message":"nope"}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: {\"type\":\"response.output_text.delta\"}\n\n")
	})
	if resp.Status != 200 || calls != 2 {
		t.Fatalf("status %d calls %d", resp.Status, calls)
	}
}

func TestCodexUsageLimitReset(t *testing.T) {
	resp := codexRun(t, `{"model":"gpt-6.2-sol","input":"x"}`, 1, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(429)
		io.WriteString(w, `{"error":{"type":"usage_limit_reached","resets_in_seconds":600}}`)
	})
	if d := time.Until(resp.ResetsAt); resp.Status != 429 || d < 9*time.Minute || d > 11*time.Minute {
		t.Fatalf("status %d resets in %v", resp.Status, d)
	}
}
