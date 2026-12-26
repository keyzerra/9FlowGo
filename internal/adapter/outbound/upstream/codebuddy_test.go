package upstream

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	builtin "github.com/keyzerra/9FlowGo/internal/adapter/outbound/catalog"
	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

func codeBuddyTestProvider(t *testing.T, id string) catalog.Provider {
	t.Helper()
	c, err := builtin.Builtin()
	if err != nil {
		t.Fatal(err)
	}
	p, ok := c.Lookup(id)
	if !ok {
		t.Fatalf("no provider %s", id)
	}
	return p
}

// sseFrames decodes the data lines of a stream, so key order is ignored.
func sseFrames(s string) []any {
	var out []any
	for _, l := range strings.Split(s, "\n") {
		l = strings.TrimSpace(l)
		if l == "" {
			continue
		}
		var v any
		if json.Unmarshal([]byte(strings.TrimPrefix(l, "data:")), &v) != nil {
			v = l
		}
		out = append(out, v)
	}
	return out
}

// testdata/codebuddy.json was produced by 9router's own executors.
func TestCodeBuddyMatchesJS(t *testing.T) {
	raw, err := os.ReadFile("testdata/codebuddy.json")
	if err != nil {
		t.Fatal(err)
	}
	var g struct {
		Transform []struct {
			Provider, Model string
			Body, Want      map[string]any
		}
		Models  map[string][]struct{ ID, Name string }
		Caps    map[string]map[string]map[string]any
		Streams []struct{ In, Want string }
		Errs    []struct {
			Status int
			Body   string
			Want   struct {
				Status     int
				Message    string
				ResetsAtMs *int64
			}
		}
	}
	if err := json.Unmarshal(raw, &g); err != nil {
		t.Fatal(err)
	}
	for _, c := range g.Transform {
		if got := jsonRound(t, codeBuddyRequest(c.Provider, c.Model, c.Body)); !reflect.DeepEqual(got, any(c.Want)) {
			a, _ := json.Marshal(got)
			b, _ := json.Marshal(c.Want)
			t.Errorf("%s/%s effort %v\n got %.300s\nwant %.300s", c.Provider, c.Model, c.Body["reasoning_effort"], a, b)
		}
	}
	for id, want := range g.Models {
		p := codeBuddyTestProvider(t, id)
		var got []struct{ ID, Name string }
		for _, m := range p.Models {
			got = append(got, struct{ ID, Name string }{m.ID, m.Name})
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s models\n got %v\nwant %v", id, got, want)
		}
		for model, caps := range g.Caps[id] {
			m, ok := builtin.CodeBuddyModelInfo(id, model)
			if ok && m.Context > 0 && (m.Vision != caps["vision"] || m.Reasoning != caps["reasoning"] ||
				float64(m.Context) != caps["contextWindow"] || float64(m.MaxOutput) != caps["maxOutput"]) {
				t.Errorf("%s/%s caps %+v want %v", id, model, m, caps)
			}
		}
	}
	for i, c := range g.Streams {
		b, _ := io.ReadAll(codeBuddyStream(io.NopCloser(strings.NewReader(c.In)), true))
		if !reflect.DeepEqual(sseFrames(string(b)), sseFrames(c.Want)) {
			t.Errorf("stream %d\n got %s\nwant %s", i, b, c.Want)
		}
	}
	for _, c := range g.Errs {
		r := codeBuddyLimitError(&port.UpstreamResponse{Status: c.Status, Body: io.NopCloser(strings.NewReader(c.Body))})
		var at int64
		if c.Want.ResetsAtMs != nil {
			at = *c.Want.ResetsAtMs
		}
		if r.Status != c.Want.Status || (at == 0) != r.ResetsAt.IsZero() || at != 0 && r.ResetsAt.UnixMilli() != at {
			t.Errorf("%s: %d %v want %+v (%d)", c.Body, r.Status, r.ResetsAt, c.Want, at)
		}
	}
}

func TestCodeBuddyExecutorAndLiveCatalog(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer k" || r.Header.Get("X-IDE-Type") != "IDE" {
			t.Errorf("headers %v", r.Header)
		}
		if r.URL.Path == "/v3/config" {
			io.WriteString(w, `{"data":{"models":[{"id":"new-1","name":"New","supportsToolCall":true,"supportsReasoning":true,"maxInputTokens":10,"maxOutputTokens":5,"reasoning":{"supportedEfforts":["low"]}},{"id":"pic"}]}}`)
			return
		}
		if r.Header.Get("X-Request-ID") == "" || r.Header.Get("X-Request-ID") != r.Header.Get("X-Conversation-Message-ID") {
			t.Errorf("channel ids missing: %v", r.Header)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, `data: {"choices":[{"index":0,"delta":{"content":"x","tool_calls":[]}}]}`+"\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()
	p := codeBuddyTestProvider(t, builtin.CodeBuddyIntl)
	p.BaseURL = srv.URL + "/v2/chat/completions"
	e := NewHTTPExecutor(time.Second)
	call := port.UpstreamCall{Provider: p, Model: "glm-5.4", Secret: "k", Action: port.ActionListModels, SourceFormat: shared.FormatOpenAI}
	if _, out := agDo(t, e, call); !strings.HasPrefix(out, `{"data":[{"id":"new-1","name":"New"},{"id":"glm-5.2"`) {
		t.Fatalf("models %s", out)
	}
	if m, ok := builtin.CodeBuddyModelInfo(builtin.CodeBuddyIntl, "new-1"); !ok || m.Context != 10 || builtin.CodeBuddyStale(builtin.CodeBuddyIntl, time.Now()) {
		t.Fatalf("live metadata %+v", m)
	}
	call.Action, call.Body, call.Stream = "", []byte(`{"messages":[{"role":"user","content":"q"}]}`), true
	if resp, out := agDo(t, e, call); resp.Status != 200 || strings.Contains(out, "tool_calls") || !strings.Contains(out, "[DONE]") {
		t.Fatalf("%d %s", resp.Status, out)
	}
}
