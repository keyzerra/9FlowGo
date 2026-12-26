package tokensaver

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/keyzerra/9FlowGo/internal/domain/settings"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

func pad(s string, n int) string {
	var b strings.Builder
	for b.Len() < n {
		b.WriteString(s)
	}
	return b.String()
}

func TestDetectAndFilters(t *testing.T) {
	var porcelain strings.Builder
	porcelain.WriteString("## main...origin/main\n")
	for i := 0; i < 40; i++ {
		fmt.Fprintf(&porcelain, " M src/file%02d.go\n", i)
	}
	porcelain.WriteString("?? new.txt\n")
	out := gitStatus(porcelain.String())
	if !strings.HasPrefix(out, "* main...origin/main\n~ Modified: 40 files") || !strings.Contains(out, "? Untracked: 1 files") {
		t.Fatalf("gitStatus:\n%s", out)
	}
	if got := gitStatus("hello world\nnot git"); got != "hello world\nnot git" {
		t.Fatal("non-git text must pass through")
	}

	var paths strings.Builder
	for i := 0; i < 30; i++ {
		fmt.Fprintf(&paths, "./src/pkg%d/file%d.go\n", i%3, i)
	}
	if d := autoDetect(paths.String()); d == nil || d.name != FilterFind {
		t.Fatalf("find not detected: %+v", d)
	}
	fo := find(paths.String())
	if !strings.HasPrefix(fo, "30 files in 3 dirs:") || !strings.Contains(fo, "./src/pkg0/  (10)") {
		t.Fatalf("find:\n%s", fo)
	}

	ls := "total 12\ndrwxr-xr-x  2 u g 4096 Jan  1 10:00 node_modules\n-rw-r--r--  1 u g 2048 Jan  1 10:00 main.go\n-rw-r--r--  1 u g 10 Feb 12  2024 README.md\n"
	if d := autoDetect(ls); d == nil || d.name != FilterLs {
		t.Fatalf("ls not detected")
	}
	if o := lsFilter(ls); !strings.Contains(o, "node_modules/\nmain.go  2.0K\nREADME.md  10B") || !strings.Contains(o, "Summary: 2 files, 1 dirs (1 .go, 1 .md)") {
		t.Fatalf("ls:\n%s", o)
	}

	diff := "diff --git a/x b/x\n@@ -1 +1 @@\n-a\n+b\n"
	if autoDetect(diff) != nil || detectFilter(diff).name != FilterGitDiff {
		t.Fatal("git diff must be detected but disabled")
	}

	build := "Compiling a v1\nCompiling b v1\nCompiling c v1\nerror[E0425]: cannot find value\n"
	if o := buildOutput(build); o != "Compiled 3 packages\nerror[E0425]: cannot find value" {
		t.Fatalf("build: %q", o)
	}

	dl := "a\na\na\nb\n\n\n\nc"
	if o := dedupLog(dl); o != "a\n  ... (2 duplicate lines)\nb\n\nc" {
		t.Fatalf("dedup: %q", o)
	}

	py := "=== test session starts ===\ncollected 3 items\n....\n=== FAILURES ===\ntest_x failed\n"
	if o := pytest(py); o != "=== FAILURES ===\ntest_x failed" {
		t.Fatalf("pytest: %q", o)
	}

	gt := `{"Action":"run","Package":"p/a","Test":"TestA"}
{"Action":"output","Package":"p/a","Test":"TestA","Output":"boom\n"}
{"Action":"fail","Package":"p/a","Test":"TestA"}
{"Action":"pass","Package":"p/a","Test":"TestB"}
{"Action":"fail","Package":"p/a"}`
	if o := goTest(gt); o != "Go test: 1 passed, 1 failed in 1 packages\n\na (1 passed, 1 failed)\n  [FAIL] TestA\n     boom" {
		t.Fatalf("goTest: %q", o)
	}
}

func lsFilter(s string) string { return ls(s) }

func TestCompressToolOutputsRules(t *testing.T) {
	var paths strings.Builder
	for i := 0; i < 60; i++ {
		fmt.Fprintf(&paths, "./src/pkg%d/file%d.go\n", i%3, i)
	}
	big := paths.String()
	body := map[string]any{"messages": []any{
		map[string]any{"role": "assistant", "tool_calls": []any{
			map[string]any{"id": "c1", "function": map[string]any{"name": "bash"}},
			map[string]any{"id": "c2", "function": map[string]any{"name": "read_file"}},
		}},
		map[string]any{"role": "tool", "tool_call_id": "c1", "content": big},
		map[string]any{"role": "tool", "tool_call_id": "c2", "content": big},
		map[string]any{"role": "tool", "tool_call_id": "c3", "content": "small"},
		map[string]any{"role": "user", "content": []any{
			map[string]any{"type": "tool_result", "tool_use_id": "x", "is_error": true, "content": big},
		}},
	}}
	st := CompressToolOutputs(body)
	msgs := body["messages"].([]any)
	if got := msgs[1].(map[string]any)["content"].(string); len(got) >= len(big) || !strings.Contains(got, "files in 3 dirs") {
		t.Fatalf("bash output must be compressed: %q", got)
	}
	if msgs[2].(map[string]any)["content"] != big {
		t.Fatal("Read tool output must never be rewritten")
	}
	if msgs[4].(map[string]any)["content"].([]any)[0].(map[string]any)["content"] != big {
		t.Fatal("is_error tool results must be preserved")
	}
	if len(st.Hits) != 1 || st.Hits[0].Filter != FilterFind {
		t.Fatalf("stats: %+v", st)
	}
	// Normalisation only for known tools: ANSI + \r redraws.
	noisy := pad("\x1b[32mok\x1b[0m line\r\n", 600)
	b2 := map[string]any{"input": []any{
		map[string]any{"type": "function_call", "call_id": "f", "name": "bash"},
		map[string]any{"type": "function_call_output", "call_id": "f", "output": noisy},
	}}
	CompressToolOutputs(b2)
	if got := b2["input"].([]any)[1].(map[string]any)["output"].(string); strings.Contains(got, "\x1b") || len(got) >= len(noisy) {
		t.Fatalf("normalize failed: %q", got[:40])
	}
}

func TestInjectSystemPromptIdempotent(t *testing.T) {
	p := "BE TERSE"
	cases := []struct {
		format shared.Format
		body   string
		check  func(map[string]any) bool
	}{
		{shared.FormatOpenAI, `{"messages":[{"role":"user","content":"hi"}]}`, func(b map[string]any) bool {
			m := b["messages"].([]any)
			return len(m) == 2 && m[0].(map[string]any)["content"] == p
		}},
		{shared.FormatOpenAI, `{"messages":[{"role":"system","content":"S"},{"role":"user","content":"hi"}]}`, func(b map[string]any) bool {
			return b["messages"].([]any)[0].(map[string]any)["content"] == "S\n\n"+p
		}},
		{shared.FormatClaude, `{"system":[{"type":"text","text":"A"},{"type":"text","text":"B","cache_control":{"type":"ephemeral"}}],"messages":[]}`, func(b map[string]any) bool {
			s := b["system"].([]any)
			return len(s) == 3 && s[1].(map[string]any)["text"] == p
		}},
		{shared.FormatOpenAIResponses, `{"instructions":"I","input":[]}`, func(b map[string]any) bool { return b["instructions"] == "I\n\n"+p }},
		{shared.FormatOpenAIResponses, `{"input":[{"type":"message","role":"user","content":"hi"}]}`, func(b map[string]any) bool {
			return b["input"].([]any)[0].(map[string]any)["role"] == "system"
		}},
		{shared.FormatGemini, `{"contents":[]}`, func(b map[string]any) bool {
			return b["systemInstruction"].(map[string]any)["parts"].([]any)[0].(map[string]any)["text"] == p
		}},
	}
	for i, c := range cases {
		var b map[string]any
		_ = json.Unmarshal([]byte(c.body), &b)
		InjectSystemPrompt(b, c.format, p)
		before, _ := json.Marshal(b)
		InjectSystemPrompt(b, c.format, p)
		after, _ := json.Marshal(b)
		if !c.check(b) || string(before) != string(after) {
			t.Fatalf("case %d (%s): %s", i, c.format, after)
		}
	}
}

func TestCustomPromptPairs(t *testing.T) {
	var b map[string]any
	_ = json.Unmarshal([]byte(`{"messages":[{"role":"system","content":"S"},{"role":"user","content":"real"}]}`), &b)
	pairs := []settings.PromptPair{{User: "q", Assistant: "a"}}
	if ok, _ := InjectCustomPrompt(b, shared.FormatOpenAI, "", pairs); !ok {
		t.Fatal("pairs must apply")
	}
	m := b["messages"].([]any)
	if len(m) != 4 || m[1].(map[string]any)["content"] != "q" || m[2].(map[string]any)["role"] != "assistant" {
		t.Fatalf("pairs: %v", m)
	}
	if ok, _ := InjectCustomPrompt(b, shared.FormatOpenAI, "", pairs); ok {
		t.Fatal("pairs must not be added twice")
	}
	var r map[string]any
	_ = json.Unmarshal([]byte(`{"previous_response_id":"x","input":[{"type":"message","role":"user","content":"hi"}]}`), &r)
	if ok, _ := InjectCustomPrompt(r, shared.FormatOpenAIResponses, "", pairs); ok {
		t.Fatal("stateful Responses continuation must not get pairs")
	}
}

func apply(s *Saver, body map[string]any, f shared.Format, st settings.Settings, on bool) (map[string]any, []string, *PxpipeEvent) {
	out := s.Apply(context.Background(), Input{Body: body, Format: f, Model: "claude-fable-5", Settings: st, Enabled: on})
	return out.Body, out.Flags, out.Pxpipe
}

type fakeHeadroom struct {
	got []any
	fn  func([]any) []any
	err error
}

func (f *fakeHeadroom) Compress(_ context.Context, _ string, m []any, _ string, _ bool, _ time.Duration) (HeadroomReply, error) {
	f.got = m
	if f.err != nil {
		return HeadroomReply{}, f.err
	}
	return HeadroomReply{Messages: f.fn(m)}, nil
}

func TestSaverOrderAndHeadroomProjection(t *testing.T) {
	hr := &fakeHeadroom{fn: func(m []any) []any {
		out := make([]any, len(m))
		for i, e := range m {
			mm := map[string]any{}
			for k, v := range e.(map[string]any) {
				mm[k] = v
			}
			if s, ok := mm["content"].(string); ok && len(s) > 3 {
				mm["content"] = s[:3]
			}
			out[i] = mm
		}
		return out
	}}
	s := &Saver{Headroom: hr}
	st := settings.Default()
	st.RTKEnabled, st.HeadroomEnabled, st.CavemanEnabled = false, true, true
	orig := map[string]any{"system": "system text", "messages": []any{
		map[string]any{"role": "user", "content": []any{map[string]any{"type": "text", "text": "hello world"},
			map[string]any{"type": "image", "source": map[string]any{"data": "AAAA"}}}},
	}}
	out, flags, _ := apply(s, orig, shared.FormatClaude, st, true)
	if strings.Join(flags, ",") != "HEADROOM,CAVEMAN:full" {
		t.Fatalf("flags %v", flags)
	}
	msg := out["messages"].([]any)[0].(map[string]any)["content"].([]any)
	if msg[0].(map[string]any)["text"] != "hel" || msg[1].(map[string]any)["type"] != "image" {
		t.Fatalf("only text leaves may change: %v", msg)
	}
	if !strings.HasPrefix(out["system"].(string), "sys\n\n") {
		t.Fatalf("caveman after headroom: %q", out["system"])
	}
	if orig["system"] != "system text" {
		t.Fatal("the caller's body must not be mutated")
	}
	// Opt-out header: no savers.
	if _, flags, _ := apply(s, orig, shared.FormatClaude, st, false); flags != nil {
		t.Fatalf("opt-out must skip savers: %v", flags)
	}
	// Proxy that reorders/drops messages is rejected (fail open).
	hr.fn = func(m []any) []any { return m[:len(m)-1] }
	st.CavemanEnabled = false
	if _, flags, _ := apply(s, orig, shared.FormatClaude, st, true); flags != nil {
		t.Fatalf("mismatched proxy reply must be ignored: %v", flags)
	}
}

type pausedPxpipe struct{ events []PxpipeEvent }

func (*pausedPxpipe) Paused() bool           { return true }
func (p *pausedPxpipe) Record(e PxpipeEvent) { p.events = append(p.events, e) }

func TestSaverSourceRTKStatefulAndPaused(t *testing.T) {
	big := strings.Repeat("same line of a log\n", 60)
	src := map[string]any{"messages": []any{
		map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"id": "c", "function": map[string]any{"name": "Bash"}}}},
		map[string]any{"role": "tool", "tool_call_id": "c", "content": big}}}
	out, stats := CompressSource(src)
	if len(stats.Hits) != 1 || src["messages"].([]any)[1].(map[string]any)["content"] != big || reflect.DeepEqual(src, out) {
		t.Fatalf("the source copy must be compressed, not the client's body: %+v", stats)
	}
	st := settings.Default()
	st.CustomPromptEnabled, st.PxpipeEnabled = true, true
	st.CustomPromptConfig = &settings.PromptConfig{Active: "a", Presets: []settings.PromptPreset{{Name: "a", System: "é!", Pairs: []settings.PromptPair{{User: "q", Assistant: "a"}}}}}
	px := &pausedPxpipe{}
	s := &Saver{Imager: &fakeImager{}, Pxpipe: px}
	in := Input{Body: map[string]any{"messages": []any{map[string]any{"role": "user", "content": "hi"}}}, Format: shared.FormatCursor, Settings: st, Enabled: true, RTK: stats}
	got := s.Apply(context.Background(), in)
	if strings.Join(got.Flags, " ") != "RTK:1 CUSTOMPROMPT:2c+1pairs" || !got.PairsAdded || len(got.Body["messages"].([]any)) != 4 {
		t.Fatalf("%v %v", got.Flags, got.Body)
	}
	in.Stateful = true
	if got = s.Apply(context.Background(), in); strings.Join(got.Flags, " ") != "RTK:1 CUSTOMPROMPT:2c" || got.PairsAdded {
		t.Fatalf("a continued conversation takes no pairs: %v", got.Flags)
	}
	if len(px.events) != 2 || px.events[0].Reason != "stopped" {
		t.Fatalf("events %+v", px.events)
	}
}
