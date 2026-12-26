package upstream

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

type refuseNetwork struct{ t *testing.T }

func (r refuseNetwork) RoundTrip(req *http.Request) (*http.Response, error) {
	r.t.Errorf("a preview sent %s", req.URL)
	return nil, io.EOF
}

// The preview shows what the provider's own executor would send, and sends nothing.
func TestPreviewUsesTheExecutor(t *testing.T) {
	e := NewHTTPExecutorWithClient(&http.Client{Transport: refuseNetwork{t}})
	const secret = "token-1234567890-abcdefgh-9999"
	start := time.Now()
	resp, err := e.Execute(context.Background(), port.UpstreamCall{
		Provider: catalog.Provider{ID: "gemini-cli", Executor: catalog.ExecutorGeminiCLI, Format: shared.FormatGemini, BaseURL: "https://cloudcode.test/v1internal"},
		Model:    "gemini-3", Secret: secret, Bearer: true, Stream: true, Action: port.ActionDryRun,
		Options: map[string]string{"projectId": "proj-1"},
		Body:    []byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	var got struct {
		URL     string
		Headers map[string]string
		Body    map[string]any
	}
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatalf("%s: %v", b, err)
	}
	if !strings.HasSuffix(got.URL, ":streamGenerateContent?alt=sse") || got.Body["request"] == nil {
		t.Fatalf("not the wrapped request: %s", b)
	}
	if h := got.Headers["Authorization"]; h != "Bearer token-...9999" || strings.Contains(string(b), secret) {
		t.Fatalf("credential not masked: %s", b)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("the preview retried")
	}
}
