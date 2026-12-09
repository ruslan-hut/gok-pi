package server

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"gok-pi/remote/server/recommend"
	"gok-pi/remote/server/sessiondb"
)

// computeTimeout bounds an on-demand computation: two price requests, one
// forecast request with retries, a history read and the plan.
const computeTimeout = 90 * time.Second

// handleRecommendation serves the daily battery recommendation (P-179).
//
//	GET  /api/recommendation?agent_id=&battery=&date=   stored advice for date (default: tomorrow, site time)
//	POST /api/recommendation?agent_id=&battery=&date=   compute now and store
//
// The answer is {"date": ..., "recommendation": null | {...}}. POST answers
// 409 while the day's prices are not published.
func (s *Server) handleRecommendation(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	q := r.URL.Query()
	agentID, battery := strings.TrimSpace(q.Get("agent_id")), strings.TrimSpace(q.Get("battery"))
	if agentID == "" || battery == "" {
		http.Error(w, "agent_id and battery are required", http.StatusBadRequest)
		return
	}
	date, err := s.recommend.ResolveDate(agentID, battery, strings.TrimSpace(q.Get("date")))
	if err != nil {
		s.recommendationError(w, err)
		return
	}

	var rec *sessiondb.SiteRecommendation
	if r.Method == http.MethodPost {
		ctx, cancel := context.WithTimeout(r.Context(), computeTimeout)
		defer cancel()
		rec, err = s.recommend.Compute(ctx, agentID, battery, date)
	} else {
		rec, err = s.recommend.Get(agentID, battery, date)
	}
	if err != nil {
		s.recommendationError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, s.log, struct {
		Date           string                        `json:"date"`
		Recommendation *sessiondb.SiteRecommendation `json:"recommendation"`
	}{date, rec})
}

// handleRecommendationEvaluations lists the fact-vs-recommendation records:
// GET /api/recommendation/evaluations?agent_id=&battery=&from=&to= (local
// dates, inclusive; default the last 30 days), newest first.
func (s *Server) handleRecommendationEvaluations(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	q := r.URL.Query()
	agentID, battery := strings.TrimSpace(q.Get("agent_id")), strings.TrimSpace(q.Get("battery"))
	if agentID == "" || battery == "" {
		http.Error(w, "agent_id and battery are required", http.StatusBadRequest)
		return
	}
	from, to := strings.TrimSpace(q.Get("from")), strings.TrimSpace(q.Get("to"))
	for _, d := range []string{from, to} {
		if d == "" {
			continue
		}
		if _, err := time.Parse("2006-01-02", d); err != nil {
			http.Error(w, "from and to are YYYY-MM-DD", http.StatusBadRequest)
			return
		}
	}
	if from == "" {
		from = time.Now().AddDate(0, 0, -30).Format("2006-01-02")
	}
	list, err := s.recommend.Evaluations(agentID, battery, from, to)
	if err != nil {
		s.recommendationError(w, err)
		return
	}
	if list == nil {
		list = []sessiondb.SiteEvaluation{}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, s.log, struct {
		Evaluations []sessiondb.SiteEvaluation `json:"evaluations"`
	}{list})
}

// handleRecommendationSites lists the batteries with recommendations enabled,
// so the UI knows where to show them.
func (s *Server) handleRecommendationSites(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	sites := s.recommend.Sites()
	if sites == nil {
		sites = []recommend.SiteInfo{}
	}
	writeJSON(w, s.log, struct {
		Sites []recommend.SiteInfo `json:"sites"`
	}{sites})
}

func (s *Server) recommendationError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, recommend.ErrNotConfigured):
		http.Error(w, err.Error(), http.StatusNotFound)
	case errors.Is(err, recommend.ErrPricesNotPublished):
		http.Error(w, err.Error(), http.StatusConflict)
	case errors.Is(err, context.DeadlineExceeded):
		http.Error(w, "computation timed out", http.StatusGatewayTimeout)
	case errors.Is(err, recommend.ErrBadDate):
		http.Error(w, err.Error(), http.StatusBadRequest)
	default:
		s.log.With(slog.Any("error", err)).Error("recommendation")
		http.Error(w, "recommendation failed: "+err.Error(), http.StatusBadGateway)
	}
}
