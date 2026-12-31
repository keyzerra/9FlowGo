package upstream

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// Adaption and System Duo say how long to wait, and mean it.
func TestStatedWait(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "60")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer up.Close()
	wait := func(id string) time.Duration {
		resp, err := NewHTTPExecutor(time.Minute).Execute(context.Background(), port.UpstreamCall{Model: "m", Body: []byte(`{}`),
			Provider: catalog.Provider{ID: id, Format: shared.FormatOpenAI, BaseURL: up.URL + "/v1/chat/completions", Auth: catalog.AuthBearer}})
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.ResetsAt.IsZero() {
			return 0
		}
		return time.Until(resp.ResetsAt).Round(10 * time.Second)
	}
	for id, want := range map[string]time.Duration{"adaption": time.Minute, "system-duo": time.Minute, "groq": 0} {
		if got := wait(id); got != want {
			t.Errorf("%s: %v, want %v", id, got, want)
		}
	}
	now := time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)
	if got := retryAfterTime("Thu, 31 Dec 2026 00:00:30 GMT", now); !got.Equal(now.Add(30 * time.Second)) {
		t.Error(got)
	}
	if !retryAfterTime("", now).IsZero() || !retryAfterTime("soon", now).IsZero() {
		t.Error("no wait was stated")
	}
}
