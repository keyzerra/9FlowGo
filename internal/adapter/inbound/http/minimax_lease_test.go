package http

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMiniMaxLeaseRoutesWithoutDesktopApp(t *testing.T) {
	dir := t.TempDir()
	rec := httptest.NewRecorder()
	miniMaxLeaseStatus(rec, httptest.NewRequest("GET", "/api/oauth/minimax-code/lease-status?data_dir="+dir, nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"found":false`) || !strings.Contains(rec.Body.String(), "BROKER_UNAVAILABLE") {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	rec = httptest.NewRecorder()
	(&Server{}).miniMaxLeaseConnect("minimax-code")(rec, httptest.NewRequest("POST", "/", strings.NewReader(`{"dataDir":"`+dir+`"}`)))
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"code":"BROKER_UNAVAILABLE"`) {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}
