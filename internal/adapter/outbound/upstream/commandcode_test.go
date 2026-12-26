package upstream

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/translator"
	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// testdata/commandcode.json was produced by 9router's own translators.
func TestCommandCodeMatchesJS(t *testing.T) {
	raw, err := os.ReadFile("testdata/commandcode.json")
	if err != nil {
		t.Fatal(err)
	}
	var g struct {
		Transform []struct {
			Src, Model string
			Body, Want map[string]any
		}
		Streams []struct {
			Lines []string
			Want  []map[string]any
			Err   *string
		}
		Errs []struct {
			Ev   map[string]any
			Want struct {
				StatusCode    int
				Message, Type string
			}
		}
		Slugs, Uuids [][2]string
	}
	if err := json.Unmarshal(raw, &g); err != nil {
		t.Fatal(err)
	}
	for i, c := range g.Transform {
		env := translator.CommandCodeEnv{ClaudeClient: c.Src == "claude"}
		if b, ok := tsMap(c.Body["thinking"])["budget_tokens"].(float64); ok {
			env.ThinkingBudget = int64(b)
		}
		body, err := translator.Translator{}.TranslateRequest(shared.Format(c.Src), shared.FormatOpenAI, c.Model, c.Body, true)
		if err != nil {
			t.Fatal(err)
		}
		got := deepCopyV(jsonRound(t, translator.OpenAIToCommandCode(c.Model, body, env)["params"]))
		want := tsMap(c.Want)
		want["model"] = translatorModel(c.Model)
		if !reflect.DeepEqual(got, any(want)) {
			a, _ := json.Marshal(got)
			b, _ := json.Marshal(want)
			t.Errorf("case %d %s/%s\n got %s\nwant %s", i, c.Src, c.Model, a, b)
		}
	}
	for i, c := range g.Streams {
		st, got, msg := &translator.CommandCodeStream{Model: "m"}, []map[string]any{}, ""
		for _, l := range c.Lines {
			b, err := st.Line(l)
			if err != nil {
				msg = err.Error()
				break
			}
			if len(b) == 0 {
				continue
			}
			var v map[string]any
			_ = json.Unmarshal([]byte(strings.TrimPrefix(strings.TrimSpace(string(b)), "data: ")), &v)
			keep := map[string]any{"choices": v["choices"]}
			if v["usage"] != nil {
				keep["usage"] = v["usage"]
			}
			got = append(got, keep)
		}
		if !reflect.DeepEqual(got, c.Want) || (c.Err != nil) != (msg != "") || c.Err != nil && *c.Err != msg {
			t.Errorf("stream %d\n got %v %q\nwant %v", i, got, msg, c.Want)
		}
	}
	for _, c := range g.Errs {
		r := commandCodeEventError(c.Ev)
		b, _ := io.ReadAll(r.Body)
		var v struct {
			Error struct{ Message, Type string }
		}
		_ = json.Unmarshal(b, &v)
		if r.Status != c.Want.StatusCode || v.Error.Type != c.Want.Type || v.Error.Message != "[CommandCode error: "+c.Want.Message+"]" {
			t.Errorf("%v: got %d %+v want %+v", c.Ev, r.Status, v.Error, c.Want)
		}
	}
	for _, c := range g.Slugs {
		if got := slugifyPath(c[0]); got != c[1] {
			t.Errorf("slug %q: %q want %q", c[0], got, c[1])
		}
	}
	for _, c := range g.Uuids {
		if got := commandCodeSessionUUID(c[0]); got != c[1] {
			t.Errorf("uuid %q: %q want %q", c[0], got, c[1])
		}
	}
}

func jsonRound(t *testing.T, v any) any {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out any
	_ = json.Unmarshal(b, &out)
	return out
}

// translatorModel drops the "(level)" suffix, which JS strips in chatCore.
func translatorModel(m string) string { return agThinkingSuffix.ReplaceAllString(m, "") }

func TestCommandCodeExecutor(t *testing.T) {
	commandCodeRetryDelay = time.Millisecond
	defer func() { commandCodeRetryDelay = time.Second }()
	answers := []string{}
	n := 0
	var sent map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent = nil
		_ = json.NewDecoder(r.Body).Decode(&sent)
		if r.Header.Get("x-session-id") != sent["threadId"] || r.Header.Get("x-cli-surface") != "cli" || r.Header.Get("Authorization") != "Bearer k" {
			t.Errorf("headers %v", r.Header)
		}
		a := answers[min(n, len(answers)-1)]
		n++
		if code, body, ok := strings.Cut(a, "|"); ok {
			var c int
			fmt.Sscan(code, &c)
			w.WriteHeader(c)
			a = body
		}
		io.WriteString(w, a)
	}))
	defer srv.Close()
	e := NewHTTPExecutor(time.Second)
	call := port.UpstreamCall{Provider: catalog.Provider{ID: "commandcode", BaseURL: srv.URL, Format: shared.FormatOpenAI,
		Executor: catalog.ExecutorCommandCode, Headers: map[string]string{"x-cli-surface": "cli"}},
		Model: "m", Secret: "k", ConnectionID: "c", Stream: true, Body: []byte(`{"messages":[{"role":"user","content":"q"}]}`)}
	const ok = `{"type":"start"}` + "\n" + `{"type":"text-delta","text":"hi"}` + "\n" + `{"type":"finish","finishReason":"stop"}`
	for name, c := range map[string]struct {
		answers []string
		status  int
		calls   int
		want    string
	}{
		"ok":               {[]string{ok}, 200, 1, `"content":"hi"`},
		"error then ok":    {[]string{`{"type":"error","error":"overloaded"}`, ok}, 200, 2, "[DONE]"},
		"rate limit":       {[]string{`{"type":"error","error":"rate limit"}`}, 429, 1, "CommandCode error"},
		"always 503":       {[]string{`{"type":"error","error":"unavailable"}` + "\n"}, 503, 3, "server_error"},
		"status from body": {[]string{`400|{"error":{"message":"no credit","code":402}}`}, 402, 1, "no credit"},
	} {
		answers, n = c.answers, 0
		resp, out := agDo(t, e, call)
		if resp.Status != c.status || n != c.calls || !strings.Contains(out, c.want) {
			t.Errorf("%s: status %d calls %d body %s", name, resp.Status, n, out)
		}
	}
}

func TestCommandCodeModels(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"data":[{"id":"a/b","display":{"label":"AB"},"inputModalities":["image"],"reasoningEfforts":["low"]},{"id":"h","hidden":true}]}`)
	}))
	defer srv.Close()
	e := NewHTTPExecutor(time.Second)
	resp, err := e.commandCodeModels(t.Context(), port.UpstreamCall{}, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	if want := `{"data":[{"id":"a/b","isReasoning":true,"isVL":true,"name":"AB"}]}`; string(b) != want {
		t.Fatalf("%s", b)
	}
}
