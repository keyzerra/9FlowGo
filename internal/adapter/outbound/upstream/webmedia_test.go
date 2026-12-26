package upstream

import (
	"encoding/base64"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
)

// makeUcTestJWT builds an unsigned 3-segment JWT with the given payload.
func makeUcTestJWT(payload string) string {
	h := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`))
	p := base64.RawURLEncoding.EncodeToString([]byte(payload))
	return h + "." + p + "."
}

func TestVeoaifreeImage(t *testing.T) {
	rt := &recorder{respond: func(r *http.Request) *http.Response {
		switch {
		case r.Method == "GET" && r.URL.Host == "veoaifree.com":
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/html"}},
				Body: io.NopCloser(strings.NewReader(`<script>var x = {"nonce":"abcd1234"}</script>`))}
		case r.Method == "POST" && r.URL.Path == "/wp-admin/admin-ajax.php":
			return jsonResp(200, `https://cdn.veo.example/img.png`)
		}
		return jsonResp(200, `{}`)
	}}
	p := mediaProvider("veoaifree-web", catalog.MediaImage, catalog.MediaConfig{BaseURL: "https://veoaifree.com"})
	body := `{"prompt":"a cat","size":"1:1"}`
	st, v := runMedia(t, rt, port.UpstreamCall{Provider: p, Media: catalog.MediaImage, Body: []byte(body)})
	if st != 200 {
		t.Fatalf("status %d: %v", st, v)
	}
	data := v["data"].([]any)
	if len(data) != 1 {
		t.Fatalf("data %v", v)
	}
	first := data[0].(map[string]any)
	if first["url"] != "https://cdn.veo.example/img.png" {
		t.Fatalf("result %v", first)
	}
}

func TestUcWebImageMintsSession(t *testing.T) {
	rt := &recorder{respond: func(r *http.Request) *http.Response {
		switch {
		case r.URL.Host == "clerk.uncensored.com" && r.URL.Path == "/v1/client":
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}},
				Body: io.NopCloser(strings.NewReader(`{"sessions":[{"id":"sess1","status":"active"}]}`))}
		case r.URL.Host == "clerk.uncensored.com" && strings.Contains(r.URL.Path, "/tokens"):
			jwt := makeUcTestJWT(`{"sub":"x","uid":"u1"}`)
			return jsonResp(200, `{"jwt":"`+jwt+`"}`)
		case r.URL.Host == "internal.chatuncensored.ai" && r.URL.Path == "/v2/image-gen":
			return jsonResp(200, `{"url":"https://cdn.uc.example/result"}`)
		case r.URL.Host == "cdn.uc.example" && r.Method == "HEAD":
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(""))}
		case r.URL.Host == "cdn.uc.example" && r.Method == "GET":
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"image/png"}},
				Body: io.NopCloser(strings.NewReader("fake-png-bytes"))}
		}
		return jsonResp(200, `{}`)
	}}
	p := mediaProvider("uc-web", catalog.MediaImage, catalog.MediaConfig{BaseURL: "https://internal.chatuncensored.ai"})
	body := `{"prompt":"x","size":"1:1"}`
	cookie := "__client=" + makeUcTestJWT(`{"sid":"sess1"}`)
	st, v := runMedia(t, rt, port.UpstreamCall{Provider: p, Media: catalog.MediaImage, Secret: cookie, Body: []byte(body)})
	if st != 200 {
		t.Fatalf("status %d: %v", st, v)
	}
	data := v["data"].([]any)
	first := data[0].(map[string]any)
	if first["mime_type"] != "image/png" || first["b64_json"] == nil {
		t.Fatalf("uc result %v", first)
	}
}
