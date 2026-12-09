package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestSettingsNeedLogin covers the operator settings that must not be readable
// in the public read-only mode: price limits and charger links.
func TestSettingsNeedLogin(t *testing.T) {
	srv, _ := newServiceTestServer(t, testServiceToken)
	srv.auth = newAuthManager("u", "p", testLogger())
	token, _, err := srv.auth.login("u", "p")
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/price-limits", srv.requireAuth(srv.handlePriceLimits))
	mux.HandleFunc("/api/charger-links", srv.requireAuth(srv.handleChargerLinks))
	mux.HandleFunc("/api/prices", srv.handlePrices)

	get := func(path, tok string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if tok != "" {
			req.Header.Set(headerAuthToken, tok)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	tests := []struct {
		path  string
		token string
		want  int
	}{
		{"/api/price-limits", "", http.StatusUnauthorized},
		{"/api/price-limits", "stale", http.StatusUnauthorized},
		{"/api/price-limits", token, http.StatusOK},
		{"/api/charger-links", "", http.StatusUnauthorized},
		{"/api/charger-links", token, http.StatusOK},
		{"/api/prices", "", http.StatusOK},
	}
	for _, tc := range tests {
		if rec := get(tc.path, tc.token); rec.Code != tc.want {
			t.Errorf("GET %s token=%q: %d, want %d", tc.path, tc.token, rec.Code, tc.want)
		}
	}

	hasLimits := func(tok string) bool {
		var body map[string]json.RawMessage
		if err := json.Unmarshal(get("/api/prices", tok).Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		_, ok := body["price_limits"]
		return ok
	}
	if hasLimits("") {
		t.Error("anonymous /api/prices carries price_limits")
	}
	if !hasLimits(token) {
		t.Error("logged-in /api/prices lacks price_limits")
	}
}
