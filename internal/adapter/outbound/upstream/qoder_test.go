package upstream

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	builtin "github.com/keyzerra/9FlowGo/internal/adapter/outbound/catalog"
	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/connection"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func qoderReply(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(body))}
}

func qoderDecode(t *testing.T, enc []byte) map[string]any {
	t.Helper()
	b := []byte(string(enc))
	for i, c := range b {
		b[i] = qoderStd[strings.IndexByte(qoderCustom, c)]
	}
	a := len(b) / 3
	plain, err := base64.StdEncoding.DecodeString(string(b[len(b)-a:]) + string(b[a:len(b)-a]) + string(b[:a]))
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]any
	if err := json.Unmarshal(plain, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// checkCosy verifies the parts of the signature that can be recomputed.
func checkCosy(t *testing.T, r *http.Request, body []byte, signed string) {
	t.Helper()
	payload, sig, _ := strings.Cut(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer COSY."), ".")
	path := strings.TrimPrefix(r.URL.Path, "/algo")
	if sig != qoderSignature(payload, r.Header.Get("Cosy-Key"), r.Header.Get("Cosy-Date"), []byte(signed), path) ||
		r.Header.Get("Cosy-Bodyhash") != md5Hex(body) || r.Header.Get("Cosy-Sigpath") != path || r.Header.Get("Accept-Encoding") != "identity" {
		t.Errorf("bad signature on %s", r.URL)
	}
}

func qoderCall(t *testing.T, provider, model, user string, body any) port.UpstreamCall {
	psd, _ := json.Marshal(map[string]any{"userId": user})
	raw, _ := json.Marshal(body)
	return port.UpstreamCall{Provider: codeBuddyTestProvider(t, provider), Model: model, Secret: "dt-1", Bearer: true, Stream: true,
		Body: raw, Options: map[string]string{connection.OAuthPSDOptionsKey: string(psd)}}
}

const qoderTestCatalog = `{"chat":[{"key":"auto","source":"s","is_reasoning":true,"max_input_tokens":1000,"max_output_tokens":5000,"display_name":"Auto","context_config":[{"tokenCount":"200K","isDefault":true},{"token_count":1000000},{"max_input_tokens":"400K","name":"mid"}]},{"key":"lite","enable":false}]}`

// testdata/qoder.json was produced by 9router's own executor on a fake
// network; §c*n§ stands for n times c.
func TestQoderMatchesJS(t *testing.T) {
	raw, err := os.ReadFile("testdata/qoder.json")
	if err != nil {
		t.Fatal(err)
	}
	raw = regexp.MustCompile(`§[^*]+\*\d+§`).ReplaceAllFunc(raw, func(m []byte) []byte {
		c, n, _ := strings.Cut(strings.Trim(string(m), "§"), "*")
		k, _ := strconv.Atoi(n)
		return bytes.Repeat([]byte(c), k)
	})
	var g struct {
		Requests []any
		Bodies   []struct {
			Provider, Model, User string
			Uploads               bool
			Index, Status         int
			Payload               map[string]any
		}
		Streams []struct {
			In     string
			Status int
			Text   string
		}
		Encode [][2]string
		Queue  []struct {
			In, ModelKey, QueueType string
			Delay                   int64
		}
		Status []struct {
			In     string
			Queued *bool
			Delay  int64
		}
		Tiers []struct {
			Config    map[string]any
			Mode      string
			Len, Want int
		}
		Machine, Signature, AES string
		Models                  []map[string]any
	}
	if err := json.Unmarshal(raw, &g); err != nil {
		t.Fatal(err)
	}
	var stream, catalog string
	var uploads bool
	var sent map[string]any
	e := NewHTTPExecutorWithClient(&http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		var body []byte
		if r.Body != nil {
			body, _ = io.ReadAll(r.Body)
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/model/list"):
			checkCosy(t, r, nil, "")
			return qoderReply(200, catalog), nil
		case strings.HasSuffix(r.URL.Path, "/image/upload"):
			checkCosy(t, r, body, strconv.Itoa(len(body)))
			if uploads {
				return qoderReply(200, `{"result":{"imageUrl":"https://oss/i.png"}}`), nil
			}
			return qoderReply(500, "x"), nil
		case strings.HasSuffix(r.URL.Path, "/agent_chat_generation"):
			checkCosy(t, r, body, string(body))
			sent = qoderDecode(t, body)
			return qoderReply(200, stream), nil
		case strings.HasSuffix(r.URL.Path, "/jobToken/exchange"):
			return qoderReply(200, `{"token":"jt-1","expires_in":86400000}`), nil
		case strings.HasSuffix(r.URL.Path, "/userinfo"):
			return qoderReply(200, `{"id":"pu"}`), nil
		}
		return nil, errors.New("unexpected " + r.URL.String())
	})})

	catalog = qoderTestCatalog
	stream = g.Streams[0].In
	for _, c := range g.Bodies {
		uploads, sent = c.Uploads, nil
		resp, _ := agDo(t, e, qoderCall(t, c.Provider, c.Model, c.User, g.Requests[c.Index]))
		if sent != nil {
			sent["same"] = sent["request_set_id"] == sent["chat_record_id"]
			for _, k := range []string{"request_id", "request_set_id", "chat_record_id"} {
				delete(sent, k)
			}
			delete(sent["business"].(map[string]any), "id")
			delete(sent["business"].(map[string]any), "begin_at")
		}
		if resp.Status != c.Status || !reflect.DeepEqual(sent, c.Payload) {
			for k, v := range c.Payload {
				if !reflect.DeepEqual(sent[k], v) {
					a, _ := json.Marshal(sent[k])
					b, _ := json.Marshal(v)
					t.Errorf("%s/%s body %d uploads %v: %s\n got %.400s\nwant %.400s", c.Provider, c.Model, c.Index, c.Uploads, k, a, b)
				}
			}
			t.Errorf("%s/%s body %d: status %d want %d", c.Provider, c.Model, c.Index, resp.Status, c.Status)
		}
	}
	ids := regexp.MustCompile(`(qoder-(?:error-)?|"created":)\d{6,}`)
	for i, c := range g.Streams {
		stream = c.In
		resp, out := agDo(t, e, qoderCall(t, "qoder", "auto", "stream", g.Requests[0]))
		got, want := sseFrames(ids.ReplaceAllString(out, "${1}0")), sseFrames(ids.ReplaceAllString(c.Text, "${1}0"))
		if resp.Status != c.Status || !reflect.DeepEqual(got, want) {
			t.Errorf("stream %d: %d %s\nwant %d %s", i, resp.Status, out, c.Status, c.Text)
		}
	}
	for _, c := range g.Encode {
		if got := string(qoderEncode([]byte(c[0]))); got != c[1] {
			t.Errorf("encode %q = %q want %q", c[0], got, c[1])
		}
	}
	for _, c := range g.Queue {
		q, delay := parseQoderQueue(c.In), int64(-1)
		if q == nil {
			q = &qoderQueue{}
		} else {
			delay = q.delay(false).Milliseconds()
		}
		if delay != c.Delay || q.modelKey != c.ModelKey || q.queueType != c.QueueType {
			t.Errorf("queue %s: %+v %d want %d", c.In, q, delay, c.Delay)
		}
	}
	for _, c := range g.Status {
		q := parseQoderQueueStatus(c.In)
		if (q == nil) != (c.Queued == nil) || q != nil && (*q.queued != *c.Queued || q.delay(true).Milliseconds() != c.Delay) {
			t.Errorf("status %s: %+v", c.In, q)
		}
	}
	for _, c := range g.Tiers {
		t.Setenv("QODER_CONTEXT_TIER", c.Mode)
		msgs := []any{map[string]any{"role": "user", "content": strings.Repeat("z", c.Len)}}
		if got := qoderContextTier(c.Config, "", msgs, []any{}); got != c.Want {
			t.Errorf("tier %v %s %d = %d want %d", c.Config, c.Mode, c.Len, got, c.Want)
		}
	}
	if m := (qoderCreds{userID: "u1"}).stable().deviceID; m != g.Machine {
		t.Errorf("machine id %s want %s", m, g.Machine)
	}
	if s := qoderSignature("p", "k", "1", []byte{0, 200, 255}, "/x"); s != g.Signature {
		t.Errorf("signature %s", s)
	}
	if s, _ := qoderAES([]byte(`{"uid":"é"}`), "0123456789abcdef"); s != g.AES {
		t.Errorf("aes %s want %s", s, g.AES)
	}

	catalog = strings.TrimSuffix(qoderTestCatalog, "]}") + `,{"key":"smodel","display_name":"S2","max_input_tokens":5},{"x":1}]}`
	call := qoderCall(t, "qoder", "", "", nil)
	call.Secret, call.Bearer, call.Action = "pt-1", false, port.ActionListModels
	_, out := agDo(t, e, call)
	var list struct{ Data []map[string]any }
	_ = json.Unmarshal([]byte(out), &list)
	for _, m := range list.Data {
		delete(m, "contextLength")
	}
	if !reflect.DeepEqual(list.Data, g.Models) {
		t.Errorf("models %s want %v", out, g.Models)
	}
}

func TestQoderQueueAndTokens(t *testing.T) {
	refused := `data:{"statusCodeValue":503,"body":"{\"code\":\"10605\",\"queueType\":\"p3\",\"modelKey\":\"auto\"}"}` + "\n\n"
	done := `data:{"statusCodeValue":200,"body":"{\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}"}` + "\n\ndata:[DONE]\n\n"
	var hosts, signatures []string
	answers, statuses, list := []string{}, []string{}, 200
	e := NewHTTPExecutorWithClient(&http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/model/list"):
			return qoderReply(list, qoderTestCatalog), nil
		case strings.HasSuffix(r.URL.Path, "/queue/status"):
			if r.URL.Query().Get("modelKey") != "auto" || r.URL.Query().Get("queueType") != "p3" || r.URL.Query().Get("requestSetId") == "" {
				t.Errorf("status query %s", r.URL)
			}
			s := statuses[0]
			statuses = statuses[1:]
			return qoderReply(200, s), nil
		case strings.HasSuffix(r.URL.Path, "/jobToken/exchange"):
			b, _ := io.ReadAll(r.Body)
			if string(b) == `{"personal_token":"pt-bad"}` {
				return qoderReply(403, "denied pt-bad"), nil
			}
			return qoderReply(200, `{"token":"jt-9"}`), nil
		case strings.HasSuffix(r.URL.Path, "/userinfo"):
			return qoderReply(200, `{"user_id":"job"}`), nil
		}
		hosts, signatures = append(hosts, r.URL.Host), append(signatures, r.Header.Get("Authorization"))
		s := answers[0]
		answers = answers[1:]
		return qoderReply(200, s), nil
	})})
	var slept []time.Duration
	old := qoderSleep
	defer func() { qoderSleep = old }()
	qoderSleep = func(ctx context.Context, d time.Duration) error { slept = append(slept, d); return ctx.Err() }
	msg := map[string]any{"messages": []any{map[string]any{"role": "user", "content": "q"}}}

	// Queued, then "ready" but refused (endpoint no longer trusted), then served.
	answers = []string{refused, refused, refused, done}
	statuses = []string{`{"isQueued":true,"retryAfterSeconds":2}`, `{"isQueued":false}`, `{"isQueued":false}`}
	resp, out := agDo(t, e, qoderCall(t, "qoder", "auto", "queue", msg))
	if resp.Status != 200 || !strings.Contains(out, `"hi"`) || !reflect.DeepEqual(slept, []time.Duration{30 * time.Second, 0, 30 * time.Second}) {
		t.Fatalf("%d %s slept %v", resp.Status, out, slept)
	}
	if signatures[0] == signatures[1] {
		t.Error("replay reused a signature")
	}

	// Budget exhausted.
	start := time.Now()
	e.now = func() time.Time { start = start.Add(6 * time.Minute); return start }
	answers, statuses = []string{refused, refused, refused, refused}, []string{"x"}
	if resp, out := agDo(t, e, qoderCall(t, "qoder", "auto", "queue2", msg)); resp.Status != 503 || !strings.Contains(out, "qoder_model_queued") {
		t.Fatalf("%d %s", resp.Status, out)
	}
	e.now = time.Now

	// Personal access tokens are exchanged; job tokens use api2 on intl only.
	hosts = nil
	for _, id := range []string{builtin.QoderIntl, builtin.QoderCN} {
		answers = []string{done}
		call := qoderCall(t, id, "auto", "", msg)
		call.Secret, call.Bearer = "pt-ok", false
		if resp, out := agDo(t, e, call); resp.Status != 200 {
			t.Fatalf("%d %s", resp.Status, out)
		}
	}
	if !reflect.DeepEqual(hosts, []string{"api2.qoder.sh", "gateway.qoder.com.cn"}) {
		t.Fatalf("hosts %v", hosts)
	}
	call := qoderCall(t, "qoder", "auto", "", msg)
	call.Secret, call.Bearer = "pt-bad", false
	if resp, out := agDo(t, e, call); resp.Status != 401 || strings.Contains(out, "pt-bad") {
		t.Fatalf("%d %s", resp.Status, out)
	}
	if resp, _ := agDo(t, e, qoderCall(t, "qoder", "auto", "", msg)); resp.Status != 401 {
		t.Fatalf("no user id: %d", resp.Status)
	}
	list = 500
	if resp, _ := agDo(t, e, qoderCall(t, "qoder", "auto", "nocatalog", msg)); resp.Status != 400 {
		t.Fatalf("no catalog: %d", resp.Status)
	}
}
