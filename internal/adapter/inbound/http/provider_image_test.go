package http_test

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestProviderImage(t *testing.T) {
	h := newHarness(t)
	raw := "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"
	png := "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte(raw))
	node := map[string]any{"type": "openai-compatible", "apiType": "chat", "name": "Studio", "prefix": "Studio", "baseUrl": "https://x.test/v1"}
	with := func(image any) map[string]any {
		m := map[string]any{"image": image}
		for k, v := range node {
			m[k] = v
		}
		return m
	}
	for name, bad := range map[string]string{
		"svg":       "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte("<svg onload='x'/>")),
		"lying":     "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte("<html>")),
		"no url":    "https://x.test/a.png",
		"too large": "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte(raw+strings.Repeat("x", 300<<10))),
	} {
		h.mustAdmin("POST", "/api/provider-nodes", with(bad), 400)
		if v := h.mustAdmin("GET", "/api/provider-nodes", nil, 200); len(v["nodes"].([]any)) != 0 {
			t.Fatalf("%s: the provider was saved", name)
		}
	}
	made := h.mustAdmin("POST", "/api/provider-nodes", with(png), 201)["node"].(map[string]any)
	id := made["id"].(string)
	hasImage := func() any {
		return h.mustAdmin("GET", "/api/provider-nodes", nil, 200)["nodes"].([]any)[0].(map[string]any)["hasImage"]
	}
	get := func(name string) string {
		r, b := h.do("GET", "/providers/"+name+".png", "", nil)
		if r.StatusCode != 200 || r.Header.Get("Content-Type") != "image/png" {
			return r.Status
		}
		return string(b)
	}
	if made["hasImage"] != true || hasImage() != true || get(id) != raw || get("studio") != raw {
		t.Errorf("after saving: %v %v %q %q", made["hasImage"], hasImage(), get(id), get("studio"))
	}
	// Left out of a change, it stays; sent empty, it goes.
	h.mustAdmin("PUT", "/api/provider-nodes/"+id, node, 200)
	if get(id) != raw {
		t.Error("lost by a change without a picture")
	}
	own := h.mustAdmin("GET", "/api/settings/database", nil, 200)["9flow-go"].(map[string]any)["tables"].(map[string]any)
	if len(own["provider_images"].([]any)) != 1 {
		t.Error("missing from the backup file")
	}
	h.mustAdmin("PUT", "/api/provider-nodes/"+id, with("data:text/html;base64,AAAA"), 400)
	if v := h.mustAdmin("PUT", "/api/provider-nodes/"+id, with(""), 200)["node"].(map[string]any); v["hasImage"] != false || get(id) == raw {
		t.Errorf("after removing: %v", v)
	}
	h.mustAdmin("PUT", "/api/provider-nodes/"+id, with(png), 200)
	h.mustAdmin("DELETE", "/api/provider-nodes/"+id, nil, 200)
	if get(id) == raw {
		t.Error("the picture outlived its provider")
	}
	if r, _ := h.do("GET", "/providers/nobody.png", "", nil); r.StatusCode != 404 {
		t.Errorf("unknown provider: %d", r.StatusCode)
	}
}
