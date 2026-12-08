package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/BrightNetworks-kr/B-Flow/internal/auth"
)

func TestSPARoutes(t *testing.T) {
	assets := fstest.MapFS{
		"index.html":        {Data: []byte("<!doctype html><html><body>BrightFlow</body></html>")},
		"assets/app-123.js": {Data: []byte("console.log('ok')")},
	}
	h := New(&auth.Store{}, assets, false, nil, nil, nil)

	for _, path := range []string{"/", "/workflows/abc", "/executions", "/executions/123", "/connections"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s: expected 200, got %d", path, rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/html") {
			t.Fatalf("GET %s: expected text/html Content-Type, got %q", path, ct)
		}
		if !strings.Contains(rec.Body.String(), "BrightFlow") {
			t.Fatalf("GET %s: expected index.html body, got %q", path, rec.Body.String())
		}
	}

	for _, path := range []string{"/nope", "/assets/missing.js"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("GET %s: expected 404, got %d", path, rec.Code)
		}
	}
}
