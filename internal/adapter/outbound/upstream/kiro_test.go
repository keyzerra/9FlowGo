package upstream

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"hash/crc32"
	"io"
	"net/http"
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	builtin "github.com/keyzerra/9FlowGo/internal/adapter/outbound/catalog"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/translator"
	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/connection"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// kiroVolatile are the values that differ per run: the clock and the ids.
// Each replacement keeps the text valid JSON so frames stay comparable.
var kiroVolatile = []struct {
	re   *regexp.Regexp
	with string
}{
	{regexp.MustCompile(`Current time is [0-9T:.Z-]+`), "Current time is T"},
	{regexp.MustCompile(`"id":"chatcmpl-(cr-)?\d+"`), `"id":"chatcmpl-0"`},
	{regexp.MustCompile(`"created":\d+`), `"created":0`},
	{regexp.MustCompile(`call_\d+_\d+`), "call_0_0"},
}

func kiroNormalize(s string) string {
	for _, v := range kiroVolatile {
		s = v.re.ReplaceAllString(s, v.with)
	}
	return s
}

func kiroNormalizeAny(t *testing.T, v any) any {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out any
	if err := json.Unmarshal([]byte(kiroNormalize(string(b))), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

type kiroGolden struct {
	Payloads []struct {
		Src, Model, Cred, Session string
		Body, Want                map[string]any
	}
	Replay  []struct{ Body, Want map[string]any }
	Streams []struct {
		Frames []string
		Want   string
	}
	Gate []struct {
		Name         string
		Status       int
		Want         string
		Sent         int
		RetryContent *string `json:"retryContent"`
	}
	Models [][]any
	Effort []struct {
		Model  string
		Body   map[string]any
		Fields map[string]any
		Native bool
	}
	Budget []struct {
		Body    map[string]any
		Headers map[string]string
		Model   string
		Want    *int // null means "thinking off"
	}
	Specs []struct {
		Tools   []any
		Specs   []any
		NameMap [][]string `json:"nameMap"`
	}
	Canon []struct {
		In struct {
			History []any
			Current map[string]any
		}
		History []any
		Current map[string]any
		Repairs struct{ MissingResults, OrphanResults, InvalidToolUses int }
		Valid   bool
		Errors  []string
	}
	CR []struct {
		Payload, Want map[string]any
	} `json:"cr"`
}

func readKiroGolden(t *testing.T) kiroGolden {
	t.Helper()
	raw, err := os.ReadFile("testdata/kiro.json")
	if err != nil {
		t.Fatal(err)
	}
	var g kiroGolden
	if err := json.Unmarshal(raw, &g); err != nil {
		t.Fatal(err)
	}
	return g
}

// kiroTestCall builds the call the gateway would make.
func kiroTestCall(t *testing.T, session, cred string, body []byte) port.UpstreamCall {
	t.Helper()
	psd := map[string]any{"authMethod": "builder-id"}
	switch cred {
	case "social":
		psd["authMethod"] = "google"
	case "apikey":
		psd["authMethod"] = "api_key"
	case "arn":
		psd["authMethod"] = "idc"
		psd["profileArn"] = "arn:aws:codewhisperer:eu-central-1:1:profile/X"
	}
	raw, _ := json.Marshal(psd)
	return port.UpstreamCall{
		Provider: codeBuddyTestProvider(t, "kiro"), Secret: "tok", Bearer: true, Stream: true, Body: body,
		ConnectionID: "conn", ClientHeaders: map[string]string{"x-session-id": session},
		Options: map[string]string{connection.OAuthPSDOptionsKey: string(raw)},
	}
}

// TestKiroRequestMatchesJS compares the wire payload with the original's.
func TestKiroRequestMatchesJS(t *testing.T) {
	g := readKiroGolden(t)
	tr := translator.New()
	e := NewHTTPExecutorWithClient(&http.Client{})
	for _, c := range g.Payloads {
		ClearKiroSessionReplay()
		src := shared.FormatOpenAI
		if c.Src == "claude" {
			src = shared.FormatClaude
		}
		body, err := tr.TranslateRequest(src, shared.FormatKiro, c.Model, deepCopyV(c.Body).(map[string]any), true)
		if err != nil {
			t.Fatalf("%s/%s: %v", c.Src, c.Model, err)
		}
		raw, _ := json.Marshal(body)
		call := kiroTestCall(t, c.Session, c.Cred, raw)
		call.Model = c.Model
		call.ClientBody = deepCopyV(c.Body).(map[string]any)
		var sent map[string]any
		_ = json.Unmarshal(raw, &sent)
		payload, _, refusal := e.kiroPayload(call, sent)
		if refusal != nil {
			b, _ := io.ReadAll(refusal.Body)
			t.Fatalf("%s/%s refused: %s", c.Src, c.Model, b)
		}
		got, want := kiroNormalizeAny(t, payload), kiroNormalizeAny(t, c.Want)
		if !reflect.DeepEqual(got, want) {
			a, _ := json.Marshal(got)
			b, _ := json.Marshal(want)
			t.Errorf("%s/%s/%s\n got %s\nwant %s", c.Src, c.Model, c.Cred, a, b)
		}
	}
}

// TestKiroSessionReplayMatchesJS covers the frozen first message.
func TestKiroSessionReplayMatchesJS(t *testing.T) {
	g := readKiroGolden(t)
	ClearKiroSessionReplay()
	tr := translator.New()
	e := NewHTTPExecutorWithClient(&http.Client{})
	for i, c := range g.Replay {
		body, err := tr.TranslateRequest(shared.FormatOpenAI, shared.FormatKiro, "claude-sonnet-4.5", deepCopyV(c.Body).(map[string]any), true)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(body)
		call := kiroTestCall(t, "replay1", "oauth", raw)
		call.Model = "claude-sonnet-4.5"
		call.ClientBody = deepCopyV(c.Body).(map[string]any)
		var sent map[string]any
		_ = json.Unmarshal(raw, &sent)
		payload, _, refusal := e.kiroPayload(call, sent)
		if refusal != nil {
			t.Fatalf("replay %d refused", i)
		}
		if got, want := kiroNormalizeAny(t, payload), kiroNormalizeAny(t, c.Want); !reflect.DeepEqual(got, want) {
			a, _ := json.Marshal(got)
			b, _ := json.Marshal(want)
			t.Errorf("replay %d\n got %s\nwant %s", i, a, b)
		}
	}
}

// TestKiroStreamMatchesJS feeds recorded EventStream frames through the transform.
func TestKiroStreamMatchesJS(t *testing.T) {
	g := readKiroGolden(t)
	e := NewHTTPExecutorWithClient(&http.Client{})
	for i, c := range g.Streams {
		var frames []byte
		for _, f := range c.Frames {
			b, err := base64.StdEncoding.DecodeString(f)
			if err != nil {
				t.Fatal(err)
			}
			frames = append(frames, b...)
		}
		body := e.kiroStreamBody(io.NopCloser(strings.NewReader(string(frames))), "claude-sonnet-4.5", nil)
		out, _ := io.ReadAll(body)
		// Compare decoded frames: Go sorts a map's keys, JS keeps insertion order.
		got, want := kiroFrames(kiroNormalize(string(out))), kiroFrames(kiroNormalize(c.Want))
		if !reflect.DeepEqual(got, want) {
			t.Errorf("stream %d\n got %s\nwant %s", i, kiroNormalize(string(out)), kiroNormalize(c.Want))
		}
	}
}

// TestKiroIntegrityGateMatchesJS drives the gate with queued answers.
func TestKiroIntegrityGateMatchesJS(t *testing.T) {
	g := readKiroGolden(t)
	text := func(s string) []byte { return kiroTestFrame(t, "assistantResponseEvent", map[string]any{"content": s}) }
	stop := func(reason string) []byte {
		return kiroTestFrame(t, "messageStopEvent", map[string]any{"stopReason": reason})
	}
	answers := map[string][][]byte{
		"complete":           {append(text("done"), stop("end_turn")...)},
		"ellipsis-then-good": {append(text("..."), stop("end_turn")...), append(text("real answer"), stop("end_turn")...)},
		"ellipsis-twice":     {append(text("..."), stop("end_turn")...), append(text("…"), stop("end_turn")...)},
		"bad-tool": {append(kiroTestFrame(t, "toolUseEvent", map[string]any{"toolUseId": "t", "name": "tool_call", "input": map[string]any{}}), stop("tool_use")...),
			append(text("after repair"), stop("end_turn")...)},
		"terminal-refusal": {append(text("x"), kiroTestFrame(t, "metadataEvent", map[string]any{"stopReason": "refusal"})...)},
		"upstream-error":   {kiroTestFrameHeaders(t, map[string]string{":message-type": "exception"}, map[string]any{"message": "nope"})},
		"short-final": {append(text("Next I will verify the deployment"), stop("end_turn")...),
			append(text("verified: all green"), stop("end_turn")...)},
	}
	statuses := map[string][]int{"retry-http-error": {200, 429}}

	tr := translator.New()
	for _, c := range g.Gate {
		queued := answers[c.Name]
		if c.Name == "retry-http-error" {
			queued = [][]byte{append(text("..."), stop("end_turn")...), []byte("limit")}
		}
		if queued == nil {
			t.Fatalf("missing gate inputs for %s", c.Name)
		}
		attempt := 0
		var retrySent map[string]any
		e := NewHTTPExecutorWithClient(&http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
			b, _ := io.ReadAll(r.Body)
			if attempt == 1 {
				_ = json.Unmarshal(b, &retrySent)
			}
			status := 200
			if list := statuses[c.Name]; attempt < len(list) {
				status = list[attempt]
			}
			// The JS mock throws when fallback exhausts its queue. Never
			// replay a previous error body as an HTTP 200 EventStream.
			if attempt >= len(queued) {
				return nil, errors.New("no answer queued")
			}
			payload := queued[attempt]
			attempt++
			return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(string(payload)))}, nil
		})})
		body, err := tr.TranslateRequest(shared.FormatOpenAI, shared.FormatKiro, "claude-sonnet-4.5",
			map[string]any{"messages": []any{map[string]any{"role": "user", "content": "q"}}}, true)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(body)
		call := kiroTestCall(t, "gate", "oauth", raw)
		call.Model = "claude-sonnet-4.5"
		ClearKiroSessionReplay()
		resp, out := agDo(t, e, call)
		if resp.Status != c.Status {
			t.Errorf("gate %s: status %d want %d", c.Name, resp.Status, c.Status)
		}
		got, want := kiroGateFrames(kiroNormalize(out)), kiroGateFrames(kiroNormalize(c.Want))
		if !reflect.DeepEqual(got, want) {
			t.Errorf("gate %s\n got %v\nwant %v", c.Name, got, want)
		}
		if c.RetryContent != nil && *c.RetryContent != "" {
			instruction := (*c.RetryContent)[strings.LastIndex(*c.RetryContent, "\n\n")+2:]
			if sentContent := jsString(asMapAny(asMapAny(asMapAny(retrySent["conversationState"])["currentMessage"])["userInputMessage"])["content"]); !strings.HasSuffix(sentContent, instruction) {
				t.Errorf("gate %s retry content %q want suffix %q", c.Name, sentContent, instruction)
			}
		}
	}
}

// kiroFrames decodes every line, heartbeats included (their position is
// deterministic in the transform).
func kiroFrames(s string) []any {
	var out []any
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		data, ok := strings.CutPrefix(line, "data:")
		if !ok {
			out = append(out, line)
			continue
		}
		var v any
		if json.Unmarshal([]byte(strings.TrimSpace(data)), &v) != nil {
			v = line
		}
		out = append(out, v)
	}
	return out
}

// kiroGateFrames drops the heartbeats, which are timing-dependent.
func kiroGateFrames(s string) []any {
	var out []any
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, ":") {
			continue
		}
		data := strings.TrimPrefix(line, "data:")
		var v any
		if json.Unmarshal([]byte(strings.TrimSpace(data)), &v) != nil {
			v = line
		}
		out = append(out, v)
	}
	return out
}

func kiroTestFrame(t *testing.T, eventType string, payload map[string]any) []byte {
	return kiroTestFrameHeaders(t, map[string]string{":event-type": eventType}, payload)
}

// kiroTestFrameHeaders builds one AWS EventStream frame.
func kiroTestFrameHeaders(t *testing.T, headers map[string]string, payload map[string]any) []byte {
	t.Helper()
	var h []byte
	for name, value := range headers {
		h = append(h, byte(len(name)))
		h = append(h, name...)
		h = append(h, 7, byte(len(value)>>8), byte(len(value)))
		h = append(h, value...)
	}
	body, _ := json.Marshal(payload)
	total := 12 + len(h) + len(body) + 4
	frame := make([]byte, total)
	putU32(frame[0:], uint32(total))
	putU32(frame[4:], uint32(len(h)))
	putU32(frame[8:], crc32IEEE(frame[:8]))
	copy(frame[12:], h)
	copy(frame[12+len(h):], body)
	putU32(frame[total-4:], crc32IEEE(frame[:total-4]))
	return frame
}

// TestKiroHelpersMatchJS covers the pure halves of kiroConstants.js.
func TestKiroHelpersMatchJS(t *testing.T) {
	g := readKiroGolden(t)
	for _, c := range g.Models {
		model := c[0].(string)
		upstream, agentic, thinking := translator.ResolveKiroModel(model)
		resolved, _ := json.Marshal(map[string]any{"upstream": upstream, "agentic": agentic, "thinking": thinking})
		var want, got map[string]any
		_ = json.Unmarshal([]byte(c[2].(string)), &want)
		_ = json.Unmarshal(resolved, &got)
		if translator.NormalizeKiroUpstreamModelID(model) != c[1].(string) || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %s / %v want %s / %v", model, translator.NormalizeKiroUpstreamModelID(model), got, c[1], want)
		}
		path := ""
		if c[3] != nil {
			path = c[3].(string)
		}
		if translator.ResolveKiroEffortPath(model) != path {
			t.Errorf("%s effort path %q want %q", model, translator.ResolveKiroEffortPath(model), path)
		}
	}
	for _, c := range g.Effort {
		fields := translator.BuildKiroEffortFields(c.Body, c.Model)
		if !reflect.DeepEqual(kiroNormalizeAny(t, fields), kiroNormalizeAny(t, c.Fields)) ||
			translator.UsesKiroNativeGptEffort(c.Body, c.Model) != c.Native {
			a, _ := json.Marshal(fields)
			b, _ := json.Marshal(c.Fields)
			t.Errorf("%s %v: %s want %s", c.Model, c.Body, a, b)
		}
	}
	for _, c := range g.Budget {
		want := -1
		if c.Want != nil {
			want = *c.Want
		}
		if got := translator.ResolveKiroThinkingBudget(c.Body, c.Headers, c.Model); got != want {
			t.Errorf("budget %v %v %s: %d want %d", c.Body, c.Headers, c.Model, got, want)
		}
	}
}

// TestKiroConversationMatchesJS covers tool specs and canonicalization.
func TestKiroConversationMatchesJS(t *testing.T) {
	g := readKiroGolden(t)
	for i, c := range g.Specs {
		specs, nameMap := translator.NormalizeKiroToolSpecs(c.Tools)
		want := map[string]string{}
		for _, pair := range c.NameMap {
			want[pair[0]] = pair[1]
		}
		if !reflect.DeepEqual(kiroNormalizeAny(t, specs), kiroNormalizeAny(t, c.Specs)) || !reflect.DeepEqual(nameMap, want) {
			a, _ := json.Marshal(specs)
			b, _ := json.Marshal(c.Specs)
			t.Errorf("specs %d\n got %s %v\nwant %s %v", i, a, nameMap, b, want)
		}
	}
	specs, nameMap := translator.NormalizeKiroToolSpecs([]any{map[string]any{"name": "read",
		"parameters": map[string]any{"type": "object", "properties": map[string]any{"p": map[string]any{"type": "number"}}}}})
	for i, c := range g.Canon {
		got := translator.CanonicalizeKiroConversation(deepCopyV(c.In.History).([]any),
			asMapAny(deepCopyV(c.In.Current)), "M", specs, nameMap)
		gotRepairs := map[string]int{"missingResults": got.Repairs.MissingResults,
			"orphanResults": got.Repairs.OrphanResults, "invalidToolUses": got.Repairs.InvalidToolUses}
		wantRepairs := map[string]int{"missingResults": c.Repairs.MissingResults,
			"orphanResults": c.Repairs.OrphanResults, "invalidToolUses": c.Repairs.InvalidToolUses}
		if !reflect.DeepEqual(kiroNormalizeAny(t, got.History), kiroNormalizeAny(t, c.History)) ||
			!reflect.DeepEqual(kiroNormalizeAny(t, got.Current), kiroNormalizeAny(t, c.Current)) ||
			got.Valid() != c.Valid || !reflect.DeepEqual(gotRepairs, wantRepairs) {
			a, _ := json.Marshal(map[string]any{"history": got.History, "current": got.Current, "repairs": gotRepairs, "valid": got.Valid()})
			b, _ := json.Marshal(map[string]any{"history": c.History, "current": c.Current, "repairs": wantRepairs, "valid": c.Valid})
			t.Errorf("canon %d\n got %s\nwant %s", i, a, b)
		}
	}
}

// TestKiroCreateResponseMatchesJS covers the /v1/responses body.
func TestKiroCreateResponseMatchesJS(t *testing.T) {
	g := readKiroGolden(t)
	for i, c := range g.CR {
		got := kiroCreateResponseBody(c.Payload, "arn:x", "claude-sonnet-4.5")
		if !reflect.DeepEqual(kiroNormalizeAny(t, got), kiroNormalizeAny(t, c.Want)) {
			a, _ := json.Marshal(got)
			b, _ := json.Marshal(c.Want)
			t.Errorf("createResponse %d\n got %s\nwant %s", i, a, b)
		}
	}
	if u := kiroCreateResponseURL("eu-central-1"); u != "https://runtime.eu-central-1.kiro.dev/v1/responses" {
		t.Errorf("url %s", u)
	}
	for _, bad := range []string{"", "us-west-2", "../evil", "US-EAST-1"} {
		if u := kiroCreateResponseURL(bad); u != "https://runtime.us-east-1.kiro.dev/v1/responses" {
			t.Errorf("region %q leaked into %s", bad, u)
		}
	}
}

// TestKiroEndpointsAndHeaders covers the surface order and the auth headers.
func TestKiroEndpointsAndHeaders(t *testing.T) {
	call := kiroTestCall(t, "s", "oauth", nil)
	want := []string{builtin.KiroQHost + builtin.KiroChatPath, builtin.KiroCWHost + builtin.KiroChatPath, builtin.KiroRuntimeHost + builtin.KiroChatPath}
	if got := kiroEndpoints(call); !reflect.DeepEqual(got, want) {
		t.Errorf("endpoints %v want %v", got, want)
	}
	// A covered region is spliced in; an unknown one never reaches the host.
	regional := kiroTestCall(t, "s", "arn", nil)
	regionPSD, _ := json.Marshal(map[string]any{"authMethod": "idc", "region": "eu-central-1"})
	regional.Options[connection.OAuthPSDOptionsKey] = string(regionPSD)
	if got := kiroEndpoints(regional); got[0] != "https://q.eu-central-1.amazonaws.com"+builtin.KiroChatPath ||
		got[1] != builtin.KiroCWHost+builtin.KiroChatPath {
		t.Errorf("regional %v", got)
	}
	psd, _ := json.Marshal(map[string]any{"authMethod": "idc", "region": "../evil"})
	evil := kiroTestCall(t, "s", "oauth", nil)
	evil.Options[connection.OAuthPSDOptionsKey] = string(psd)
	for _, u := range kiroEndpoints(evil) {
		if strings.Contains(u, "evil") {
			t.Fatalf("region leaked: %s", u)
		}
	}

	for _, c := range []struct{ cred, auth, tokenType string }{
		{"oauth", "Bearer tok", ""}, {"apikey", "Bearer tok", "API_KEY"},
	} {
		req, _ := http.NewRequest(http.MethodPost, builtin.KiroCWHost+builtin.KiroChatPath, nil)
		kiroRequestHeaders(req, kiroTestCall(t, "s", c.cred, nil))
		if req.Header.Get("Authorization") != c.auth || req.Header.Get("TokenType") != c.tokenType ||
			req.Header.Get("X-Amz-Target") != kiroTarget || !strings.Contains(req.Header.Get("User-Agent"), "KiroIDE-"+kiroIDEVersion) {
			t.Errorf("%s headers %v", c.cred, req.Header)
		}
	}
	req, _ := http.NewRequest(http.MethodPost, builtin.KiroRuntimeHost+builtin.KiroChatPath, nil)
	kiroRequestHeaders(req, kiroTestCall(t, "s", "oauth", nil))
	if req.Header.Get("X-Amz-Target") != "" {
		t.Error("kiro.dev must not carry X-Amz-Target")
	}
}

// TestKiroListModels covers the live catalog.
func TestKiroListModels(t *testing.T) {
	e := NewHTTPExecutorWithClient(&http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		if !strings.HasPrefix(r.URL.String(), "https://q.eu-central-1.amazonaws.com/ListAvailableModels?origin=AI_EDITOR&profileArn=") {
			t.Errorf("url %s", r.URL)
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(
			`{"models":[{"modelId":"auto","modelName":"Auto","rateMultiplier":1},{"modelId":"claude-x","modelName":"X","rateMultiplier":2.4,"tokenLimits":{"maxInputTokens":300}}]}`))}, nil
	})})
	call := kiroTestCall(t, "s", "arn", nil)
	call.Action = port.ActionListModels
	_, out := agDo(t, e, call)
	var list struct {
		Data []struct{ ID, Name string }
	}
	if json.Unmarshal([]byte(out), &list) != nil || len(list.Data) != 6 ||
		list.Data[0].ID != "auto" || list.Data[0].Name != "Kiro Auto" ||
		list.Data[2].ID != "claude-x" || list.Data[2].Name != "Kiro X (2.4x credit)" ||
		list.Data[5].ID != "claude-x-thinking-agentic" {
		t.Fatalf("models %s", out)
	}
}

func TestKiroRefusesUnshippableConversation(t *testing.T) {
	e := NewHTTPExecutorWithClient(&http.Client{})
	call := kiroTestCall(t, "s", "oauth", []byte(`{"conversationState":{"currentMessage":{},"history":[]}}`))
	var body map[string]any
	_ = json.Unmarshal(call.Body, &body)
	ClearKiroSessionReplay()
	if _, _, refusal := e.kiroPayload(call, body); refusal != nil {
		t.Fatalf("an empty current message is filled in, not refused: %d", refusal.Status)
	}
	_ = time.Now
}

func putU32(b []byte, v uint32) { binary.BigEndian.PutUint32(b, v) }

func crc32IEEE(b []byte) uint32 { return crc32.ChecksumIEEE(b) }

// Unlike the exhausted JS queue, every endpoint returns an HTTP response.
func TestKiroIntegrityRetryHTTPError(t *testing.T) {
	for _, tc := range []struct {
		status        int
		body, message string
	}{
		{429, "limit", "limit"},
		{400, "", "Kiro integrity retry failed with HTTP 400"},
		{503, strings.Repeat("x", 5000), strings.Repeat("x", 4096)},
	} {
		initial := append(kiroTestFrame(t, "assistantResponseEvent", map[string]any{"content": "..."}), kiroTestFrame(t, "messageStopEvent", map[string]any{"stopReason": "end_turn"})...)
		e := NewHTTPExecutorWithClient(&http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
			r.Body.Close()
			return &http.Response{StatusCode: tc.status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
		})})
		call := kiroTestCall(t, "gate-http", "oauth", nil)
		stream := e.kiroIntegrityGate(t.Context(), call, map[string]any{}, map[string]any{"model": "claude-sonnet-4.5"}, &http.Response{Body: io.NopCloser(strings.NewReader(string(initial)))})
		raw, err := io.ReadAll(stream)
		stream.Close()
		if err != nil {
			t.Fatal(err)
		}
		want := []any{map[string]any{"error": map[string]any{"code": "kiro_integrity_retry_upstream_error", "type": "upstream_error", "message": tc.message, "details": map[string]any{"status": float64(tc.status)}}}, "data: [DONE]"}
		if got := kiroGateFrames(string(raw)); !reflect.DeepEqual(got, want) {
			t.Errorf("HTTP %d: got %v", tc.status, got)
		}
	}
}
