package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"
)

func TestHealthz(t *testing.T) {
	t.Parallel()

	rec := httptest.NewRecorder()
	routes(fstest.MapFS{}).ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/healthz", nil))

	if rec.Code != http.StatusNoContent {
		t.Errorf("GET /healthz = %d, want %d", rec.Code, http.StatusNoContent)
	}
}

func TestFrontend(t *testing.T) {
	t.Parallel()

	files := fstest.MapFS{"index.html": {Data: []byte("<!doctype html>")}}
	rec := httptest.NewRecorder()
	routes(files).ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil))

	if rec.Code != http.StatusOK || rec.Body.String() != "<!doctype html>" {
		t.Errorf("GET / = %d %q, want 200 with index.html", rec.Code, rec.Body.String())
	}
}
