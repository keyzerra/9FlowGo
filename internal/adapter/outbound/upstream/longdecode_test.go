package upstream

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

func longDecodeServer(t *testing.T, tokens *[]string) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		tok, _ := b["continuationToken"].(string)
		*tokens = append(*tokens, tok)
		stream := strings.Contains(r.URL.Path, "streamGenerateContent")
		var hop map[string]any
		switch tok {
		case "":
			hop = map[string]any{"candidates": []any{map[string]any{"content": map[string]any{"role": "model", "parts": []any{map[string]any{"text": "A"}}},
				"finishReason": "CONTINUATION", "continuationToken": "t1"}}, "usageMetadata": map[string]any{"candidatesTokenCount": 10.0, "modelVersion": "v"}}
		case "t1":
			hop = map[string]any{"candidates": []any{map[string]any{"content": map[string]any{"role": "model", "parts": []any{map[string]any{"text": "B"}}},
				"finishReason": "STOP"}}, "usageMetadata": map[string]any{"candidatesTokenCount": 5.0}}
		}
		j, _ := json.Marshal(hop)
		if stream {
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, "data: "+string(j)+"\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write(j)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestGeminiLongDecodeJSON(t *testing.T) {
	var tokens []string
	srv := longDecodeServer(t, &tokens)
	e := &HTTPExecutor{Client: srv.Client()}
	p := catalog.Provider{ID: "gemini", Format: shared.FormatGemini, BaseURL: srv.URL + "/v1beta/models", Auth: catalog.AuthGoogKey}
	resp, err := e.Execute(context.Background(), port.UpstreamCall{Provider: p, Model: "gemini-4-neon", Secret: "k",
		Body: []byte(`{"contents":[],"generationConfig":{"maxOutputTokens":200000}}`)})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	var out struct {
		Candidates []struct {
			Content      struct{ Parts []struct{ Text string } }
			FinishReason string
		}
		UsageMetadata map[string]any
	}
	_ = json.Unmarshal(b, &out)
	if len(tokens) != 2 || tokens[1] != "t1" || len(out.Candidates[0].Content.Parts) != 2 || out.Candidates[0].FinishReason != "STOP" ||
		out.UsageMetadata["candidatesTokenCount"] != 15.0 || out.UsageMetadata["modelVersion"] != "v" {
		t.Fatalf("tokens=%v out=%s", tokens, b)
	}
}

func TestGeminiLongDecodeStream(t *testing.T) {
	var tokens []string
	srv := longDecodeServer(t, &tokens)
	e := &HTTPExecutor{Client: srv.Client()}
	p := catalog.Provider{ID: "gemini", Format: shared.FormatGemini, BaseURL: srv.URL + "/v1beta/models", Auth: catalog.AuthGoogKey}
	resp, err := e.Execute(context.Background(), port.UpstreamCall{Provider: p, Model: "gemini-4-hydrogen-preview", Secret: "k", Stream: true,
		Body: []byte(`{"generationConfig":{"maxOutputTokens":100000}}`)})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	s := string(b)
	if len(tokens) != 2 || strings.Contains(s, "CONTINUATION") || strings.Contains(s, "continuationToken") ||
		!strings.Contains(s, `"candidatesTokenCount":15`) || !strings.Contains(s, `"STOP"`) {
		t.Fatalf("tokens=%v stream=%s", tokens, s)
	}
}

func TestGeminiLongDecodeOnlyAboveOneHop(t *testing.T) {
	var tokens []string
	srv := longDecodeServer(t, &tokens)
	e := &HTTPExecutor{Client: srv.Client()}
	p := catalog.Provider{ID: "gemini", Format: shared.FormatGemini, BaseURL: srv.URL + "/v1beta/models", Auth: catalog.AuthGoogKey}
	resp, _ := e.Execute(context.Background(), port.UpstreamCall{Provider: p, Model: "gemini-4-neon", Secret: "k",
		Body: []byte(`{"generationConfig":{"maxOutputTokens":65536}}`)})
	io.ReadAll(resp.Body)
	if len(tokens) != 1 {
		t.Fatalf("no continuation expected at or below one hop: %v", tokens)
	}
	if geminiLongDecodeHops("gemini", "gemini-4-carbon", []byte(`{"generationConfig":{"maxOutputTokens":40000}}`), false) == 0 {
		t.Fatal("carbon non-streaming hop is 32K")
	}
	if geminiLongDecodeHops("gemini", "gemini-2.5-pro", []byte(`{"generationConfig":{"maxOutputTokens":400000}}`), false) != 0 {
		t.Fatal("non long-decode model")
	}
	if n := geminiLongDecodeHops("gemini", "gemini-4-carbon", []byte(`{"generationConfig":{"maxOutputTokens":400000}}`), false); n != 32 {
		t.Fatalf("hops %d", n)
	}
}
