package gateway

import (
	"io"
	"strings"
	"testing"
)

func TestFirstEventError(t *testing.T) {
	for name, c := range map[string]struct {
		stream string
		status int
		says   string
	}{
		"litellm":    {`data: {"error": {"message": "blocked by label 'Jailbreak'", "type": "api_error", "code": "BadRequestError"}}` + "\n\ndata: [DONE]\n\n", 400, "blocked"},
		"numeric":    {": hi\n\ndata: {\"error\":{\"code\":429,\"message\":\"slow down\"}}\n\n", 429, "slow down"},
		"claude":     {"event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"overloaded_error\",\"message\":\"busy\"}}\n\n", 503, "busy"},
		"unfinished": {`data: {"error":"gone"}`, 502, "gone"},
		"answer":     {"data: {\"choices\":[{\"delta\":{\"content\":\"a\"}}]}\n\ndata: {\"error\":{\"message\":\"late\"}}\n\n", 0, ""},
		"null error": {"data: {\"type\":\"response.created\",\"error\":null}\n\n", 0, ""},
		"no JSON":    {"data: [DONE]\n\n", 0, ""},
		"empty":      {"", 0, ""},
	} {
		f, r := firstEventError(io.NopCloser(strings.NewReader(c.stream)))
		if got := 0; f != nil && (f.status != c.status || !strings.Contains(f.message, c.says)) || f == nil && c.status != got {
			t.Errorf("%s: %+v", name, f)
		}
		if b, err := io.ReadAll(r); err != nil || string(b) != c.stream {
			t.Errorf("%s: replayed %q, %v", name, b, err)
		}
		r.Close()
	}
}
