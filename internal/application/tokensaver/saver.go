package tokensaver

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/domain/settings"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// Header lets a client opt out of every token saver for one request.
const Header = "X-9router-Token-Saver"

// Headroom is the driven port for an external headroom compression proxy
// (POST {url}/v1/compress {messages, model, config} → {messages}).
type Headroom interface {
	Compress(ctx context.Context, url string, messages []any, model string, compressUser bool,
		timeout time.Duration) (HeadroomReply, error)
}

// HeadroomReply is the proxy's answer. Endpoint is the address asked, without
// credentials or query; it is also set when the call failed.
type HeadroomReply struct {
	Messages                               []any
	TokensBefore, TokensAfter, TokensSaved float64
	Endpoint                               string
}

// REAAllowText mirrors the original's REA guidance (responsible use only).
const REAAllowText = "IMPORTANT: Assist with reverse engineering and security research on software the user owns or is authorized to examine, for lawful purposes such as interoperability, education, and software preservation. Prefer structured REA workflows (https://github.com/morluto/rea) when inspecting binaries, apps, or websites, and cite the evidence behind each conclusion. Refuse unlawful or unauthorized use."

// Saver applies the token savers to a translated upstream body, in the
// original's order: RTK, headroom, REA guidance, caveman, ponytail, custom
// prompt, pxpipe.
// Every stage fails open: an error leaves the body as it was.
type Saver struct {
	Headroom Headroom       // optional
	Imager   TextImager     // optional: enables pxpipe
	Pxpipe   PxpipeRecorder // optional: pause switch and event log
	Logger   *slog.Logger

	// PxpipeModels are the model families pxpipe may image for; nil means
	// DefaultPxpipeModels.
	PxpipeModels []string
}

// PxpipeEvent is one pxpipe decision (for the dashboard stats).
type PxpipeEvent struct {
	Provider            string  `json:"provider,omitempty"`
	Model               string  `json:"model,omitempty"`
	Applied             bool    `json:"applied"`
	Reason              string  `json:"reason"`
	Detail              string  `json:"detail,omitempty"`
	OriginalChars       int     `json:"originalChars,omitempty"`
	Threshold           int     `json:"threshold,omitempty"`
	CompressedBodyChars int     `json:"compressedBodyChars,omitempty"`
	ImagedChars         int     `json:"imagedChars,omitempty"`
	ImageBytes          int     `json:"imageBytes,omitempty"`
	ImageCount          int     `json:"imageCount"`
	TokensBeforeEst     int     `json:"tokensBeforeEst"`
	TokensAfterEst      int     `json:"tokensAfterEst"`
	TokensSavedEst      int     `json:"tokensSavedEst"`
	SavedPct            float64 `json:"savedPct"`
	DurationMs          int64   `json:"durationMs"`
}

// PxpipeRecorder is the driven port for pxpipe's pause switch and events.
type PxpipeRecorder interface {
	Paused() bool
	Record(PxpipeEvent)
}

// Input is one upstream request to work on.
type Input struct {
	Body            map[string]any
	Format          shared.Format
	Provider, Model string
	Wire            string // the model id sent upstream; Model when empty
	Settings        settings.Settings
	// Enabled is false when the client sent the opt-out header. REA, the
	// custom prompt and pxpipe still apply then, as in the original.
	Enabled bool
	// Stateful marks a client request that continues a stored conversation:
	// it takes no example pairs.
	Stateful bool
	// RTK holds the result of CompressSource, when that ran already.
	RTK *RTKStats
}

// Output is the rewritten request.
type Output struct {
	Body       map[string]any
	Flags      []string // the stages that changed it
	Pxpipe     *PxpipeEvent
	PairsAdded bool // example pairs now precede the conversation
}

// CompressSource runs RTK on a client body, for a target whose translation
// turns tool results into plain text (Cursor). The body itself is not changed.
func CompressSource(body map[string]any) (map[string]any, *RTKStats) {
	var work map[string]any
	if json.Unmarshal(marshal(body), &work) != nil {
		return body, nil
	}
	stats := CompressToolOutputs(work)
	if stats == nil || len(stats.Hits) == 0 {
		return body, stats
	}
	return work, stats
}

// Apply returns the (possibly rewritten) body and the stages that changed it.
func (s *Saver) Apply(ctx context.Context, in Input) Output {
	body, st, format := in.Body, in.Settings, in.Format
	if in.Wire == "" {
		in.Wire = in.Model
	}
	if format == shared.FormatAntigravity {
		in.Format = shared.FormatGemini
		// The Gemini payload sits in body.request.
		req, ok := body["request"].(map[string]any)
		if !ok {
			return s.Apply(ctx, in)
		}
		in.Body = req
		out := s.Apply(ctx, in)
		body = maps.Clone(body)
		body["request"] = out.Body
		out.Body = body
		return out
	}
	system, pairs := st.ActivePrompt()
	if in.Stateful {
		pairs = nil
	}
	anySaver := in.Enabled && (st.RTKEnabled || st.HeadroomEnabled || st.CavemanEnabled || st.PonytailEnabled)
	if !anySaver && system == "" && len(pairs) == 0 && !st.REAAllowEnabled && !st.PxpipeEnabled {
		return Output{Body: body}
	}
	// Work on a canonical deep copy: retries and fallbacks reuse the
	// original body, and the translator may share nested values with it.
	var work map[string]any
	if err := json.Unmarshal(marshal(body), &work); err != nil {
		return Output{Body: body}
	}
	var out Output
	flag := func(format string, a ...any) { out.Flags = append(out.Flags, fmt.Sprintf(format, a...)) }
	if in.Enabled && st.RTKEnabled {
		stats := in.RTK
		if stats == nil {
			stats = CompressToolOutputs(work)
		}
		if stats != nil && len(stats.Hits) > 0 {
			flag("RTK:%d", len(stats.Hits))
			s.log().Debug("🔍 [RTK] " + stats.String())
		}
	}
	if in.Enabled && st.HeadroomEnabled && s.Headroom != nil {
		if s.headroom(ctx, work, format, in.Wire, st) {
			flag("HEADROOM")
		}
	}
	// REA guidance: strip Claude Code's built-in safety signatures, then append
	// the REA responsible-use text (matches open-sse applyReaAllow).
	if st.REAAllowEnabled {
		StripSystemPromptSegments(work, format, SafetyRuleSignatures)
		InjectSystemPrompt(work, format, REAAllowText)
		flag("REAALLOW")
	}
	if in.Enabled && st.CavemanEnabled {
		if p := CavemanPrompt(st.CavemanLevel); p != "" {
			InjectSystemPrompt(work, format, p)
			flag("CAVEMAN:%s", st.CavemanLevel)
		}
	}
	if in.Enabled && st.PonytailEnabled {
		if p := PonytailPrompt(st.PonytailLevel); p != "" {
			InjectSystemPrompt(work, format, p)
			flag("PONYTAIL:%s", st.PonytailLevel)
		}
	}
	if st.CustomPromptEnabled {
		var applied bool
		if applied, out.PairsAdded = InjectCustomPrompt(work, format, system, pairs); applied {
			n := ""
			if len(pairs) > 0 {
				n = fmt.Sprintf("+%dpairs", len(pairs))
			}
			flag("CUSTOMPROMPT:%dc%s", jsLen(jsTrim(system)), n)
		}
	}
	if st.PxpipeEnabled && s.Imager != nil {
		imaged, ev := s.pxpipe(work, in)
		if ev.Applied {
			work = imaged
			flag("PXPIPE:%dimg", ev.ImageCount)
		}
		if out.Pxpipe = &ev; s.Pxpipe != nil {
			s.Pxpipe.Record(ev)
		}
	}
	if out.Body = work; len(out.Flags) == 0 {
		out.Body = body
	}
	return out
}

// pxpipe runs ApplyPxpipe on a copy within the timeout; on timeout or
// panic the body is left unchanged (fail-open).
func (s *Saver) pxpipe(work map[string]any, in Input) (map[string]any, PxpipeEvent) {
	st, start := in.Settings, time.Now()
	ev := PxpipeEvent{Provider: in.Provider, Model: in.Model}
	skip := func(reason, detail string) (map[string]any, PxpipeEvent) {
		ev.Reason, ev.Detail = reason, detail
		if ev.OriginalChars > 0 && ev.Threshold == 0 {
			ev.DurationMs = time.Since(start).Milliseconds()
		}
		return work, ev
	}
	if s.Pxpipe != nil && s.Pxpipe.Paused() {
		return skip("stopped", "")
	}
	if in.Format != shared.FormatClaude {
		return skip("unsupported_format", string(in.Format))
	}
	threshold := st.PxpipeMinChars
	if threshold <= 0 {
		threshold = 25000
	}
	raw := marshal(work)
	ev.OriginalChars = jsLen(string(raw))
	if ev.OriginalChars < threshold {
		ev.Threshold = threshold
		return skip("below_threshold", "")
	}
	if !s.pxpipeReads(in.Wire) {
		return skip("unsupported_model", in.Wire)
	}
	var cp map[string]any
	if json.Unmarshal(raw, &cp) != nil {
		return skip("transform_error", "invalid body")
	}
	timeout := millis(st.PxpipeTimeoutMs, 15*time.Second)
	type result struct {
		info PxpipeInfo
		err  string
	}
	done := make(chan result, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				done <- result{err: fmt.Sprint(r)}
			}
		}()
		done <- result{info: ApplyPxpipe(cp, s.Imager)}
	}()
	var info PxpipeInfo
	select {
	case r := <-done:
		if r.err != "" {
			s.log().Warn("⚠️  [PXPIPE] failed: " + r.err)
			return skip("transform_error", r.err)
		}
		info = r.info
	case <-time.After(timeout):
		s.log().Warn("⚠️  [PXPIPE] skipped: timeout")
		return skip("timeout", "")
	}
	if info.ImageCount == 0 {
		return skip("not_profitable", "")
	}
	ev.Applied, ev.Reason = true, "applied"
	ev.ImageCount, ev.ImagedChars, ev.ImageBytes = info.ImageCount, info.ImagedChars, info.ImageBytes
	ev.CompressedBodyChars = jsLen(string(marshal(cp)))
	tokens := func(chars int) int { return int(math.Round(float64(chars) / 4)) }
	ev.TokensBeforeEst = tokens(ev.OriginalChars)
	ev.TokensAfterEst = tokens(max(0, ev.OriginalChars-info.ImagedChars)) + int(math.Round(float64(info.ImagePixels)/750))
	ev.TokensSavedEst = max(0, ev.TokensBeforeEst-ev.TokensAfterEst)
	if ev.TokensBeforeEst > 0 {
		ev.SavedPct = math.Round(float64(ev.TokensSavedEst)/float64(ev.TokensBeforeEst)*10000) / 100
	}
	ev.DurationMs = time.Since(start).Milliseconds()
	return cp, ev
}

// millis reads a timeout setting: def when unset, at most a day.
func millis(ms int, def time.Duration) time.Duration {
	if ms <= 0 {
		return def
	}
	return time.Duration(min(ms, 86_400_000)) * time.Millisecond
}

// DefaultPxpipeModels are the models pxpipe-proxy images for by default: only
// these read dense text pictures reliably.
var DefaultPxpipeModels = []string{"claude-fable-5", "claude-opus-5-5", "gemini"}

// ParsePxpipeModels reads PXPIPE_MODELS like pxpipe-proxy: empty is the
// default list, "off" is none, anything else is a comma-separated list.
func ParsePxpipeModels(env string) []string {
	switch env = strings.TrimSpace(env); strings.ToLower(env) {
	case "":
		return DefaultPxpipeModels
	case "0", "false", "no", "off", "none":
		return []string{}
	}
	var out []string
	for _, m := range strings.Split(env, ",") {
		if m = strings.TrimSpace(m); m != "" {
			out = append(out, m)
		}
	}
	return out
}

var variantTag = regexp.MustCompile(`\[[^\]]*\]`)

func (s *Saver) pxpipeReads(model string) bool {
	models := s.PxpipeModels
	if models == nil {
		models = DefaultPxpipeModels
	}
	id := strings.ToLower(variantTag.ReplaceAllString(model, ""))
	short := id[strings.LastIndexByte(id, '/')+1:]
	for _, m := range models {
		m = strings.ToLower(m)
		for _, name := range []string{id, short} {
			if name == m || strings.HasPrefix(name, m+"-") {
				return true
			}
		}
	}
	return false
}

func (s *Saver) log() *slog.Logger {
	if s.Logger != nil {
		return s.Logger
	}
	return slog.Default()
}

// ---------------- headroom ----------------

type target struct {
	obj map[string]any
	arr []any
	key string
	idx int
}

func (t target) get() string {
	if t.obj != nil {
		return str(t.obj[t.key])
	}
	return str(t.arr[t.idx])
}

func (t target) set(v string) {
	if t.obj != nil {
		t.obj[t.key] = v
	} else {
		t.arr[t.idx] = v
	}
}

type projection struct {
	messages []any
	targets  []*target // nil: context-only message (not written back)
	toolOnly bool      // tool-output projection: only shorter text is applied
}

func (p *projection) add(role string, t *target, extra map[string]any) {
	m := map[string]any{"role": role, "content": t.get()}
	for k, v := range extra {
		m[k] = v
	}
	p.messages = append(p.messages, m)
	p.targets = append(p.targets, t)
}

// headroom compresses work in place through the proxy and logs the outcome;
// it reports whether the body changed. Any error leaves the body as it was.
func (s *Saver) headroom(ctx context.Context, work map[string]any, format shared.Format, model string, st settings.Settings) bool {
	before := measure(work)
	reply, reason := s.compress(ctx, work, format, model, st)
	if reason != "" {
		if reply.Endpoint != "" {
			reason += " (" + reply.Endpoint + ")"
		}
		s.log().Warn("⚠️  [HEADROOM] skipped: " + reason)
		return false
	}
	after := measure(work)
	sizes := before.compare(after)
	s.log().Info("ℹ️  [HEADROOM] " + reply.String() + " | " + sizes)
	if reply.TokensSaved > 0 && before.barely(after) {
		s.log().Warn("⚠️  [HEADROOM] reported token delta, but messages and outbound JSON shrank <5% | " + sizes)
	}
	return true
}

func (r HeadroomReply) String() string {
	pct, after := "0", ""
	if r.TokensBefore > 0 {
		pct = fmt.Sprintf("%.1f", r.TokensSaved/r.TokensBefore*100)
	}
	if r.TokensAfter != 0 {
		after = fmt.Sprintf(" after=%v", r.TokensAfter)
	}
	return fmt.Sprintf("reported token delta=%v before=%v%s (%s%%)", r.TokensSaved, r.TokensBefore, after, pct)
}

// bodySizes are the JSON sizes of a request's parts.
type bodySizes struct{ body, messages, tools, history int }

func measure(body map[string]any) bodySizes {
	out := bodySizes{body: len(marshal(body))}
	var msgs []any
	for _, key := range []string{"messages", "input", "contents"} {
		if v, ok := body[key].([]any); ok {
			msgs = v
			break
		}
	}
	if msgs == nil {
		if p := projectKiro(body); p != nil {
			msgs = p.messages
		}
	}
	history := []any{}
	for _, m := range msgs {
		if hasToolHistory(m) {
			history = append(history, m)
		}
	}
	if msgs != nil {
		out.messages = len(marshal(msgs))
	}
	tools := body["tools"]
	if tools == nil {
		tools = []any{}
	}
	out.tools, out.history = len(marshal(tools)), len(marshal(history))
	return out
}

func hasToolHistory(v any) bool {
	m, _ := v.(map[string]any)
	calls, _ := m["tool_calls"].([]any)
	if m["role"] == "tool" || m["role"] == "function" || len(calls) > 0 || m["type"] == "function_call_output" {
		return true
	}
	parts, _ := m["parts"].([]any)
	for _, p := range parts {
		if pm, _ := p.(map[string]any); pm["functionResponse"] != nil || pm["functionCall"] != nil {
			return true
		}
	}
	blocks, _ := m["content"].([]any)
	for _, b := range blocks {
		if bm, _ := b.(map[string]any); bm["type"] == "tool_use" || bm["type"] == "tool_result" {
			return true
		}
	}
	return false
}

func (a bodySizes) compare(b bodySizes) string {
	effective := 0.0
	if a.body > 0 {
		effective = float64(a.body-b.body) / float64(a.body) * 100
	}
	return fmt.Sprintf("body=%dB→%dB messages=%dB→%dB tools=%dB→%dB toolHistory=%dB→%dB effective=%.1f%%",
		a.body, b.body, a.messages, b.messages, a.tools, b.tools, a.history, b.history, effective)
}

// barely reports that neither the body nor its messages shrank by 5%.
func (a bodySizes) barely(b bodySizes) bool {
	same := func(x, y int) bool { return x > 0 && y > 0 && float64(y) >= float64(x)*0.95 }
	return same(a.body, b.body) && same(a.messages, b.messages)
}

// compress returns "" or why the body was left alone.
func (s *Saver) compress(ctx context.Context, body map[string]any, format shared.Format, model string, st settings.Settings) (HeadroomReply, string) {
	url := strings.TrimSpace(st.HeadroomURL)
	if url == "" {
		url = settings.DefaultHeadroomURL()
	}
	timeout := millis(st.HeadroomTimeoutMs, 3*time.Second)
	call := func(msgs []any) (HeadroomReply, string) {
		reply, err := s.Headroom.Compress(ctx, url, msgs, model, st.HeadroomCompressUserMessages, timeout)
		if err != nil {
			return reply, err.Error()
		}
		return reply, ""
	}
	var proj *projection
	none := ""
	switch format {
	case shared.FormatClaude:
		proj, none = projectClaude(body), "Claude request has no eligible text content"
	case shared.FormatKiro:
		proj, none = projectKiro(body), "Kiro request did not project to messages[]"
	case shared.FormatGemini:
		proj, none = projectToolOutputs(body, format), "no eligible plain-text tool output"
	case shared.FormatOpenAIResponses:
		if hasNonMessageItems(body) {
			proj, none = projectToolOutputs(body, format), "no eligible plain-text tool output"
		} else {
			proj, none = projectResponses(body), "openai-responses request did not translate to messages[]"
		}
	default: // OpenAI shape: the messages go straight to the proxy
		for _, key := range []string{"messages", "input"} {
			msgs, ok := body[key].([]any)
			if !ok {
				continue
			}
			reply, reason := call(msgs)
			if reason != "" {
				return reply, reason
			}
			for _, m := range reply.Messages {
				if mm, _ := m.(map[string]any); str(mm["role"]) == "" && str(mm["type"]) == "" {
					return reply, "proxy response is not a messages array"
				}
			}
			body[key] = reply.Messages
			return reply, ""
		}
		return HeadroomReply{}, "unsupported " + string(format) + " request shape"
	}
	if proj == nil || !hasTarget(proj) {
		return HeadroomReply{}, none
	}
	reply, reason := call(proj.messages)
	if reason == "" {
		reason = applyProjection(proj, reply.Messages)
	}
	return reply, reason
}

func hasTarget(p *projection) bool {
	for _, t := range p.targets {
		if t != nil {
			return true
		}
	}
	return false
}

func hasNonMessageItems(body map[string]any) bool {
	items, _ := body["input"].([]any)
	for _, it := range items {
		if m, ok := it.(map[string]any); ok {
			if t, ok := m["type"].(string); ok && t != "message" {
				return true
			}
		}
	}
	return false
}

func messageText(m map[string]any) (string, bool) {
	switch c := m["content"].(type) {
	case string:
		return c, true
	case []any:
		var parts []string
		for _, p := range c {
			switch v := p.(type) {
			case string:
				parts = append(parts, v)
			case map[string]any:
				if t, ok := v["text"].(string); ok {
					parts = append(parts, t)
				}
			}
		}
		if len(parts) > 0 {
			return strings.Join(parts, "\n"), true
		}
	}
	return "", false
}

// applyProjection validates the proxy reply (same count, order, roles and
// tool ids) and writes back only the projected text leaves.
func applyProjection(p *projection, out []any) string {
	if len(out) != len(p.messages) {
		return "proxy response did not match the message count"
	}
	type update struct {
		t    *target
		text string
	}
	var updates []update
	for i, exp := range p.messages {
		want := exp.(map[string]any)
		got, ok := out[i].(map[string]any)
		if !ok || got["role"] != want["role"] || str(got["tool_call_id"]) != str(want["tool_call_id"]) {
			return "proxy response did not preserve message order, roles or tool ids"
		}
		text, ok := messageText(got)
		if !ok {
			return "proxy response missing text content"
		}
		t := p.targets[i]
		if t == nil {
			continue
		}
		if p.toolOnly && (jsTrim(text) == "" || jsLen(text) >= jsLen(t.get())) {
			continue
		}
		updates = append(updates, update{t, text})
	}
	for _, u := range updates {
		u.t.set(u.text)
	}
	return ""
}

func projectClaude(body map[string]any) *projection {
	msgs, ok := body["messages"].([]any)
	if !ok {
		return nil
	}
	p := &projection{}
	addContent := func(role string, obj map[string]any, key string, extra map[string]any) {
		switch c := obj[key].(type) {
		case string:
			p.add(role, &target{obj: obj, key: key}, extra)
		case []any:
			for _, b := range c {
				if blk, ok := b.(map[string]any); ok && blk["type"] == "text" {
					if _, ok := blk["text"].(string); ok {
						p.add(role, &target{obj: blk, key: "text"}, extra)
					}
				}
			}
		}
	}
	addContent("system", body, "system", nil)
	for _, it := range msgs {
		msg, ok := it.(map[string]any)
		if !ok {
			continue
		}
		role := str(msg["role"])
		blocks, _ := msg["content"].([]any)
		var calls []any
		for _, b := range blocks {
			if blk, ok := b.(map[string]any); ok && blk["type"] == "tool_use" {
				args := marshal(blk["input"])
				if blk["input"] == nil {
					args = []byte("{}")
				}
				calls = append(calls, map[string]any{"id": blk["id"], "type": "function",
					"function": map[string]any{"name": blk["name"], "arguments": string(args)}})
			}
		}
		if role == "assistant" && len(calls) > 0 {
			p.messages = append(p.messages, map[string]any{"role": "assistant", "content": "", "tool_calls": calls})
			p.targets = append(p.targets, nil)
		}
		addContent(role, msg, "content", nil)
		for _, b := range blocks {
			if blk, ok := b.(map[string]any); ok && blk["type"] == "tool_result" {
				addContent("tool", blk, "content", map[string]any{"tool_call_id": blk["tool_use_id"]})
			}
		}
	}
	return p
}

func projectResponses(body map[string]any) *projection {
	p := &projection{}
	if s := str(body["instructions"]); s != "" {
		// Context for the proxy; the instructions themselves stay as they are.
		p.messages = append(p.messages, map[string]any{"role": "system", "content": s})
		p.targets = append(p.targets, nil)
	}
	if s := str(body["input"]); jsTrim(s) != "" {
		p.add("user", &target{obj: body, key: "input"}, nil)
		return p
	}
	items, ok := body["input"].([]any)
	if !ok {
		return nil
	}
	for _, it := range items {
		m, ok := it.(map[string]any)
		if !ok {
			continue
		}
		role := str(m["role"])
		if role == "developer" {
			role = "system"
		}
		switch c := m["content"].(type) {
		case string:
			p.add(role, &target{obj: m, key: "content"}, nil)
		case []any:
			for _, part := range c {
				if pm, ok := part.(map[string]any); ok && (pm["type"] == "input_text" || pm["type"] == "output_text") {
					if _, ok := pm["text"].(string); ok {
						p.add(role, &target{obj: pm, key: "text"}, nil)
					}
				}
			}
		}
	}
	return p
}

// projectKiro projects the text of Kiro's conversationState.
func projectKiro(body map[string]any) *projection {
	state, ok := body["conversationState"].(map[string]any)
	if !ok {
		return nil
	}
	p := &projection{}
	add := func(role string, obj map[string]any, key string, extra map[string]any) {
		if _, ok := obj[key].(string); ok {
			p.add(role, &target{obj: obj, key: key}, extra)
		}
	}
	history, _ := state["history"].([]any)
	for _, it := range append(slices.Clone(history), state["currentMessage"]) {
		turn, _ := it.(map[string]any)
		if user, ok := turn["userInputMessage"].(map[string]any); ok {
			add("system", user, "systemInstruction", nil)
			add("user", user, "content", nil)
			ctx, _ := user["userInputMessageContext"].(map[string]any)
			results, _ := ctx["toolResults"].([]any)
			for _, r := range results {
				res, _ := r.(map[string]any)
				var extra map[string]any
				if id := str(res["toolUseId"]); id != "" {
					extra = map[string]any{"tool_call_id": id}
				}
				parts, _ := res["content"].([]any)
				for _, part := range parts {
					pm, _ := part.(map[string]any)
					add("tool", pm, "text", extra)
				}
			}
			continue
		}
		reply, _ := turn["assistantResponseMessage"].(map[string]any)
		uses, _ := reply["toolUses"].([]any)
		var calls []any
		for _, u := range uses {
			use, _ := u.(map[string]any)
			if str(use["toolUseId"]) == "" && str(use["name"]) == "" {
				continue
			}
			input := use["input"]
			if input == nil {
				input = map[string]any{}
			}
			calls = append(calls, map[string]any{"id": use["toolUseId"], "type": "function",
				"function": map[string]any{"name": str(use["name"]), "arguments": string(marshal(input))}})
		}
		var extra map[string]any
		if len(calls) > 0 {
			extra = map[string]any{"tool_calls": calls}
		}
		add("assistant", reply, "content", extra)
	}
	if len(p.messages) == 0 {
		return nil
	}
	return p
}

// projectToolOutputs projects plain-text tool outputs only (structured JSON
// payloads are left alone).
func projectToolOutputs(body map[string]any, format shared.Format) *projection {
	p := &projection{toolOnly: true}
	var visit func(t *target, v any, depth int)
	visit = func(t *target, v any, depth int) {
		if depth > 8 {
			return
		}
		switch val := v.(type) {
		case string:
			if jsTrim(val) == "" || json.Valid([]byte(val)) {
				return
			}
			p.add("tool", t, map[string]any{"tool_call_id": fmt.Sprintf("headroom-tool-%d", len(p.messages))})
		case []any:
			for i, e := range val {
				visit(&target{arr: val, idx: i}, e, depth+1)
			}
		case map[string]any:
			if ty, ok := val["type"].(string); ok && ty != "text" && ty != "input_text" {
				return
			}
			for _, f := range []string{"result", "output", "content", "text"} {
				if fv, ok := val[f]; ok {
					visit(&target{obj: val, key: f}, fv, depth+1)
				}
			}
		}
	}
	if format == shared.FormatGemini {
		contents, _ := body["contents"].([]any)
		for _, c := range contents {
			cm, _ := c.(map[string]any)
			parts, _ := cm["parts"].([]any)
			for _, part := range parts {
				pm, _ := part.(map[string]any)
				if fr, ok := pm["functionResponse"].(map[string]any); ok {
					visit(&target{obj: fr, key: "response"}, fr["response"], 0)
				}
			}
		}
		return p
	}
	items, _ := body["input"].([]any)
	for _, it := range items {
		if m, ok := it.(map[string]any); ok && m["type"] == "function_call_output" {
			visit(&target{obj: m, key: "output"}, m["output"], 0)
		}
	}
	return p
}
