package translator

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
	"github.com/keyzerra/9FlowGo/internal/domain/usage"
)

// Codex sends tools Chat Completions has no words for: freeform "custom" ones
// (apply_patch), and MCP tools grouped in a "namespace", both also inside an
// "additional_tools" input item. Upstream they become functions; the calls get
// their own type and name back (9router translator/request/openai-responses.js).

// respTool is what a function name sent upstream stands for.
type respTool struct {
	namespace, name string
	custom          bool
}

// respTools are the tools of one request. Both directions work them out from
// the client's body, so nothing has to be carried along.
type respTools struct {
	flat    []map[string]any // as declared, namespaces taken apart
	calls   map[string]respTool
	aliases map[string]string // spelling without its namespace → alias; "" when two tools share it
	taken   map[string]bool
	names   map[string]string // namespace and name → alias
}

var notToolName = regexp.MustCompile(`[^a-zA-Z0-9_-]`)

func (t *respTools) alias(namespace, name string) string {
	if strings.TrimSpace(namespace) == "" {
		if a := t.aliases[name]; a != "" {
			return a
		}
		return name
	}
	pair, _ := json.Marshal([]string{namespace, name})
	key := string(pair)
	if a := t.names[key]; a != "" {
		return a
	}
	label := notToolName.ReplaceAllString(name, "_")
	for n := 0; ; n++ {
		sum := sha256.Sum256([]byte(key + ":" + strconv.Itoa(n)))
		a := "ns_" + label[:min(len(label), 28)] + "_" + hex.EncodeToString(sum[:])[:24]
		if !t.taken[a] {
			t.taken[a], t.names[key] = true, a
			return a
		}
	}
}

func responsesTools(body map[string]any) *respTools {
	t := &respTools{calls: map[string]respTool{}, aliases: map[string]string{}, taken: map[string]bool{}, names: map[string]string{}}
	all := append([]any{}, asSlice(body["tools"])...)
	for _, raw := range asSlice(body["input"]) {
		if it := asMap(raw); asString(it["type"]) == "additional_tools" {
			all = append(all, asSlice(it["tools"])...)
		}
	}
	for _, raw := range all {
		if d := asMap(raw); asString(d["type"]) != "namespace" {
			t.taken[firstNonEmptyStr(asString(asMap(d["function"])["name"]), asString(d["name"]))] = true
		}
	}
	spell := func(s, alias string) {
		if _, twice := t.aliases[s]; twice || t.taken[s] {
			alias = ""
		}
		t.aliases[s] = alias
	}
	seen := map[string]bool{}
	for _, raw := range all {
		d := asMap(raw)
		if asString(d["type"]) != "namespace" {
			name := asString(d["name"])
			if d == nil || seen[name] && name != "" {
				continue
			}
			seen[name] = true
			if asString(d["type"]) == "custom" && name != "" {
				t.calls[name] = respTool{name: name, custom: true}
			}
			t.flat = append(t.flat, d)
			continue
		}
		group := asString(d["name"])
		for _, sub := range asSlice(d["tools"]) {
			f := asMap(sub)
			typ, name := asString(f["type"]), asString(f["name"])
			if strings.TrimSpace(group) == "" || strings.TrimSpace(name) == "" || typ != "function" && typ != "custom" {
				continue
			}
			a := t.alias(group, name)
			if _, twice := t.calls[a]; twice {
				continue
			}
			t.calls[a] = respTool{namespace: group, name: name, custom: typ == "custom"}
			spell(group+"."+name, a)
			if group == "functions" {
				spell(name, a)
			} else {
				spell(name, "")
			}
			about := []string{"Namespace: " + group + "."}
			for _, s := range []string{asString(d["description"]), asString(f["description"])} {
				if s != "" {
					about = append(about, s)
				}
			}
			t.flat = append(t.flat, map[string]any{"type": typ, "name": a, "description": strings.Join(about, "\n\n"),
				"parameters": f["parameters"], "strict": f["strict"], "format": f["format"]})
		}
	}
	for s, a := range t.aliases { // a model may echo these spellings
		if a != "" {
			t.calls[s] = t.calls[a]
		}
	}
	return t
}

// functions are the tools as Chat Completions declares them. Hosted tools,
// which only OpenAI can run, are left out.
func (t *respTools) functions() (out []any) {
	for _, d := range t.flat {
		if d["function"] != nil {
			out = append(out, d)
			continue
		}
		name, typ := asString(d["name"]), asString(d["type"])
		if name == "" || typ != "" && typ != "function" && typ != "custom" {
			continue
		}
		fn := map[string]any{"name": name}
		about := asString(d["description"])
		if typ == "custom" {
			f := asMap(d["format"])
			for _, s := range []string{strings.TrimSpace(asString(f["syntax"]) + "\n" + asString(f["definition"]))} {
				if s != "" {
					about = strings.TrimSpace(about + "\n\n" + s)
				}
			}
			fn["parameters"] = map[string]any{"type": "object", "required": []any{"input"}, "additionalProperties": false,
				"properties": map[string]any{"input": map[string]any{"type": "string", "description": "Raw freeform input for this custom tool"}}}
		} else {
			fn["parameters"] = d["parameters"]
			if d["parameters"] == nil {
				fn["parameters"] = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			if d["strict"] != nil {
				fn["strict"] = d["strict"]
			}
		}
		if about != "" {
			fn["description"] = about
		}
		out = append(out, map[string]any{"type": "function", "function": fn})
	}
	return out
}

// customInput takes the freeform text out of the JSON it was wrapped in.
func customInput(args string) string {
	var v struct{ Input *string }
	if json.Unmarshal([]byte(args), &v) == nil && v.Input != nil {
		return *v.Input
	}
	return args
}

// restore gives a function_call item the type and name the client knows.
func (t *respTools) restore(item map[string]any) map[string]any {
	if t == nil {
		return item
	}
	id, ok := t.calls[asString(item["name"])]
	if !ok {
		return item
	}
	item["name"] = id.name
	if id.namespace != "" {
		item["namespace"] = id.namespace
	}
	if id.custom {
		item["type"], item["input"] = "custom_tool_call", customInput(asString(item["arguments"]))
		item["id"] = "ctc_" + strings.TrimPrefix(asString(item["id"]), "fc_")
		delete(item, "arguments")
	}
	return item
}

func (t *respTools) custom(name string) bool { return t != nil && t.calls[name].custom }

// boundTranslator answers one client's request, whose tools it knows.
type boundTranslator struct {
	Translator
	tools *respTools
}

// ForRequest implements port.Translator.
func (t Translator) ForRequest(from shared.Format, body map[string]any) port.Translator {
	if from != shared.FormatOpenAIResponses {
		return t
	}
	tools := responsesTools(body)
	if len(tools.calls) == 0 {
		return t
	}
	return boundTranslator{t, tools}
}

func (b boundTranslator) TranslateResponse(from, to shared.Format, model string, body []byte) ([]byte, usage.TokenUsage, error) {
	out, u, err := b.Translator.TranslateResponse(from, to, model, body)
	if err != nil || from == to || to != shared.FormatOpenAIResponses {
		return out, u, err
	}
	var v map[string]any
	if json.Unmarshal(out, &v) != nil {
		return out, u, nil
	}
	for _, it := range asSlice(v["output"]) {
		if m := asMap(it); asString(m["type"]) == "function_call" {
			b.tools.restore(m)
		}
	}
	out, err = json.Marshal(v)
	return out, u, err
}

func (b boundTranslator) NewStreamTranslator(from, to shared.Format, model string) port.StreamTranslator {
	tr := b.Translator.NewStreamTranslator(from, to, model)
	last := tr
	if c, ok := tr.(*chain); ok {
		last = c.second
	}
	if s, ok := last.(*openAIToResponsesStream); ok {
		s.tools = b.tools
	}
	return tr
}
