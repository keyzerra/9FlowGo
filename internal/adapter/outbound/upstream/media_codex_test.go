package upstream

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
)

func codexImageCall(model, body string, headers map[string]string) port.UpstreamCall {
	p := mediaProvider("codex", catalog.MediaImage, catalog.MediaConfig{BaseURL: "https://chatgpt.com/backend-api/codex/images/generations"})
	p.BaseURL = "https://chatgpt.com/backend-api/codex/responses"
	return port.UpstreamCall{Provider: p, Model: model, Secret: "token-123", Bearer: true, Media: catalog.MediaImage,
		Options: map[string]string{"chatgptAccountId": "acc"}, Body: []byte(body), ContentType: "application/json", Headers: headers}
}

const codexSSE = "event: response.created\ndata: {}\n\n" +
	"event: response.output_item.done\ndata: {\"item\":{\"type\":\"image_generation_call\",\"result\":\"QUJD\"}}\n\n" +
	"event: response.completed\ndata: {\"response\":{\"usage\":{\"input_tokens\":7,\"output_tokens\":8}}}\n\n"

func TestCodexImageRoutes(t *testing.T) {
	for _, c := range []struct {
		name, model, body, path, wantModel string
	}{
		{"plain", "gpt-image-2", `{"prompt":"cat"}`, "/images/generations", "gpt-image-2"},
		{"reference image", "gpt-image-2", `{"prompt":"cat","image":"QUJD"}`, "/images/edits", "gpt-image-2"},
		{"a size the API ignores", "gpt-image-2", `{"prompt":"cat","size":"1024x1536"}`, "/responses", "gpt-6-sol"},
		{"virtual model", "gpt-6-sol-image", `{"prompt":"cat"}`, "/responses", "gpt-6-sol"},
	} {
		rt := &recorder{respond: func(r *http.Request) *http.Response {
			if strings.HasSuffix(r.URL.Path, "/responses") {
				return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(codexSSE))}
			}
			return jsonResp(200, `{"created":5,"data":[{"b64_json":"QUJD"}]}`)
		}}
		st, v := runMedia(t, rt, codexImageCall(c.model, c.body, nil))
		var sent map[string]any
		_ = json.Unmarshal([]byte(rt.bodies[0]), &sent)
		if st != 200 || !strings.HasSuffix(rt.reqs[0].URL.Path, c.path) || sent["model"] != c.wantModel ||
			rt.reqs[0].Header.Get("chatgpt-account-id") != "acc" || str(obj(firstOf(arr(v["data"]))), "b64_json") != "QUJD" {
			t.Errorf("%s: %d %s sent %v got %v", c.name, st, rt.reqs[0].URL.Path, sent, v)
		}
	}
}

func TestCodexImageFallsBackToAnotherHostModel(t *testing.T) {
	n := 0
	rt := &recorder{respond: func(*http.Request) *http.Response {
		if n++; n == 1 {
			return jsonResp(400, `{"detail":"The 'gpt-6-sol' model is not supported when using Codex with a ChatGPT account."}`)
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(codexSSE))}
	}}
	st, _ := runMedia(t, rt, codexImageCall("gpt-image-2", `{"prompt":"cat","n":2}`, nil))
	if st != 200 || n != 2 || !strings.Contains(rt.bodies[1], codexImageFallbackModel) {
		t.Fatalf("status %d after %d calls: %v", st, n, rt.bodies)
	}
}

func TestCodexImageStream(t *testing.T) {
	rt := &recorder{respond: func(*http.Request) *http.Response {
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(codexSSE))}
	}}
	call := codexImageCall("gpt-image-2", `{"prompt":"cat","size":"1024x1536"}`, map[string]string{"x-image-stream": "1"})
	var usage map[string]any
	call.OnImage = func(u map[string]any) { usage = u }
	resp, err := NewHTTPExecutorWithClient(&http.Client{Transport: rt}).Execute(context.Background(), call)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	if resp.ContentType != "text/event-stream" || !strings.Contains(string(b), "event: progress") ||
		!strings.Contains(string(b), "event: done\ndata: {") || usage["output_tokens"] != 8.0 {
		t.Fatalf("%s %q usage %v", resp.ContentType, b, usage)
	}
}

func TestSystemOneURL(t *testing.T) {
	withPath := catalog.Provider{SystemOneURL: "http://localhost:11434/v1/systemone", SystemOnePath: "/v1/systemone"}
	for in, want := range map[string]string{"": withPath.SystemOneURL, "http://h:1": "http://h:1/v1/systemone",
		"http://h:1/v1/": "http://h:1/v1/systemone", "http://h:1/v1/systemone": "http://h:1/v1/systemone"} {
		if got := systemOneURL(in, withPath); got != want {
			t.Errorf("%q: got %s want %s", in, got, want)
		}
	}
	if got := systemOneURL("http://h/x", catalog.Provider{SystemOneURL: "https://a"}); got != "http://h/x" {
		t.Errorf("without a path the saved URL is the endpoint, got %s", got)
	}
}

func TestGeminiMediaKeyIsNotABearer(t *testing.T) {
	rt := &recorder{respond: func(*http.Request) *http.Response {
		return jsonResp(200, `{"candidates":[{"content":{"parts":[{"inlineData":{"data":"QUJD"}}]}}]}`)
	}}
	p := mediaProvider("gemini", catalog.MediaImage, catalog.MediaConfig{BaseURL: "https://g.example/v1beta/models"})
	runMedia(t, rt, port.UpstreamCall{Provider: p, Model: "gemini-2.5-flash-image", Secret: "AIza-key", Media: catalog.MediaImage, Body: []byte(`{"prompt":"x"}`)})
	if h := rt.reqs[0].Header; h.Get("x-goog-api-key") != "AIza-key" || h.Get("Authorization") != "" {
		t.Fatalf("headers %v", h)
	}
}

func TestGeminiSpeechIgnoresForeignVoice(t *testing.T) {
	for model, want := range map[string]string{"gemini-tts": "Kore", "gemini-tts/Puck": "Puck", "Zephyr": "Zephyr"} {
		rt := &recorder{respond: func(*http.Request) *http.Response {
			return jsonResp(200, `{"candidates":[{"content":{"parts":[{"inlineData":{"data":"AAAA"}}]}}]}`)
		}}
		p := mediaProvider("gemini", catalog.MediaTTS, catalog.MediaConfig{BaseURL: "https://g.example/m"})
		p.Models = []catalog.Model{{ID: "gemini-tts", Kind: "tts"}}
		runMedia(t, rt, port.UpstreamCall{Provider: p, Model: model, Secret: "k", Media: catalog.MediaTTS, Body: []byte(`{"input":"x","voice":"alloy"}`)})
		if !strings.Contains(rt.bodies[0], `"voiceName":"`+want+`"`) {
			t.Errorf("%s: %s", model, rt.bodies[0])
		}
	}
}
