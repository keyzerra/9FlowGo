package http_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestStopNeedsTheWordAndThisComputer(t *testing.T) {
	h := newHarness(t)
	stopped := make(chan struct{}, 1)
	h.app.Shutdown = func() { stopped <- struct{}{} }
	call := func(peer, word string, hdr map[string]string) int {
		r := httptest.NewRequest("POST", "/api/local/stop", nil)
		r.RemoteAddr = peer
		r.Header.Set("X-9FlowGo-Stop", word)
		for k, v := range hdr {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		h.app.Handler().ServeHTTP(w, r)
		return w.Code
	}
	const here = "127.0.0.1:5000"
	if got := call(here, "", nil); got != http.StatusForbidden {
		t.Errorf("no word set, none given = %d", got)
	}
	h.app.StopWord = "word"
	for name, got := range map[string]int{
		"wrong word":       call(here, "other", nil),
		"no word":          call(here, "", nil),
		"another computer": call("192.168.1.9:5000", "word", nil),
		"through a proxy":  call(here, "word", map[string]string{"X-Forwarded-For": "203.0.113.9"}),
		"through a tunnel": call(here, "word", map[string]string{"Cf-Connecting-Ip": "203.0.113.9"}),
		"from a web page":  call(here, "word", map[string]string{"Origin": "https://evil.example"}),
	} {
		if got != http.StatusForbidden {
			t.Errorf("%s = %d", name, got)
		}
	}
	select {
	case <-stopped:
		t.Fatal("stopped")
	case <-time.After(300 * time.Millisecond):
	}
	if got := call(here, "word", nil); got != http.StatusOK {
		t.Errorf("the right word = %d", got)
	}
	select {
	case <-stopped:
	case <-time.After(3 * time.Second):
		t.Error("not stopped")
	}
}
