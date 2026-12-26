package http_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// The dashboard calls a custom endpoint by its node id ("openai-compatible-…")
// in every model route; the server stores its models under the prefix.
func TestNodeModelsByNodeID(t *testing.T) {
	var asked []string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b struct{ Model string }
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &b)
		asked = append(asked, b.Model)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"c","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
	}))
	defer up.Close()
	h := newHarness(t)
	node := h.mustAdmin("POST", "/api/provider-nodes", map[string]any{"type": "openai-compatible", "apiType": "chat",
		"name": "Tag", "prefix": "tag", "baseUrl": up.URL + "/v1"}, 201)["node"].(map[string]any)
	id := node["id"].(string)
	if !strings.HasPrefix(id, "openai-compatible-chat-") {
		t.Fatalf("node id = %q", id)
	}
	h.mustAdmin("POST", "/api/providers", map[string]any{"provider": id, "apiKey": "k", "name": "Key 1"}, 201)

	custom := func() (out []string) {
		for _, m := range h.mustAdmin("GET", "/api/models/custom", nil, 200)["models"].([]any) {
			e := m.(map[string]any)
			out = append(out, e["providerAlias"].(string)+"/"+e["id"].(string))
		}
		return out
	}
	disabled := func() int {
		return len(h.mustAdmin("GET", "/api/models/disabled?providerAlias="+id, nil, 200)["ids"].([]any))
	}
	h.mustAdmin("POST", "/api/models/custom", map[string]any{"providerAlias": id, "id": "org/m-1", "type": "llm"}, 200)
	if got := custom(); len(got) != 1 || got[0] != id+"/org/m-1" {
		t.Fatalf("custom models = %v", got)
	}
	h.mustAdmin("POST", "/api/models/disabled", map[string]any{"providerAlias": id, "ids": []string{"m-off"}}, 200)
	if disabled() != 1 {
		t.Fatal("the disabled model is not listed under the node id")
	}
	if p := h.mustAdmin("POST", "/api/models/test", map[string]any{"model": id + "/org/m-1"}, 200); p["ok"] != true {
		t.Fatalf("model test: %v", p)
	}
	if len(asked) != 1 || asked[0] != "org/m-1" {
		t.Fatalf("upstream was asked for %v", asked)
	}
	h.mustAdmin("PUT", "/api/models/alias", map[string]any{"alias": "quick", "model": id + "/org/m-1"}, 200)
	if p := h.mustAdmin("POST", "/api/models/test", map[string]any{"model": "quick"}, 200); p["ok"] != true {
		t.Fatalf("alias to a node id: %v", p)
	}

	// A new prefix and API type leave the id and the models in place.
	up2 := h.mustAdmin("PUT", "/api/provider-nodes/"+id, map[string]any{"name": "Tag", "prefix": "tag2", "apiType": "responses", "baseUrl": up.URL + "/v1"}, 200)
	if got := up2["node"].(map[string]any)["id"]; got != id {
		t.Fatalf("id changed to %v", got)
	}
	if got := custom(); len(got) != 1 || got[0] != id+"/org/m-1" || disabled() != 1 {
		t.Fatalf("after the rename: %v, %d disabled", got, disabled())
	}

	h.mustAdmin("DELETE", "/api/models/custom?"+url.Values{"providerAlias": {id}, "id": {"org/m-1"}, "type": {"llm"}}.Encode(), nil, 200)
	h.mustAdmin("DELETE", "/api/models/disabled?providerAlias="+id+"&id=m-off", nil, 200)
	if len(custom()) != 0 || disabled() != 0 {
		t.Fatal("deleting by node id left something behind")
	}

	// Deleting the node takes its models along.
	h.mustAdmin("POST", "/api/models/custom", map[string]any{"providerAlias": id, "id": "m-2"}, 200)
	h.mustAdmin("DELETE", "/api/provider-nodes/"+id, nil, 200)
	if got := custom(); len(got) != 0 {
		t.Fatalf("models of a deleted node: %v", got)
	}
}

// "Check" in the endpoint dialogs: an open model list proves nothing about the
// key, so the model id the operator typed is asked too.
func TestValidateNodeAsksTheModel(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		good := r.Header.Get("Authorization") == "Bearer good"
		switch {
		case r.URL.Path == "/v1/models":
			_, _ = io.WriteString(w, `{"data":[{"id":"m"}]}`)
		case r.URL.Path == "/nolist/models":
			w.WriteHeader(404)
			_, _ = io.WriteString(w, `{"error":"no"}`)
		case !good:
			w.WriteHeader(401)
			_, _ = io.WriteString(w, `{"error":{"message":"Invalid or revoked API key"}}`)
		default:
			_, _ = io.WriteString(w, `{"choices":[]}`)
		}
	}))
	defer up.Close()
	h := newHarness(t)
	for _, c := range []struct {
		path, key, model, typ string
		want                  bool
	}{
		{"/v1", "bad", "", "openai-compatible", true}, // only the list can be asked
		{"/v1", "bad", "m", "openai-compatible", false},
		{"/v1", "good", "m", "openai-compatible", true},
		{"/nolist", "good", "", "openai-compatible", false},
		{"/nolist", "good", "m", "openai-compatible", true},
		{"/nolist", "good", "m", "anthropic-compatible", true},
		{"/v1", "good", "", "custom-embedding", false},
		{"/v1", "good", "m", "custom-embedding", true},
		{"/v1", "bad", "m", "custom-embedding", false},
	} {
		v := h.mustAdmin("POST", "/api/provider-nodes/validate", map[string]any{"baseUrl": up.URL + c.path, "apiKey": c.key, "modelId": c.model, "type": c.typ}, 200)
		if v["valid"] != c.want {
			t.Errorf("%+v: %v", c, v)
		}
	}
}

// A failed test shows on the account, a passed one clears it.
func TestFailedTestShowsOnTheConnection(t *testing.T) {
	ok := false
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if !ok {
			w.WriteHeader(401)
		}
		_, _ = io.WriteString(w, `{"data":[]}`)
	}))
	defer up.Close()
	h := newHarness(t)
	id := h.mustAdmin("POST", "/api/provider-nodes", map[string]any{"type": "openai-compatible", "apiType": "chat", "name": "N", "prefix": "nn", "baseUrl": up.URL + "/v1"}, 201)["node"].(map[string]any)["id"]
	c := h.mustAdmin("POST", "/api/providers", map[string]any{"provider": id, "apiKey": "k", "name": "K"}, 201)["connection"].(map[string]any)["id"].(string)
	for _, want := range []string{"error", "active"} {
		h.mustAdmin("POST", "/api/providers/"+c+"/test", nil, 200)
		if got := h.mustAdmin("GET", "/api/providers/"+c, nil, 200)["connection"].(map[string]any)["testStatus"]; got != want {
			t.Errorf("status = %v, want %s", got, want)
		}
		ok = true
	}
}
