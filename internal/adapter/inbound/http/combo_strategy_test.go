package http_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"

	catalogadapter "github.com/keyzerra/9FlowGo/internal/adapter/outbound/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// comboLab is a harness whose upstream answers by model name and records the
// order of calls:
//
//	bad*  400, down* 500, zero* an empty 200, anything else "pong"
//
// Its decision model picks what the prompt says: "PICK=<model>@<confidence>".
type comboLab struct {
	*harness
	key    string
	mu     sync.Mutex
	calls  []string
	asked  int
	bodies map[string]map[string]any
}

func newComboLab(t *testing.T) *comboLab {
	l := &comboLab{bodies: map[string]map[string]any{}}
	pick := regexp.MustCompile(`PICK=(\S+?)@([\d.]+)`)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		model, _ := body["model"].(string)
		w.Header().Set("Content-Type", "application/json")
		l.mu.Lock()
		defer l.mu.Unlock()
		if strings.HasSuffix(r.URL.Path, "/systemone") {
			l.asked++
			route := map[string]any{"choice": ""}
			if m := pick.FindStringSubmatch(body["state"].(string)); m != nil {
				c, _ := strconv.ParseFloat(m[2], 64)
				route = map[string]any{"choice": m[1], "confidence": c, "probabilities": map[string]any{"up/a": 0.1, "up/b": 0.2, "up/c": 0.3}}
			}
			json.NewEncoder(w).Encode(map[string]any{"answers": map[string]any{"route": route}})
			return
		}
		l.calls = append(l.calls, model)
		l.bodies[model] = body
		text, finish := any("pong"), any("stop")
		switch {
		case strings.HasPrefix(model, "bad"):
			w.WriteHeader(400)
			io.WriteString(w, `{"error":{"message":"bad param"}}`)
			return
		case strings.HasPrefix(model, "down"):
			w.WriteHeader(500)
			io.WriteString(w, `{"error":{"message":"boom"}}`)
			return
		case strings.HasPrefix(model, "zero"):
			text, finish = "", nil
		}
		json.NewEncoder(w).Encode(map[string]any{"id": "x", "object": "chat.completion", "model": model,
			"choices": []any{map[string]any{"index": 0, "message": map[string]any{"role": "assistant", "content": text}, "finish_reason": finish}}})
	}))
	t.Cleanup(up.Close)
	l.harness = newHarnessWith(t, catalogadapter.NewStatic([]catalog.Provider{
		{ID: "opencode", Alias: "oc", Format: shared.FormatOpenAI, NoAuth: true, BaseURL: up.URL + "/v1/chat/completions",
			SystemOneURL: up.URL + "/systemone", Models: []catalog.Model{{ID: "jev-1.13-free", Kind: catalog.KindSystemOne}}},
	}))
	l.key = l.simpleSetup(up.URL)
	return l
}

func (l *comboLab) combo(name string, models ...string) string {
	return l.mustAdmin("POST", "/api/combos", map[string]any{"name": name, "models": models}, 201)["id"].(string)
}

// strategies saves settings.comboStrategies the way the dashboard does.
func (l *comboLab) strategies(m map[string]any) {
	l.mustAdmin("PATCH", "/api/settings", map[string]any{"comboStrategies": m}, 200)
}

// ask sends content and returns the status, the body and the models called.
func (l *comboLab) ask(model string, content any, session string, extra map[string]any) (int, string, []string) {
	l.t.Helper()
	l.mu.Lock()
	l.calls = nil
	l.mu.Unlock()
	body := map[string]any{"model": model, "messages": []any{map[string]any{"role": "user", "content": content}}}
	for k, v := range extra {
		body[k] = v
	}
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest("POST", l.srv.URL+"/v1/chat/completions", strings.NewReader(string(b)))
	req.Header.Set("Authorization", "Bearer "+l.key)
	if session != "" {
		req.Header.Set("X-Session-Id", session)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		l.t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	l.mu.Lock()
	defer l.mu.Unlock()
	return resp.StatusCode, string(out), append([]string{}, l.calls...)
}

func (l *comboLab) wantCalls(what string, got []string, want ...string) {
	l.t.Helper()
	if !reflect.DeepEqual(got, want) {
		l.t.Fatalf("%s: called %v, want %v", what, got, want)
	}
}

func TestSmartComboStrategies(t *testing.T) {
	l := newComboLab(t)
	for _, n := range []string{"auto", "strict", "turn", "half"} {
		l.combo(n, "up/a", "up/b", "up/c")
	}
	l.combo("flaky", "up/down1", "up/b", "up/c")
	in := map[string]any{
		"auto":   map[string]any{"fallbackStrategy": "smart"}, // no router model: the built-in one
		"strict": map[string]any{"fallbackStrategy": "smart", "smartPolicy": "strict", "sessionSticky": true},
		"turn":   map[string]any{"fallbackStrategy": "smart", "smartPolicy": "per-turn", "sessionSticky": false},
		"half":   map[string]any{"fallbackStrategy": "smart", "smartPolicy": "custom", "confidenceThreshold": 0.5},
		"flaky":  map[string]any{"fallbackStrategy": "smart"},
	}
	l.strategies(in)
	if got := l.mustAdmin("GET", "/api/settings", nil, 200)["comboStrategies"]; !reflect.DeepEqual(got, any(in)) {
		t.Fatalf("comboStrategies = %v", got)
	}

	for _, c := range []struct{ combo, prompt, session, want string }{
		{"auto", "PICK=up/b@0.95", "s", "b"},
		{"auto", "PICK=up/c@0.6", "s", "b"}, // not sure enough to leave b
		{"auto", "PICK=up/c@0.9", "s", "c"},
		{"auto", "no idea", "s", "c"},
		{"auto", "PICK=up/c@0.6", "new", "a"}, // below the threshold: declared order
		{"strict", "PICK=up/b@0.95", "s", "b"},
		{"strict", "PICK=up/c@0.99", "s", "b"},
		{"turn", "PICK=up/b@0.95", "s", "b"},
		{"turn", "no idea", "s", "a"},
		{"half", "PICK=up/c@0.6", "s", "c"},
	} {
		_, _, got := l.ask(c.combo, c.prompt, c.session, nil)
		l.wantCalls(c.combo+" "+c.prompt, got, c.want)
	}
	if l.asked != 9 {
		t.Fatalf("router asked %d times, want 9 (strict asks once per session)", l.asked)
	}

	// The rest follows the router's probabilities, and a session leaves a
	// model that failed.
	_, _, got := l.ask("flaky", "PICK=up/down1@0.9", "s", nil)
	l.wantCalls("failing pick", got, "down1", "c")
	_, _, got = l.ask("flaky", "no idea", "s", nil)
	if got[len(got)-1] == "down1" {
		t.Fatalf("session kept the failed model: %v", got)
	}
}

func TestComboFailures(t *testing.T) {
	l := newComboLab(t)
	l.combo("first400", "up/down1", "up/bad1", "up/bad2")
	l.combo("mixed", "up/bad3", "up/down3")
	l.combo("zero", "up/zero1", "up/b")
	l.combo("empty")
	l.combo("ghost", "nosuch/x", "up/b")

	// The member that refused the request itself names the real cause.
	for _, n := range []string{"first400", "mixed"} {
		if st, b, _ := l.ask(n, "x", "", nil); st != 400 || !strings.Contains(b, "bad param") {
			t.Fatalf("%s: %d %s", n, st, b)
		}
	}
	_, _, got := l.ask("zero", "x", "", nil)
	l.wantCalls("empty JSON answer", got, "zero1", "b")
	_, _, got = l.ask("ghost", "x", "", nil)
	l.wantCalls("unknown provider", got, "b")
	if st, b, _ := l.ask("empty", "x", "", nil); st != 400 {
		t.Fatalf("empty combo: %d %s", st, b)
	}
}

func TestFusionDegradesGracefully(t *testing.T) {
	l := newComboLab(t)
	l.combo("one", "up/a")
	l.combo("half", "up/down1", "up/b")
	l.combo("none", "up/down2", "up/down3")
	l.combo("judge", "up/a", "up/b")
	fusion := map[string]any{"fallbackStrategy": "fusion"}
	in := map[string]any{"one": fusion, "half": fusion, "none": fusion,
		"judge": map[string]any{"fallbackStrategy": "fusion", "judgeModel": "up/j", "fusionTuning": map[string]any{"minPanel": float64(2)}}}
	l.strategies(in)
	if got := l.mustAdmin("GET", "/api/settings", nil, 200)["comboStrategies"]; !reflect.DeepEqual(got, any(in)) {
		t.Fatalf("comboStrategies = %v", got)
	}
	tools := map[string]any{"tools": []any{map[string]any{"type": "function", "function": map[string]any{"name": "f", "parameters": map[string]any{"type": "object"}}}}}

	_, _, got := l.ask("one", "x", "", tools)
	l.wantCalls("single panel", got, "a")
	if l.bodies["a"]["tools"] == nil {
		t.Fatal("a single-model fusion must pass the request on as is")
	}
	// One answer: that model gets the client's own request, tools included.
	_, _, got = l.ask("half", "x", "", tools)
	if got[len(got)-1] != "b" || len(got) != 3 || l.bodies["b"]["tools"] == nil {
		t.Fatalf("one answer: %v %v", got, l.bodies["b"])
	}
	if st, b, _ := l.ask("none", "x", "", nil); st != 503 || !strings.Contains(b, "All fusion panel models failed") {
		t.Fatalf("no answer: %d %s", st, b)
	}
	if _, _, got = l.ask("judge", "x", "", nil); got[len(got)-1] != "j" {
		t.Fatalf("judge: %v", got)
	}
	if msgs := l.bodies["j"]["messages"].([]any); len(msgs) != 2 {
		t.Fatalf("the judge's directive must be its own turn: %v", msgs)
	}
}

func TestVisionAdapter(t *testing.T) {
	l := newComboLab(t)
	image := []any{map[string]any{"type": "text", "text": "see"}, map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:image/png;base64,AA"}}}
	pools := func(vision, pdf map[string]any) {
		off := map[string]any{"enabled": false, "models": []string{}}
		l.mustAdmin("PATCH", "/api/settings", map[string]any{"capacityAdapter": map[string]any{"vision": vision, "pdf": pdf, "audioInput": off, "videoInput": off}}, 200)
	}
	off := map[string]any{"enabled": false, "models": []string{}}
	on := func(rr bool, models ...string) map[string]any {
		return map[string]any{"enabled": true, "roundRobin": rr, "models": models}
	}
	l.combo("inner", "up/blind1", "up/down-vl")
	l.combo("outer", "inner", "up/blind2", "up/eye-vl")
	l.combo("blind", "up/blind1", "up/blind2")

	// Nested last resorts wait for the outer combo's capable members.
	pools(off, off)
	_, _, got := l.ask("outer", image, "", nil)
	l.wantCalls("nested", got, "down-vl", "eye-vl")

	pools(on(false, "up/blind3", "up/x-vl"), off)
	_, _, got = l.ask("up/blind1", image, "", nil)
	l.wantCalls("single model", got, "x-vl")
	_, _, got = l.ask("blind", image, "", nil)
	l.wantCalls("combo", got, "x-vl")
	_, _, got = l.ask("blind", "text only", "", nil)
	l.wantCalls("text", got, "blind1")

	// Any enabled pool may help, whatever capability it was set up for.
	pools(off, on(false, "up/x-vl"))
	_, _, got = l.ask("up/blind1", image, "", nil)
	l.wantCalls("pdf pool", got, "x-vl")

	pools(on(true, "up/x-vl", "up/y-vl"), off)
	_, _, got = l.ask("up/blind1", image, "", nil)
	l.wantCalls("round-robin 1", got, "x-vl")
	_, _, got = l.ask("up/blind1", image, "", nil)
	l.wantCalls("round-robin 2", got, "y-vl")
}
