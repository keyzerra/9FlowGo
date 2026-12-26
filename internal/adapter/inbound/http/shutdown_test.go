package http

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestShutdownEndpoint(t *testing.T) {
	done := make(chan struct{}, 1)
	s := &Server{Shutdown: func() { done <- struct{}{} }}
	mux := http.NewServeMux()
	s.registerShutdown(mux)
	call := func(auth string) int {
		r := httptest.NewRequest("POST", "/api/shutdown", nil)
		if auth != "" {
			r.Header.Set("Authorization", auth)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w.Code
	}
	t.Setenv("SHUTDOWN_SECRET", "")
	if c := call("Bearer "); c != 401 {
		t.Fatalf("no secret configured: %d", c)
	}
	t.Setenv("SHUTDOWN_SECRET", "s3")
	if c := call("Bearer nope"); c != 401 {
		t.Fatalf("wrong secret: %d", c)
	}
	t.Setenv("NODE_ENV", "production")
	if c := call("Bearer s3"); c != 403 {
		t.Fatalf("production: %d", c)
	}
	t.Setenv("NODE_ENV", "")
	if c := call("Bearer s3"); c != 200 {
		t.Fatalf("ok: %d", c)
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("shutdown not triggered")
	}
}
