package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestSPAHandler(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("index.html", "INDEX")
	write("main-abc.js", "JS")
	write("downloads/gok-pi-agent-linux-arm64", "BIN")

	mux := http.NewServeMux()
	ui := spaHandler(dir)
	mux.Handle("/app/", http.StripPrefix("/app", ui))
	mux.Handle("/", ui)

	tests := []struct {
		name     string
		method   string
		path     string
		wantCode int
		wantBody string
	}{
		{"root", http.MethodGet, "/", http.StatusOK, "INDEX"},
		{"asset", http.MethodGet, "/main-abc.js", http.StatusOK, "JS"},
		{"spa route", http.MethodGet, "/devices/agent-1/monitor", http.StatusOK, "INDEX"},
		{"spa route under app", http.MethodGet, "/app/overview", http.StatusOK, "INDEX"},
		{"app root", http.MethodGet, "/app/", http.StatusOK, "INDEX"},
		{"app asset", http.MethodGet, "/app/main-abc.js", http.StatusOK, "JS"},
		{"app download", http.MethodGet, "/app/downloads/gok-pi-agent-linux-arm64", http.StatusOK, "BIN"},
		{"missing asset", http.MethodGet, "/chunk-missing.js", http.StatusNotFound, ""},
		{"missing download", http.MethodGet, "/app/downloads/nope", http.StatusNotFound, ""},
		{"unknown api", http.MethodGet, "/api/nope", http.StatusNotFound, ""},
		{"post to route", http.MethodPost, "/overview", http.StatusNotFound, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, httptest.NewRequest(tt.method, tt.path, nil))
			if rec.Code != tt.wantCode {
				t.Fatalf("code = %d, want %d (body %q)", rec.Code, tt.wantCode, rec.Body.String())
			}
			if tt.wantBody != "" && rec.Body.String() != tt.wantBody {
				t.Fatalf("body = %q, want %q", rec.Body.String(), tt.wantBody)
			}
		})
	}
}
