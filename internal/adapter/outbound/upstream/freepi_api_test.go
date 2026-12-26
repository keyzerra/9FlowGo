package upstream

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// Two leaks as users saw them.
const (
	fpSeen1 = "<freeepi_plan>\nLearned: The delete form renders correctly in the DOM (form + hidden classId are present).\nNext: Report that finding and ask how to proceed.\n</freeepi_plan>"
	fpSeen2 = "<｜DSML｜ calls>\n<｜DSML｜ invoke name=\"freepi_plan\">\nLearned: Both header action rows now contain only the class picker.\nNext: waiting for the user's decision.\n</freepi_plan>"
)

const (
	fpPlanLeak = `<｜DSML｜calls><｜DSML｜invoke name="freepi_plan"><｜DSML｜parameter name="steps" string="false">["a"]</｜DSML｜parameter></｜DSML｜invoke></｜DSML｜calls>`
	fpBashLeak = `< | DSML | calls>
< | DSML | invoke name="freepi_plan">< | DSML | parameter name="x" string="true">y</ | DSML | parameter></ | DSML | invoke>
< | DSML | invoke name="bash">
< | DSML | parameter name="command" string="true">echo "a < b" && ls</ | DSML | parameter>
< | DSML | parameter name="timeout" string="false">1200</ | DSML | parameter>
</ | DSML | invoke>
</ | DSML | calls>`
	fpReqTools = `"tools":[{"type":"function","function":{"name":"Bash","parameters":{"type":"object","properties":{"command":{"type":"string"},"timeout":{"type":"number"}}}}}]`
)

func TestFreepiLeakRepair(t *testing.T) {
	tools := fpRequestTools([]byte(`{` + fpReqTools + `}`))
	bash := `{"command":"echo \"a < b\" && ls","timeout":1200}`
	for name, tc := range map[string]struct{ in, text, args string }{
		"plan only":           {"Hi. " + fpPlanLeak, "Hi. ", ""},
		"plan element":        {`A <freepi_plan>{"steps":[1]}</freepi_plan>B`, "A B", ""},
		"plan cut off":        {`A <freepi_plan>{"steps":[1`, "A ", ""},
		"plan tag in prose":   {"A <freepi_plan> then text", "A  then text", ""},
		"misspelt plan":       {"A\n" + fpSeen1 + "\nB", "A\n\nB", ""},
		"plan closing a call": {"A\n" + fpSeen2 + "\nB", "A\n\nB", ""},
		"plan, then a tool":   {fpSeen2 + "\n" + `<｜DSML｜ invoke name="Bash"><｜DSML｜ parameter name="command" string="true">ls</｜DSML｜ parameter></｜DSML｜ invoke></｜DSML｜ calls>B`, "\nB", `{"command":"ls"}`},
		"plan text cut off":   {"A <freepi_plan>\nLearned: x", "A ", ""},
		"client tool":         {"Go.\n" + fpBashLeak, "Go.\n", bash},
		"no envelope":         {`<||DSML||invoke name="Bash"><||DSML||parameter name="command">ls</||DSML||parameter></||DSML||invoke>`, "", `{"command":"ls"}`},
		"command cut off":     {`<｜DSML｜calls><｜DSML｜invoke name="Bash"><｜DSML｜parameter name="command" string="true">rm -rf /tmp/a`, "", ""},
		"parameter cut off":   {`<｜DSML｜invoke name="Bash"><｜DSML｜parameter name="command" string="true">rm -rf /</｜DSML｜invoke>`, "", ""},
		"quoted as code":      {"The tag `<freepi_plan>` and\n```\n" + fpPlanLeak + "\n```", "The tag `<freepi_plan>` and\n```\n" + fpPlanLeak + "\n```", ""},
		"ordinary less-than":  {"if a < b && c<d { <div> }", "if a < b && c<d { <div> }", ""},
	} {
		t.Run(name, func(t *testing.T) {
			text, calls := fpRepair("", tc.in, tools)
			got := ""
			if len(calls) > 0 {
				got = calls[0].args
				if len(calls) != 1 || calls[0].name != "Bash" {
					t.Fatalf("calls: %+v", calls)
				}
			}
			if text != tc.text || got != tc.args {
				t.Fatalf("text %q args %q", text, got)
			}
		})
	}
}

type fpResult struct {
	text, finish string
	calls        []string
	raw          string
	done         bool
	usage        bool
}

// fpRun sends one request against a server that gives the answers in turn.
func fpRun(t *testing.T, body string, answers ...string) (fpResult, []string) {
	t.Helper()
	var sent []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		sent = append(sent, string(b))
		a := answers[min(len(sent), len(answers))-1]
		w.Header().Set("Content-Type", "application/json")
		if strings.HasPrefix(a, "data:") {
			w.Header().Set("Content-Type", "text/event-stream")
		}
		io.WriteString(w, a)
	}))
	t.Cleanup(srv.Close)
	r, err := NewHTTPExecutorWithClient(srv.Client()).Execute(context.Background(), port.UpstreamCall{
		Provider: catalog.Provider{ID: "freepi-api", Format: shared.FormatOpenAI, Auth: catalog.AuthBearer, BaseURL: srv.URL + "/v1/chat/completions"},
		Model:    "m", Secret: "k", Body: []byte(body)})
	if err != nil || r.Status != 200 {
		t.Fatalf("%+v %v", r, err)
	}
	out := fpResult{raw: readBody(t, r)}
	type part struct {
		Content   string
		ToolCalls []struct {
			Index    int
			Function struct{ Name, Arguments string }
		} `json:"tool_calls"`
	}
	take := func(s string) {
		var v struct {
			Usage   any
			Choices []struct {
				Delta, Message part
				Finish         string `json:"finish_reason"`
			}
		}
		if err := json.Unmarshal([]byte(s), &v); err != nil {
			t.Fatalf("%q: %v", s, err)
		}
		out.usage = out.usage || v.Usage != nil
		for _, c := range v.Choices {
			for _, p := range []part{c.Delta, c.Message} {
				out.text += p.Content
				for _, x := range p.ToolCalls {
					out.calls = append(out.calls, x.Function.Name+x.Function.Arguments)
				}
			}
			out.finish += c.Finish
		}
	}
	if !strings.HasPrefix(out.raw, "data:") {
		take(out.raw)
		return out, sent
	}
	for _, l := range strings.Split(out.raw, "\n") {
		if d, ok := strings.CutPrefix(l, "data: "); ok {
			if d == "[DONE]" {
				out.done = true
				continue
			}
			take(d)
		}
	}
	return out, sent
}

// fpSSE streams text in pieces of n runes.
func fpSSE(text string, n int) string {
	var b strings.Builder
	for r := []rune(text); len(r) > 0; r = r[min(n, len(r)):] {
		b.WriteString("data: " + string(fpEncode(map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"content": string(r[:min(n, len(r))])}}}})) + "\n\n")
	}
	return b.String() + `data: {"choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":1}}` + "\n\ndata: [DONE]\n\n"
}

func fpJSON(text string) string {
	return string(fpEncode(map[string]any{"choices": []any{map[string]any{"index": 0, "finish_reason": "stop", "message": map[string]any{"role": "assistant", "content": text}}}}))
}

func TestFreepiAPIAnswers(t *testing.T) {
	req := `{"model":"m","messages":[],` + fpReqTools + `}`
	bash := `Bash{"command":"echo \"a < b\" && ls","timeout":1200}`
	for _, n := range []int{0, 1, 3, 7, 5000} { // 0 = not streamed
		wrap := func(s string) string {
			if n == 0 {
				return fpJSON(s)
			}
			return fpSSE(s, n)
		}
		stream := n > 0
		r, sent := fpRun(t, req, wrap("Working.\n"+fpBashLeak))
		if strings.TrimSpace(r.text) != "Working." || len(r.calls) != 1 || r.calls[0] != bash || r.finish != "tool_calls" || len(sent) != 1 || r.done != stream || r.usage != stream {
			t.Fatalf("%d tool: %+v", n, r)
		}
		r, sent = fpRun(t, req, wrap("Done. "+fpPlanLeak))
		if strings.TrimSpace(r.text) != "Done." || len(r.calls) != 0 || r.finish != "stop" || len(sent) != 1 {
			t.Fatalf("%d plan: %+v", n, r)
		}
		for _, seen := range []string{fpSeen1, fpSeen2} {
			r, sent = fpRun(t, req, wrap("Before.\n"+seen+"\nAfter."))
			if strings.Join(strings.Fields(r.text), " ") != "Before. After." || len(r.calls) != 0 || r.finish != "stop" || len(sent) != 1 {
				t.Fatalf("%d seen: %+v", n, r)
			}
		}
		// Nothing but the leak: asked once more, never twice.
		r, sent = fpRun(t, req, wrap(fpPlanLeak), wrap("Real answer"))
		if r.text != "Real answer" || r.finish != "stop" || len(sent) != 2 || r.done != stream {
			t.Fatalf("%d retry: %+v %d", n, r, len(sent))
		}
		r, sent = fpRun(t, req, wrap(fpPlanLeak))
		if r.text != "" || r.finish != "stop" || len(sent) != 2 || r.done != stream {
			t.Fatalf("%d twice: %+v %d", n, r, len(sent))
		}
		plain := "a < b, <div>, 2 <"
		if r, _ = fpRun(t, req, wrap(plain)); r.text != plain || r.finish != "stop" {
			t.Fatalf("%d plain: %+v", n, r)
		}
	}
}

func TestFreepiAPIDropsItsOwnToolCall(t *testing.T) {
	req := `{"model":"m","messages":[],` + fpReqTools + `}`
	call := func(i int, name string) string {
		return `data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":` + string(rune('0'+i)) + `,"id":"c","type":"function","function":{"name":"` + name + `","arguments":"{}"}}]}}]}` + "\n\n"
	}
	end := `data: {"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}` + "\n\ndata: [DONE]\n\n"
	r, _ := fpRun(t, req, call(0, "freepi_plan")+call(1, "Bash")+end)
	if len(r.calls) != 1 || r.calls[0] != "Bash{}" || r.finish != "tool_calls" {
		t.Fatalf("%+v", r)
	}
	// Untouched answers pass byte for byte.
	in := call(0, "Bash") + end
	if r, _ = fpRun(t, req, in); r.raw != in {
		t.Fatalf("%q", r.raw)
	}
}

func TestFreepiAPICleansEarlierAnswers(t *testing.T) {
	msg := func(role, text string) string {
		return string(fpEncode(map[string]any{"role": role, "content": text}))
	}
	_, sent := fpRun(t, `{"model":"m","messages":[`+msg("user", "keep "+fpPlanLeak)+`,`+msg("assistant", "ok "+fpPlanLeak)+`,`+msg("assistant", fpPlanLeak)+`]}`, fpJSON("x"))
	var in struct {
		Messages []struct{ Role, Content string }
	}
	if err := json.Unmarshal([]byte(sent[0]), &in); err != nil || len(in.Messages) != 3 ||
		in.Messages[1].Content != "keep "+fpPlanLeak || in.Messages[2].Content != "ok " {
		t.Fatalf("%s %v", sent[0], err)
	}
}

// Answers inference.freepi.ai really gave, zero-width spaces included.
func TestFreepiAPIRealLeaks(t *testing.T) {
	read := func(name string) string {
		b, err := os.ReadFile("testdata/freepi/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	req := `{"model":"m","messages":[],` + fpReqTools + `}`
	for _, n := range []int{0, 1, 4, 5000} {
		wrap := func(s string) string {
			if n == 0 {
				return fpJSON(s)
			}
			return fpSSE(s, n)
		}
		r, _ := fpRun(t, req, wrap(read("tool_only.txt")))
		if strings.TrimSpace(r.text) != "" || len(r.calls) != 1 || r.calls[0] != `Bash{"command":"cat components/DeleteButton.tsx"}` || r.finish != "tool_calls" {
			t.Fatalf("%d: %+v", n, r)
		}
		in := read("plan_then_answer.txt")
		answer := "Saya cek dulu struktur proyeknya. " + in[strings.LastIndex(in, "</freepi_plan>")+len("</freepi_plan>"):]
		r, sent := fpRun(t, req, wrap(in))
		if strings.Join(strings.Fields(r.text), " ") != strings.Join(strings.Fields(answer), " ") || len(answer) < 300 || len(r.calls) != 0 || len(sent) != 1 {
			t.Fatalf("%d: %q", n, r.text)
		}
	}
}

func TestFreepiAPIAsksForOrdinaryAnswers(t *testing.T) {
	for in, want := range map[string]string{
		`{"messages":[{"role":"system","content":"Be brief."},{"role":"user","content":"hi"}]}`: "Be brief.\n\n" + fpStyle,
		`{"messages":[{"role":"user","content":"hi"}]}`:                                         fpStyle,
	} {
		_, sent := fpRun(t, in, fpJSON("x"))
		var got struct {
			Messages []struct{ Role, Content string }
		}
		if err := json.Unmarshal([]byte(sent[0]), &got); err != nil || len(got.Messages) != 2 ||
			got.Messages[0].Role != "system" || got.Messages[0].Content != want || got.Messages[1].Content != "hi" {
			t.Fatalf("%s", sent[0])
		}
	}
}
