package server

import (
	"net/http/httptest"
	"testing"
	"time"
)

func TestHSTSFromEnvironment(t *testing.T) {
	for _, c := range []struct {
		publicURL, value string
		want             time.Duration
		fails            bool
	}{
		{"https://app.brightflow.example", "", DefaultHSTS, false},
		{"HTTPS://app.brightflow.example", "", DefaultHSTS, false},
		{"http://localhost:8080", "", 0, false},
		{"https://app.brightflow.example", "0", 0, false},
		{"http://localhost:8080", "300", 300 * time.Second, false},
		{"https://app.brightflow.example", "-1", 0, true},
		{"https://app.brightflow.example", "a year", 0, true},
		{"https://app.brightflow.example", "999999999", 0, true},
	} {
		got, err := HSTSFromEnvironment(c.publicURL, c.value)
		if (err != nil) != c.fails || got != c.want {
			t.Errorf("HSTSFromEnvironment(%q, %q) = %v, %v", c.publicURL, c.value, got, err)
		}
	}
}

func TestHSTSHeader(t *testing.T) {
	serve := func(options ...Option) string {
		a := &api{}
		for _, option := range options {
			option(a)
		}
		rec := httptest.NewRecorder()
		router(nil, a.hsts).ServeHTTP(rec, httptest.NewRequest("GET", "/healthz", nil))
		if rec.Code != 200 || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Fatalf("healthz: %d %v", rec.Code, rec.Header())
		}
		return rec.Header().Get("Strict-Transport-Security")
	}
	if got := serve(WithHSTS(DefaultHSTS)); got != "max-age=31536000" {
		t.Errorf("https deployment sends %q", got)
	}
	if got := serve(WithHSTS(0)); got != "" {
		t.Errorf("local http development sends %q", got)
	}
	if got := serve(); got != "" {
		t.Errorf("default sends %q", got)
	}
	// Worker and poller probes never send it.
	rec := httptest.NewRecorder()
	Health(nil).ServeHTTP(rec, httptest.NewRequest("GET", "/healthz", nil))
	if rec.Header().Get("Strict-Transport-Security") != "" {
		t.Error("probe router sends HSTS")
	}
}
