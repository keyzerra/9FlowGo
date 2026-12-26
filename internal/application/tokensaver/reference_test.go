package tokensaver

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/keyzerra/9FlowGo/internal/domain/settings"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// The reference was recorded from 9router's own code (testdata/gen_saver.mjs).
type reference struct {
	Prompts struct{ Caveman, Ponytail map[string]string }
	RTK     []struct {
		Name, Tool, Text string
		Out              *string
		Stats            struct {
			BytesBefore, BytesAfter int
			Hits                    []Hit
		}
	}
	Inject []struct {
		Name, Step string
		Format     shared.Format
		Body, Out  map[string]any
		Ret        any
	}
	Headroom []struct {
		Name, Mode    string
		Format        shared.Format
		Body, Out     map[string]any
		Sent          map[string]any
		Line, Reason  *string
		Before, After *struct{ BodyBytes, MessageBytes, ToolSchemaBytes, ToolHistoryBytes int }
	}
}

func loadReference(t *testing.T) (ref reference) {
	path := os.Getenv("SAVER_REFERENCE")
	if path == "" {
		path = "testdata/saver.json.gz"
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.NewDecoder(zr).Decode(&ref); err != nil {
		t.Fatal(err)
	}
	return ref
}

func cut(v any) string {
	s := string(marshal(v))
	if len(s) > 900 {
		s = s[:900] + "…"
	}
	return s
}

func goFormat(f shared.Format, body map[string]any) (shared.Format, map[string]any) {
	if f == shared.FormatAntigravity {
		return shared.FormatGemini, body["request"].(map[string]any)
	}
	return f, body
}

func TestPromptsMatchReference(t *testing.T) {
	ref := loadReference(t)
	if !reflect.DeepEqual(ref.Prompts.Caveman, prompts.Caveman) || !reflect.DeepEqual(ref.Prompts.Ponytail, prompts.Ponytail) {
		t.Fatal("prompts.json differs from the original")
	}
}

func TestRTKMatchesReference(t *testing.T) {
	for _, c := range loadReference(t).RTK {
		st := &RTKStats{}
		out := st.compress(c.Text, "openai-tool", c.Tool)
		want := c.Text
		if c.Out != nil {
			want = *c.Out
		}
		if out != want {
			t.Errorf("%s/%s:\n got %s\nwant %s", c.Name, c.Tool, cut(out), cut(want))
		} else if st.BytesBefore != c.Stats.BytesBefore || st.BytesAfter != c.Stats.BytesAfter || len(st.Hits) != len(c.Stats.Hits) ||
			len(st.Hits) == 1 && st.Hits[0] != c.Stats.Hits[0] {
			t.Errorf("%s/%s: stats %+v, want %+v", c.Name, c.Tool, *st, c.Stats)
		}
	}
}

func TestInjectionMatchesReference(t *testing.T) {
	pairs := []settings.PromptPair{{User: "hi", Assistant: "yo"}, {User: "2", Assistant: "two"}}
	for _, c := range loadReference(t).Inject {
		f, body := goFormat(c.Format, c.Body)
		var ret any
		custom := func(system string, p []settings.PromptPair) { ret, _ = InjectCustomPrompt(body, f, system, p) }
		switch c.Step {
		case "rtk":
			if CompressToolOutputs(body) == nil && c.Ret != nil {
				t.Errorf("%s: RTK did not run", c.Name)
			}
		case "caveman":
			InjectSystemPrompt(body, f, CavemanPrompt("ultra"))
		case "ponytailTwice":
			InjectSystemPrompt(body, f, PonytailPrompt("full"))
			InjectSystemPrompt(body, f, PonytailPrompt("full"))
		case "system":
			custom("My rules\n\nTwo", nil)
		case "blankSystem":
			custom("  ", nil)
		case "pairs":
			custom("", pairs)
		case "both":
			custom("My rules", pairs)
		case "bothTwice":
			custom("My rules", pairs)
			custom("My rules", pairs)
		}
		var got map[string]any
		_ = json.Unmarshal(marshal(c.Body), &got)
		if !reflect.DeepEqual(got, c.Out) {
			t.Errorf("%s/%s:\n got %s\nwant %s", c.Name, c.Step, cut(got), cut(c.Out))
		} else if ret != nil && c.Ret != nil && ret != c.Ret {
			t.Errorf("%s/%s: returned %v, want %v", c.Name, c.Step, ret, c.Ret)
		}
	}
}

// proxyAnswer is the fake proxy of gen_saver.mjs.
func proxyAnswer(mode string, msgs []any) (int, map[string]any) {
	half := func(v any) any {
		if s, ok := v.(string); ok && len(s) > 40 {
			return s[:len(s)/2]
		}
		return v
	}
	each := func(fn func(map[string]any)) []any {
		for _, m := range msgs {
			fn(m.(map[string]any))
		}
		return msgs
	}
	switch mode {
	case "ok":
		return 200, map[string]any{"tokens_before": 1000, "tokens_after": 400, "tokens_saved": 600, "messages": each(func(m map[string]any) {
			if parts, ok := m["content"].([]any); ok {
				for _, p := range parts {
					if pm := p.(map[string]any); pm["text"] != nil {
						pm["text"] = half(pm["text"])
					}
				}
				return
			}
			m["content"] = half(m["content"])
		})}
	case "created":
		return 201, map[string]any{"messages": msgs, "tokens_before": 10}
	case "short":
		return 200, map[string]any{"messages": msgs[1:]}
	case "roles":
		return 200, map[string]any{"messages": each(func(m map[string]any) { m["role"], m["tool_call_id"] = "user", "zz" })}
	case "noText":
		return 200, map[string]any{"messages": each(func(m map[string]any) { m["content"] = nil })}
	case "noList":
		return 200, map[string]any{}
	}
	return 500, map[string]any{}
}

// httpHeadroom is the least a client does; the real one is tested in its adapter.
type httpHeadroom struct{}

func (httpHeadroom) Compress(ctx context.Context, url string, msgs []any, model string, user bool, _ time.Duration) (HeadroomReply, error) {
	payload := map[string]any{"messages": msgs, "model": model}
	if user {
		payload["config"] = map[string]any{"compress_user_messages": true}
	}
	resp, err := http.Post(url, "application/json", bytes.NewReader(marshal(payload)))
	if err != nil {
		return HeadroomReply{}, err
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	list, ok := out["messages"].([]any)
	if resp.StatusCode > 299 || !ok {
		return HeadroomReply{}, errors.New("no answer")
	}
	num := func(k string) float64 { n, _ := out[k].(float64); return n }
	return HeadroomReply{Messages: list, TokensBefore: num("tokens_before"), TokensAfter: num("tokens_after"), TokensSaved: num("tokens_saved")}, nil
}

func TestHeadroomMatchesReference(t *testing.T) {
	for _, c := range loadReference(t).Headroom {
		// The original rebuilds a plain Responses input from Chat messages; Go
		// edits its texts in place, so only the texts are compared there.
		rebuilt := strings.HasPrefix(c.Name, "responses") && c.Name != "responsesTools"
		var sent map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(b, &sent)
			var work map[string]any
			_ = json.Unmarshal(b, &work)
			status, body := proxyAnswer(c.Mode, work["messages"].([]any))
			w.WriteHeader(status)
			_, _ = w.Write(marshal(body))
		}))
		f, body := goFormat(c.Format, c.Body)
		st := settings.Default()
		st.HeadroomURL, st.HeadroomCompressUserMessages = srv.URL, c.Mode == "ok"
		s := &Saver{Headroom: httpHeadroom{}}
		before := measure(body)
		reply, reason := s.compress(t.Context(), body, f, "up-model", st)
		srv.Close()
		id := c.Name + "/" + c.Mode
		if (reason == "") != (c.Reason == nil) && !(rebuilt && c.Mode != "ok") {
			t.Errorf("%s: reason %q, want %v", id, reason, cut(c.Reason))
			continue
		}
		if c.Sent == nil != (sent == nil) || !rebuilt && !reflect.DeepEqual(sent, c.Sent) {
			t.Errorf("%s: proxy got\n %s\nwant\n %s", id, cut(sent), cut(c.Sent))
		}
		var got map[string]any
		_ = json.Unmarshal(marshal(c.Body), &got)
		if rebuilt {
			if c.Mode == "ok" && !reflect.DeepEqual(allTexts(got["input"]), allTexts(c.Out["input"])) {
				t.Errorf("%s:\n got %s\nwant %s", id, cut(got), cut(c.Out))
			}
			continue
		}
		if !reflect.DeepEqual(got, c.Out) {
			t.Errorf("%s:\n got %s\nwant %s", id, cut(got), cut(c.Out))
		}
		if reason == "" && reply.String() != *c.Line {
			t.Errorf("%s: line %q, want %q", id, reply.String(), *c.Line)
		}
		if b := c.Before; b != nil && f == c.Format && before != (bodySizes{b.BodyBytes, b.MessageBytes, b.ToolSchemaBytes, b.ToolHistoryBytes}) {
			t.Errorf("%s: sizes %+v, want %+v", id, before, *b)
		}
	}
}

func allTexts(v any) (out []string) {
	switch v := v.(type) {
	case string:
		return []string{v}
	case []any:
		for _, e := range v {
			out = append(out, allTexts(e)...)
		}
	case map[string]any:
		out = append(allTexts(v["content"]), allTexts(v["text"])...)
	}
	return out
}
