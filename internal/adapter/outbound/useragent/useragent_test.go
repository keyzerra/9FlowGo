package useragent

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestTransport(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got = append(got, r.UserAgent()) }))
	defer srv.Close()
	c := &http.Client{Transport: Wrap(nil)}
	for _, h := range []http.Header{{}, {"User-Agent": {"mine"}}, {"User-Agent": {""}}} {
		req, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
		req.Header = h
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}
	if len(got) != 3 || got[0] != Name || got[1] != "mine" || got[2] != "" {
		t.Fatalf("user agents = %q", got)
	}
}
