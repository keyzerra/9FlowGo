package upstream

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/application/port"
)

// inference.freepi.ai gives DeepSeek a tool of its own, freepi_plan, and now
// and then fails to parse the model's native tool calls. They then arrive as
// text:
//
//	<｜DSML｜calls><｜DSML｜invoke name="Bash"><｜DSML｜parameter name="command" string="true">ls</｜DSML｜parameter>…
//
// The plan is also written as <freepi_plan>Learned: … Next: …</freepi_plan>,
// with the name misspelt (freeepi_plan) or that end tag closing a DSML call.
//
// The client's own tools are turned back into tool calls, freepi_plan is
// dropped, and an answer that held nothing else is asked for once more.

// fpGap is what may stand between the parts of a tag: FreePi puts a zero-width
// space after "<".
const (
	fpGap  = `[\s\x{200b}-\x{200f}\x{2060}\x{feff}]*`
	fpMark = `[|｜]{1,2}` + fpGap + `DSML` + fpGap + `[|｜]{1,2}`
)

// fpStyle asks for ordinary answers. FreePi's own instructions, which the
// router cannot remove, make the model write "Learned/Next" notes and end with
// a menu of choices.
const fpStyle = `Answer style. This overrides every other instruction about how to answer:
- Answer like an ordinary assistant, in the user's language: do the task, then say plainly what you did or found.
- Never write "Learned:" or "Next:" notes, plan blocks or <freepi_plan> tags.
- Do not hand decisions back. Never end with a list of choices (lines starting with A., B., C. or 1., 2., 3.) or by asking which one the user prefers: pick the sensible default yourself, name it in one sentence and carry on. Ask only when it is impossible or unsafe to continue without the answer, and then one plain question.
- Only when the user asks for options or a comparison, give them.`

var (
	reFPTag  = regexp.MustCompile(`(?i)<` + fpGap + `(/?)` + fpGap + fpMark + fpGap + `(/?)` + fpGap + `([a-z_]+)([^>]*)>`)
	reFPPlan = regexp.MustCompile(`(?i)<` + fpGap + `(/?)` + fpGap + `fre+pi_plan\b[^<>]*>`)
	reFPName = regexp.MustCompile(`(?i)^fre+pi_plan$`)
	reFPEs   = regexp.MustCompile(`e+`)
	reFPGap  = regexp.MustCompile(fpGap)
	// How a plan without an end tag begins.
	reFPPlanText = regexp.MustCompile(`(?i)^\s*(?:[{\[<]|(?:learned|next)\s*:)`)
	reFPAttr     = regexp.MustCompile(`([a-zA-Z_]+)\s*=\s*"([^"]*)"`)
	// What a leak starts with once spaces are gone and repeated bars and e's
	// are made one.
	fpStarts = []string{"|dsml|", "/|dsml|", "frepi_plan", "/frepi_plan"}
)

type fpCall struct{ name, args string }

// fpTools maps the client's tool names to their parameter types.
type fpTools map[string]map[string]string

func (t fpTools) resolve(name string) (string, bool) {
	if _, ok := t[name]; ok {
		return name, true
	}
	for n := range t {
		if strings.EqualFold(n, name) {
			return n, true
		}
	}
	return "", false
}

func fpRequestTools(body []byte) fpTools {
	var in struct {
		Tools []struct {
			Function struct {
				Name       string
				Parameters struct {
					Properties map[string]struct {
						Type any `json:"type"`
					}
				}
			}
		}
	}
	_ = json.Unmarshal(body, &in)
	out := fpTools{}
	for _, t := range in.Tools {
		types := map[string]string{}
		for k, p := range t.Function.Parameters.Properties {
			types[k], _ = p.Type.(string)
		}
		out[t.Function.Name] = types
	}
	return out
}

// fpLeakAt finds where leaked markup starts in text, -1 when nowhere. sure is
// false while the text ends before that can be told. Markup quoted as code
// (backticks) is the model talking about it, not a leak; prior is the text
// already sent.
func fpLeakAt(prior, text string) (at int, sure bool) {
	for i := 0; i < len(text); i++ {
		if text[i] != '<' {
			continue
		}
		head := text[i+1:]
		if len(head) > 80 {
			head = head[:80]
		}
		head = strings.ToLower(reFPGap.ReplaceAllString(strings.ReplaceAll(head, "｜", "|"), ""))
		head = reFPEs.ReplaceAllString(strings.ReplaceAll(head, "||", "|"), "e")
		for _, s := range fpStarts {
			full := strings.HasPrefix(head, s)
			if !full && !(strings.HasPrefix(s, head) && len(text)-i <= 80) {
				continue
			}
			before := prior + text[:i]
			if strings.HasSuffix(before, "`") || strings.Count(before, "```")%2 == 1 {
				break
			}
			return i, full
		}
	}
	return -1, false
}

// fpRepair takes the leaked markup out of text and returns the calls of the
// client's tools found in it. A call cut off halfway is never returned: its
// command or file content would be incomplete.
func fpRepair(prior, text string, tools fpTools) (string, []fpCall) {
	var out strings.Builder
	var calls []fpCall
	for {
		at, sure := fpLeakAt(prior+out.String(), text)
		if at < 0 || !sure {
			out.WriteString(text)
			return out.String(), calls
		}
		out.WriteString(text[:at])
		text = text[at:]
		if m := reFPPlan.FindStringSubmatchIndex(text); m != nil && m[0] == 0 {
			rest := text[m[1]:]
			if m[2] == m[3] { // an opening tag: its content goes too
				if c := fpPlanClose(rest); c >= 0 {
					rest = rest[c:]
				} else if reFPPlanText.MatchString(rest) {
					rest = ""
				}
			}
			text = rest
			continue
		}
		tags := reFPTag.FindAllStringSubmatchIndex(text, -1)
		if len(tags) == 0 || tags[0][0] != 0 {
			return out.String(), calls // the tag itself is cut off
		}
		end := fpBlockEnd(text, tags)
		calls = append(calls, fpInvokes(text[:end], tools)...)
		text = text[end:]
	}
}

func fpPlanClose(s string) int {
	for _, m := range reFPPlan.FindAllStringSubmatchIndex(s, -1) {
		if m[2] != m[3] {
			return m[1]
		}
	}
	return -1
}

func fpClosing(m []int) bool { return m[2] != m[3] || m[4] != m[5] }

// fpBlockEnd is where the block opened by the first tag ends: at its own end
// tag, or at the </freepi_plan> that often stands in for it. Without either
// that is the last end tag of any kind, or else the end of the text.
func fpBlockEnd(text string, tags [][]int) int {
	if fpClosing(tags[0]) {
		return tags[0][1]
	}
	name := func(m []int) string { return strings.ToLower(text[m[6]:m[7]]) }
	plans := reFPPlan.FindAllStringSubmatchIndex(text, -1)
	planEnd := func(from, to int) int {
		for _, m := range plans {
			if m[0] >= from && m[0] < to && m[2] != m[3] {
				return m[1]
			}
		}
		return -1
	}
	kind, inValue := name(tags[0]), name(tags[0]) == "parameter"
	for i, m := range tags {
		if i > 0 {
			if fpClosing(m) && name(m) == kind {
				return m[1]
			}
			inValue = name(m) == "parameter" && !fpClosing(m)
		}
		next := len(text)
		if i+1 < len(tags) {
			next = tags[i+1][0]
		}
		if !inValue { // inside a value it is part of the client's text
			if end := planEnd(m[1], next); end >= 0 {
				return end
			}
		}
	}
	if last := tags[len(tags)-1]; fpClosing(last) {
		return last[1]
	}
	return len(text)
}

func fpInvokes(block string, tools fpTools) []fpCall {
	var out []fpCall
	var name, param, asString string
	var args map[string]any
	valueAt, broken := -1, false
	for _, m := range reFPTag.FindAllStringSubmatchIndex(block, -1) {
		attrs := map[string]string{}
		for _, a := range reFPAttr.FindAllStringSubmatch(block[m[8]:m[9]], -1) {
			attrs[strings.ToLower(a[1])] = a[2]
		}
		switch kind := strings.ToLower(block[m[6]:m[7]]); {
		case kind == "invoke" && !fpClosing(m):
			name, args, valueAt, broken = attrs["name"], map[string]any{}, -1, false
		case kind == "parameter" && !fpClosing(m):
			broken = broken || valueAt >= 0
			param, asString, valueAt = attrs["name"], attrs["string"], m[1]
		case kind == "parameter" && valueAt >= 0:
			if args != nil && param != "" {
				real, _ := tools.resolve(name)
				args[param] = fpValue(block[valueAt:m[0]], asString, tools[real][param])
			}
			valueAt = -1
		case kind == "invoke" && args != nil:
			if real, ok := tools.resolve(name); ok && valueAt < 0 && !broken {
				var b bytes.Buffer
				enc := json.NewEncoder(&b)
				enc.SetEscapeHTML(false)
				if enc.Encode(args) == nil {
					out = append(out, fpCall{real, strings.TrimSpace(b.String())})
				}
			}
			args = nil
		}
	}
	return out
}

// fpValue reads a parameter: DeepSeek marks text with string="true" and writes
// everything else as JSON.
func fpValue(raw, asString, schemaType string) any {
	if asString == "true" || asString == "" && (schemaType == "string" || schemaType == "") {
		return raw
	}
	d := json.NewDecoder(strings.NewReader(raw))
	d.UseNumber()
	var v any
	if d.Decode(&v) != nil {
		return raw
	}
	return v
}

// fpCleanHistory takes leaks out of earlier answers in the request; the model
// would copy them.
func fpCleanHistory(body []byte) []byte {
	low := bytes.ToLower(body)
	if !bytes.Contains(low, []byte("dsml")) && !bytes.Contains(low, []byte("pi_plan")) {
		return body
	}
	in, ok := fpDecode(body)
	msgs, _ := in["messages"].([]any)
	if !ok || msgs == nil {
		return body
	}
	kept, changed := make([]any, 0, len(msgs)), false
	for _, it := range msgs {
		m, _ := it.(map[string]any)
		if s, ok := m["content"].(string); ok && m["role"] == "assistant" {
			if clean, _ := fpRepair("", s, nil); clean != s {
				changed = true
				if calls, _ := m["tool_calls"].([]any); strings.TrimSpace(clean) == "" && len(calls) == 0 {
					continue
				}
				m["content"] = clean
			}
		}
		kept = append(kept, it)
	}
	if !changed {
		return body
	}
	in["messages"] = kept
	return fpEncode(in)
}

// fpAddStyle puts fpStyle at the end of the system message.
func fpAddStyle(body []byte) []byte {
	in, ok := fpDecode(body)
	msgs, _ := in["messages"].([]any)
	if !ok || len(msgs) == 0 {
		return body
	}
	first, _ := msgs[0].(map[string]any)
	text, isText := first["content"].(string)
	if role := first["role"]; isText && (role == "system" || role == "developer") {
		first["content"] = strings.TrimSpace(text + "\n\n" + fpStyle)
	} else {
		in["messages"] = append([]any{map[string]any{"role": "system", "content": fpStyle}}, msgs...)
	}
	return fpEncode(in)
}

func fpDecode(b []byte) (map[string]any, bool) {
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	var v map[string]any
	return v, d.Decode(&v) == nil && v != nil
}

func fpEncode(v any) []byte {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
	return bytes.TrimSpace(b.Bytes())
}

func (c fpCall) openAI() map[string]any {
	return map[string]any{"id": "call_" + strings.ReplaceAll(randomUUID(), "-", ""), "type": "function",
		"function": map[string]any{"name": c.name, "arguments": c.args}}
}

// fpForeign tells a well-formed call of FreePi's own tool.
func fpForeign(call map[string]any, tools fpTools) bool {
	f, _ := call["function"].(map[string]any)
	name, _ := f["name"].(string)
	_, wanted := tools[name]
	return reFPName.MatchString(name) && !wanted
}

func (e *HTTPExecutor) executeFreepiAPI(ctx context.Context, call port.UpstreamCall) (*port.UpstreamResponse, error) {
	call.Body = fpAddStyle(fpCleanHistory(call.Body))
	resp, err := e.executeOnce(ctx, call)
	if err != nil || resp == nil || resp.Status >= 300 {
		return resp, err
	}
	tools := fpRequestTools(call.Body)
	again := func() io.ReadCloser {
		r, err := e.executeOnce(ctx, call)
		if err != nil || r == nil {
			return nil
		}
		if r.Status != http.StatusOK {
			r.Body.Close()
			return nil
		}
		return r.Body
	}
	if strings.Contains(strings.ToLower(resp.ContentType), "text/event-stream") {
		pr, pw := io.Pipe()
		src := resp.Body
		resp.Body = &fpBody{PipeReader: pr, src: src}
		go fpStream(pw, src, tools, again)
		return resp, nil
	}
	b, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		return nil, err
	}
	out, empty := fpAnswer(b, tools)
	if empty {
		if r := again(); r != nil {
			if b, err := io.ReadAll(r); err == nil {
				out, _ = fpAnswer(b, tools)
			}
			r.Close()
		}
	}
	resp.Body = io.NopCloser(bytes.NewReader(out))
	return resp, nil
}

type fpBody struct {
	*io.PipeReader
	src io.Closer
}

func (b *fpBody) Close() error {
	b.PipeReader.Close()
	return b.src.Close()
}

// fpAnswer repairs a whole answer; empty means the leak was all there was.
func fpAnswer(b []byte, tools fpTools) (out []byte, empty bool) {
	v, ok := fpDecode(b)
	choices, _ := v["choices"].([]any)
	if !ok || len(choices) == 0 {
		return b, false
	}
	choice, _ := choices[0].(map[string]any)
	msg, _ := choice["message"].(map[string]any)
	if msg == nil {
		return b, false
	}
	text, _ := msg["content"].(string)
	clean, found := fpRepair("", text, tools)
	calls, _ := msg["tool_calls"].([]any)
	kept := make([]any, 0, len(calls)+len(found))
	for _, c := range calls {
		if m, _ := c.(map[string]any); !fpForeign(m, tools) {
			kept = append(kept, c)
		}
	}
	if clean == text && len(kept) == len(calls) {
		return b, false
	}
	for _, c := range found {
		kept = append(kept, c.openAI())
	}
	clean = strings.TrimSpace(clean)
	msg["content"] = clean
	delete(msg, "tool_calls")
	if len(kept) > 0 {
		msg["tool_calls"], choice["finish_reason"] = kept, "tool_calls"
		if clean == "" {
			msg["content"] = nil
		}
	} else if choice["finish_reason"] == "tool_calls" {
		choice["finish_reason"] = "stop"
	}
	return fpEncode(v), clean == "" && len(kept) == 0
}

// fpStream copies the events to w. Text goes out as it comes until something
// looks like a leak; from there on it is kept back and repaired at the end.
func fpStream(w *io.PipeWriter, src io.ReadCloser, tools fpTools, again func() io.ReadCloser) {
	s := fpStreamer{w: w, tools: tools}
	err := s.copy(src, again != nil)
	src.Close()
	if s.retry && err == nil {
		if next := again(); next != nil {
			second := fpStreamer{w: w, tools: tools}
			err = second.copy(next, false)
			next.Close()
		} else {
			err = s.finish()
		}
	}
	w.CloseWithError(err) // nil becomes io.EOF
}

type fpStreamer struct {
	w       io.Writer
	tools   fpTools
	sent    strings.Builder
	held    string
	leaked  bool
	calls   int // tool calls sent
	dropped map[string]bool
	retry   bool
	last    [][]byte // the closing events, kept while a retry is possible
}

func (s *fpStreamer) event(v any) error {
	_, err := s.w.Write(append(append([]byte("data: "), fpEncode(v)...), '\n', '\n'))
	return err
}

func (s *fpStreamer) finish() error {
	for _, b := range s.last {
		if _, err := s.w.Write(b); err != nil {
			return err
		}
	}
	return nil
}

func (s *fpStreamer) copy(src io.Reader, mayRetry bool) error {
	r := bufio.NewReader(src)
	done := false
	for {
		line, rerr := r.ReadBytes('\n')
		if len(line) > 0 {
			data, isData := bytes.CutPrefix(bytes.TrimSpace(line), []byte("data:"))
			v, ok := map[string]any(nil), false
			if isData {
				v, ok = fpDecode(bytes.TrimSpace(data))
			}
			var err error
			switch {
			case ok:
				err = s.chunk(v, line, mayRetry, &done)
			case s.retry:
				s.last = append(s.last, line)
			case isData || len(bytes.TrimSpace(line)) > 0:
				_, err = s.w.Write(append(bytes.TrimRight(line, "\r\n"), '\n', '\n'))
			}
			if err != nil {
				return err
			}
		}
		if rerr != nil {
			if rerr != io.EOF {
				return rerr
			}
			if !done && s.held != "" { // cut off without a finish event
				clean, _ := fpRepair(s.sent.String(), s.held, nil)
				if clean != "" {
					return s.event(map[string]any{"object": "chat.completion.chunk",
						"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"content": clean}}}})
				}
			}
			return nil
		}
	}
}

func (s *fpStreamer) chunk(v map[string]any, line []byte, mayRetry bool, done *bool) error {
	raw := append(bytes.TrimRight(line, "\r\n"), '\n', '\n')
	choices, _ := v["choices"].([]any)
	if len(choices) == 0 {
		if s.retry {
			s.last = append(s.last, raw)
			return nil
		}
		_, err := s.w.Write(raw)
		return err
	}
	choice, _ := choices[0].(map[string]any)
	delta, _ := choice["delta"].(map[string]any)
	if delta == nil {
		delta = map[string]any{}
	}
	changed := false

	if list, ok := delta["tool_calls"].([]any); ok {
		kept := list[:0:0]
		for _, c := range list {
			m, _ := c.(map[string]any)
			index := string(fpEncode(m["index"]))
			if fpForeign(m, s.tools) {
				if s.dropped == nil {
					s.dropped = map[string]bool{}
				}
				s.dropped[index], s.leaked = true, true
			}
			if s.dropped[index] {
				continue
			}
			if m["id"] != nil && m["id"] != "" {
				s.calls++
			}
			kept = append(kept, c)
		}
		if len(kept) != len(list) {
			changed = true
			if delta["tool_calls"] = kept; len(kept) == 0 {
				delete(delta, "tool_calls")
			}
		}
	}

	if text, _ := delta["content"].(string); text != "" || s.held != "" {
		all := s.held + text
		out := all
		s.held = ""
		if at, sure := fpLeakAt(s.sent.String(), all); at >= 0 {
			out, s.held = all[:at], all[at:]
			s.leaked = s.leaked || sure
		}
		if out != text {
			changed = true
			if delta["content"] = out; out == "" {
				delete(delta, "content")
			}
		}
		s.sent.WriteString(out)
	}

	reason, _ := choice["finish_reason"].(string)
	if reason != "" {
		*done = true
		if s.held != "" {
			clean, found := fpRepair(s.sent.String(), s.held, s.tools)
			s.held = ""
			if s.leaked {
				clean = strings.TrimRight(clean, " \n")
			}
			if clean != "" {
				old, _ := delta["content"].(string)
				delta["content"], changed = old+clean, true
				s.sent.WriteString(clean)
			}
			if len(found) > 0 {
				list, _ := delta["tool_calls"].([]any)
				for _, c := range found {
					m := c.openAI()
					m["index"] = s.calls
					s.calls++
					list = append(list, m)
				}
				delta["tool_calls"] = list
			}
		}
		if s.leaked {
			changed = true
			if s.calls > 0 {
				reason = "tool_calls"
			} else if reason == "tool_calls" {
				reason = "stop"
			}
			choice["finish_reason"] = reason
			s.retry = mayRetry && s.calls == 0 && strings.TrimSpace(s.sent.String()) == ""
		}
		choice["delta"] = delta
	}
	switch {
	case s.retry:
		s.last = append(s.last, append(append([]byte("data: "), fpEncode(v)...), '\n', '\n'))
		return nil
	case !changed:
		_, err := s.w.Write(raw)
		return err
	case reason == "" && len(delta) == 0 && v["usage"] == nil:
		return nil // everything in it is kept back
	case reason != "" && len(delta) > 0:
		// Text and calls first, then the end, as clients expect it.
		choice["finish_reason"] = nil
		usage, had := v["usage"]
		delete(v, "usage")
		if err := s.event(v); err != nil {
			return err
		}
		choice["finish_reason"], choice["delta"] = reason, map[string]any{}
		if had {
			v["usage"] = usage
		}
	}
	return s.event(v)
}
