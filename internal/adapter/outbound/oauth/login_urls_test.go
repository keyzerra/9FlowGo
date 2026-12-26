package oauth

import (
	"testing"
	"time"
)

// OpenCode answers "/console/device" while its server base already ends in
// /console: the sign-in page must not get the segment twice.
func TestAbsoluteURL(t *testing.T) {
	const server = "https://opencode.ai/console"
	for in, want := range map[string]string{
		"/console/device?user_code=A": "https://opencode.ai/console/device?user_code=A",
		"device":                      "https://opencode.ai/console/device",
		"https://x.example/a":         "https://x.example/a",
		"":                            "",
	} {
		if got := absoluteURL(in, server); got != want {
			t.Errorf("absoluteURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestGLMRelativeSeconds(t *testing.T) {
	at := time.Now().Add(5 * time.Minute)
	for _, v := range []any{float64(at.Unix()), float64(at.UnixMilli())} {
		if got := glmRelativeSeconds(v); got < 295 || got > 300 {
			t.Errorf("glmRelativeSeconds(%v) = %d, want about 300", v, got)
		}
	}
	if got := glmRelativeSeconds(float64(1000)); got != 0 {
		t.Errorf("a past time gave %d", got)
	}
}
