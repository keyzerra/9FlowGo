package http_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	catalogadapter "github.com/keyzerra/9FlowGo/internal/adapter/outbound/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

func TestSystemOnePassthrough(t *testing.T) {
	var gotPath, gotAuth string
	var gotBody map[string]any
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth = r.URL.Path, r.Header.Get("Authorization")
		json.NewDecoder(r.Body).Decode(&gotBody)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"result":{"answers":{"q1":{"choice":"yes"}},"usage":{"input_tokens":7,"output_tokens":2}},"success":true,"errors":[]}`)
	}))
	defer up.Close()
	cat := catalogadapter.NewStatic([]catalog.Provider{{
		ID: "cf", Name: "CF", Format: shared.FormatOpenAI, Auth: catalog.AuthBearer, Options: []string{"accountId"},
		BaseURL:      up.URL + "/client/v4/accounts/{accountId}/ai/v1/chat/completions",
		SystemOneURL: up.URL + "/client/v4/accounts/{accountId}/ai/run/{model}",
		Models: []catalog.Model{
			{ID: "@cf/cloudflare/clef", Kind: catalog.KindSystemOne, Upstream: "clef"},
			{ID: "@cf/cloudflare/clairic", Kind: catalog.KindSystemOne, Upstream: "clairic", PayloadShape: "fields"},
		},
	}, {ID: "plain", Name: "P", Format: shared.FormatOpenAI, Auth: catalog.AuthBearer, BaseURL: up.URL + "/v1/chat/completions"}})
	h := newHarnessWith(t, cat)
	h.mustAdmin("POST", "/api/connections", map[string]any{"provider": "cf", "apiKey": "cf-token", "options": map[string]string{"accountId": "acc123"}}, 201)
	h.mustAdmin("POST", "/api/connections", map[string]any{"provider": "plain", "apiKey": "k"}, 201)
	key := h.mustAdmin("POST", "/api/keys", map[string]any{"name": "cli"}, 201)["key"].(string)
	call := func(body map[string]any) (int, string) {
		b, _ := json.Marshal(body)
		req, _ := http.NewRequest("POST", h.srv.URL+"/v1/systemone", bytes.NewReader(b))
		req.Header.Set("Authorization", "Bearer "+key)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		out, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(out)
	}
	code, out := call(map[string]any{"model": "cf/@cf/cloudflare/clef", "state": map[string]any{"x": 1}, "questions": map[string]any{"q1": "?"}})
	if code != 200 || out != `{"answers":{"q1":{"choice":"yes"}},"usage":{"input_tokens":7,"output_tokens":2}}` {
		t.Fatalf("%d %s", code, out)
	}
	if gotPath != "/client/v4/accounts/acc123/ai/run/@cf/cloudflare/clef" || gotAuth != "Bearer cf-token" || gotBody["model"] != "clef" {
		t.Fatalf("upstream: %s %s %v", gotPath, gotAuth, gotBody)
	}
	for name, tc := range map[string]struct {
		body map[string]any
		want string
	}{
		"no state":         {map[string]any{"model": "cf/@cf/cloudflare/clef", "questions": map[string]any{}}, "state"},
		"no questions":     {map[string]any{"model": "cf/@cf/cloudflare/clef", "state": 1}, "questions"},
		"fields model":     {map[string]any{"model": "cf/@cf/cloudflare/clairic", "state": 1, "questions": map[string]any{}}, "fields"},
		"unsupported prov": {map[string]any{"model": "plain/x", "state": 1, "questions": map[string]any{}}, "does not support System One"},
	} {
		code, out := call(tc.body)
		if code != 400 || !strings.Contains(out, tc.want) {
			t.Fatalf("%s: %d %s", name, code, out)
		}
	}
	if code, _ := call(map[string]any{"model": "cf/@cf/cloudflare/clairic", "state": 1, "fields": map[string]any{"a": "b"}}); code != 200 {
		t.Fatalf("fields model: %d", code)
	}
}
