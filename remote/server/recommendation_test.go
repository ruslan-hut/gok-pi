package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gok-pi/electricity/pvforecast"
	"gok-pi/electricity/redata"
	"gok-pi/remote/server/recommend"
	"gok-pi/remote/server/sessiondb"
)

type unpublishedSpot struct{}

func (unpublishedSpot) FetchSpotPrices(context.Context, time.Time) ([]redata.HourlyPrice, error) {
	return nil, redata.ErrNoData
}

type noPV struct{}

func (noPV) GTI(context.Context, pvforecast.Plane, time.Time, time.Time) (map[time.Time]float64, error) {
	return nil, nil
}

func recommendationServer(t *testing.T, withSite bool) *Server {
	t.Helper()
	dir := t.TempDir()
	srv := New(Config{
		UIUsername: "u", UIPassword: "p",
		SessionDB:   filepath.Join(dir, "sessions.db"),
		ConfigStore: filepath.Join(dir, "configs.json"),
	}, testLogger())
	if withSite {
		store, err := sessiondb.Open(filepath.Join(dir, "rec.db"), testLogger())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.Close() })
		cfg := recommend.Config{
			Enabled: true, AgentID: "agent-1", Battery: "BAT-001",
			BatteryModel: recommend.BatteryConfig{CapacityKWh: 100, MaxChargeKW: 50, MaxDischargeKW: 50},
			Grid:         recommend.GridConfig{ImportCapKW: 50},
			Price:        recommend.PriceConfig{ATREurKWh: []float64{0, 0, 0, 0, 0, 0}},
		}
		svc, err := recommend.New(testLogger(), []recommend.Config{cfg}, store, unpublishedSpot{}, noPV{})
		if err != nil {
			t.Fatal(err)
		}
		srv.recommend = svc
	}
	return srv
}

func (s *Server) loginToken(t *testing.T) string {
	t.Helper()
	token, _, err := s.auth.loginLocal("u", "p")
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func TestRecommendationRequiresLogin(t *testing.T) {
	srv := recommendationServer(t, true)
	h := srv.requireRoleFor(readOrWrite, srv.handleRecommendation)
	rr := httptest.NewRecorder()
	h(rr, httptest.NewRequest(http.MethodGet, "/api/recommendation?agent_id=agent-1&battery=BAT-001", nil))
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("status %d, want 401", rr.Code)
	}
}

func TestRecommendationEndpoints(t *testing.T) {
	srv := recommendationServer(t, true)
	token := srv.loginToken(t)
	do := func(h http.HandlerFunc, method, url string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, url, nil)
		req.Header.Set(headerAuthToken, token)
		rr := httptest.NewRecorder()
		srv.requireRoleFor(readOrWrite, h)(rr, req)
		return rr
	}

	rr := do(srv.handleRecommendation, http.MethodGet, "/api/recommendation?agent_id=agent-1&battery=BAT-001")
	if rr.Code != http.StatusOK {
		t.Fatalf("GET status %d: %s", rr.Code, rr.Body)
	}
	var body struct {
		Date           string          `json:"date"`
		Recommendation json.RawMessage `json:"recommendation"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Date == "" || string(body.Recommendation) != "null" {
		t.Errorf("GET body %s", rr.Body)
	}

	if rr := do(srv.handleRecommendation, http.MethodPost, "/api/recommendation?agent_id=agent-1&battery=BAT-001"); rr.Code != http.StatusConflict {
		t.Errorf("POST before prices: status %d, want 409 (%s)", rr.Code, rr.Body)
	}
	if rr := do(srv.handleRecommendation, http.MethodGet, "/api/recommendation?agent_id=agent-1&battery=OTHER"); rr.Code != http.StatusNotFound {
		t.Errorf("unknown battery: status %d, want 404", rr.Code)
	}
	if rr := do(srv.handleRecommendation, http.MethodGet, "/api/recommendation?agent_id=agent-1&battery=BAT-001&date=tomorrow"); rr.Code != http.StatusBadRequest {
		t.Errorf("bad date: status %d, want 400", rr.Code)
	}
	if rr := do(srv.handleRecommendationEvaluations, http.MethodGet, "/api/recommendation/evaluations?agent_id=agent-1&battery=BAT-001"); rr.Code != http.StatusOK || rr.Body.String() != "{\"evaluations\":[]}\n" {
		t.Errorf("evaluations: %d %s", rr.Code, rr.Body)
	}
	rr = do(srv.handleRecommendationSites, http.MethodGet, "/api/recommendation/sites")
	if rr.Code != http.StatusOK || !json.Valid(rr.Body.Bytes()) || !strings.Contains(rr.Body.String(), `"battery":"BAT-001"`) {
		t.Errorf("sites: %d %s", rr.Code, rr.Body)
	}
}

func TestRecommendationNotConfigured(t *testing.T) {
	srv := recommendationServer(t, false)
	rr := httptest.NewRecorder()
	srv.handleRecommendation(rr, httptest.NewRequest(http.MethodGet, "/api/recommendation?agent_id=a&battery=b", nil))
	if rr.Code != http.StatusNotFound {
		t.Errorf("status %d, want 404", rr.Code)
	}
	rr = httptest.NewRecorder()
	srv.handleRecommendationSites(rr, httptest.NewRequest(http.MethodGet, "/api/recommendation/sites", nil))
	if rr.Body.String() != "{\"sites\":[]}\n" {
		t.Errorf("sites: %s", rr.Body)
	}
}
