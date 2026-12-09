package sessiondb

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jmoiron/sqlx"
)

// SiteRecommendation is one day's battery recommendation for one battery
// (P-179). The full advice is in Payload; the columns are what a list or a
// quick query needs.
type SiteRecommendation struct {
	AgentID     string `db:"agent_id"     json:"agent_id"`
	BatteryName string `db:"battery_name" json:"battery_name"`
	Date        string `db:"date"         json:"date"` // local date of the site, YYYY-MM-DD
	ComputedAt  string `db:"computed_at"  json:"computed_at"`

	Summary        string  `db:"summary"          json:"summary"` // lines joined with "\n"
	NightChargeKWh float64 `db:"night_charge_kwh" json:"night_charge_kwh"`
	TargetSocPct   float64 `db:"target_soc_pct"   json:"target_soc_pct"`
	HoldHours      int     `db:"hold_hours"       json:"hold_hours"`
	ExpectedEur    float64 `db:"expected_eur"     json:"expected_eur"` // following the advice, adjusted
	SelfEur        float64 `db:"self_eur"         json:"self_eur"`     // self-consumption, adjusted

	Payload json.RawMessage `db:"payload" json:"payload"`
}

// SiteEvaluation is the fact-vs-recommendation record of one past day.
type SiteEvaluation struct {
	AgentID     string `db:"agent_id"     json:"agent_id"`
	BatteryName string `db:"battery_name" json:"battery_name"`
	Date        string `db:"date"         json:"date"`
	ComputedAt  string `db:"computed_at"  json:"computed_at"`

	ActualEur      float64         `db:"actual_eur"      json:"actual_eur"`
	SelfEur        float64         `db:"self_eur"        json:"self_eur"`
	RecommendedEur sql.NullFloat64 `db:"recommended_eur" json:"-"`
	OptimalEur     float64         `db:"optimal_eur"     json:"optimal_eur"`
	Coverage       float64         `db:"coverage"        json:"coverage"` // share of the day's minutes with telemetry

	Payload json.RawMessage `db:"payload" json:"payload"`
}

// MarshalJSON writes RecommendedEur as a number or null.
func (e SiteEvaluation) MarshalJSON() ([]byte, error) {
	type plain SiteEvaluation
	var rec *float64
	if e.RecommendedEur.Valid {
		rec = &e.RecommendedEur.Float64
	}
	return json.Marshal(struct {
		plain
		RecommendedEur *float64 `json:"recommended_eur"`
	}{plain(e), rec})
}

func migrateRecommendations(db *sqlx.DB) error {
	_, err := db.Exec(`
		CREATE TABLE IF NOT EXISTS site_recommendations (
			agent_id         TEXT NOT NULL,
			battery_name     TEXT NOT NULL,
			date             TEXT NOT NULL,
			computed_at      TEXT NOT NULL,
			summary          TEXT NOT NULL DEFAULT '',
			night_charge_kwh REAL NOT NULL DEFAULT 0,
			target_soc_pct   REAL NOT NULL DEFAULT 0,
			hold_hours       INTEGER NOT NULL DEFAULT 0,
			expected_eur     REAL NOT NULL DEFAULT 0,
			self_eur         REAL NOT NULL DEFAULT 0,
			payload          TEXT NOT NULL DEFAULT '{}',
			PRIMARY KEY (agent_id, battery_name, date)
		);
		CREATE TABLE IF NOT EXISTS site_evaluations (
			agent_id        TEXT NOT NULL,
			battery_name    TEXT NOT NULL,
			date            TEXT NOT NULL,
			computed_at     TEXT NOT NULL,
			actual_eur      REAL NOT NULL DEFAULT 0,
			self_eur        REAL NOT NULL DEFAULT 0,
			recommended_eur REAL,
			optimal_eur     REAL NOT NULL DEFAULT 0,
			coverage        REAL NOT NULL DEFAULT 0,
			payload         TEXT NOT NULL DEFAULT '{}',
			PRIMARY KEY (agent_id, battery_name, date)
		);
	`)
	return err
}

// UpsertRecommendation stores a day's recommendation, replacing an earlier
// computation for the same day.
func (s *Store) UpsertRecommendation(r SiteRecommendation) error {
	_, err := s.db.Exec(`
		INSERT INTO site_recommendations (agent_id, battery_name, date, computed_at, summary,
			night_charge_kwh, target_soc_pct, hold_hours, expected_eur, self_eur, payload)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(agent_id, battery_name, date) DO UPDATE SET
			computed_at = excluded.computed_at,
			summary = excluded.summary,
			night_charge_kwh = excluded.night_charge_kwh,
			target_soc_pct = excluded.target_soc_pct,
			hold_hours = excluded.hold_hours,
			expected_eur = excluded.expected_eur,
			self_eur = excluded.self_eur,
			payload = excluded.payload`,
		r.AgentID, r.BatteryName, r.Date, r.ComputedAt, r.Summary,
		r.NightChargeKWh, r.TargetSocPct, r.HoldHours, r.ExpectedEur, r.SelfEur, string(r.Payload))
	if err != nil {
		return fmt.Errorf("upsert recommendation: %w", err)
	}
	return nil
}

// GetRecommendation returns the stored recommendation, or nil if there is none.
func (s *Store) GetRecommendation(agentID, battery, date string) (*SiteRecommendation, error) {
	var row struct {
		SiteRecommendation
		PayloadText string `db:"payload_text"`
	}
	err := s.db.Get(&row, `
		SELECT agent_id, battery_name, date, computed_at, summary, night_charge_kwh,
		       target_soc_pct, hold_hours, expected_eur, self_eur, payload AS payload_text
		FROM site_recommendations WHERE agent_id = ? AND battery_name = ? AND date = ?`,
		agentID, battery, date)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get recommendation: %w", err)
	}
	rec := row.SiteRecommendation
	rec.Payload = json.RawMessage(row.PayloadText)
	return &rec, nil
}

// UpsertEvaluation stores a day's evaluation, replacing an earlier one.
func (s *Store) UpsertEvaluation(e SiteEvaluation) error {
	_, err := s.db.Exec(`
		INSERT INTO site_evaluations (agent_id, battery_name, date, computed_at, actual_eur,
			self_eur, recommended_eur, optimal_eur, coverage, payload)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(agent_id, battery_name, date) DO UPDATE SET
			computed_at = excluded.computed_at,
			actual_eur = excluded.actual_eur,
			self_eur = excluded.self_eur,
			recommended_eur = excluded.recommended_eur,
			optimal_eur = excluded.optimal_eur,
			coverage = excluded.coverage,
			payload = excluded.payload`,
		e.AgentID, e.BatteryName, e.Date, e.ComputedAt, e.ActualEur,
		e.SelfEur, e.RecommendedEur, e.OptimalEur, e.Coverage, string(e.Payload))
	if err != nil {
		return fmt.Errorf("upsert evaluation: %w", err)
	}
	return nil
}

// ListEvaluations returns evaluations with from ≤ date ≤ to (YYYY-MM-DD,
// either may be empty), newest first.
func (s *Store) ListEvaluations(agentID, battery, from, to string) ([]SiteEvaluation, error) {
	query := `SELECT agent_id, battery_name, date, computed_at, actual_eur, self_eur,
	                 recommended_eur, optimal_eur, coverage, payload AS payload_text
	          FROM site_evaluations WHERE agent_id = ? AND battery_name = ?`
	args := []interface{}{agentID, battery}
	if from != "" {
		query += " AND date >= ?"
		args = append(args, from)
	}
	if to != "" {
		query += " AND date <= ?"
		args = append(args, to)
	}
	query += " ORDER BY date DESC"

	var rows []struct {
		SiteEvaluation
		PayloadText string `db:"payload_text"`
	}
	if err := s.db.Select(&rows, query, args...); err != nil {
		return nil, fmt.Errorf("list evaluations: %w", err)
	}
	out := make([]SiteEvaluation, len(rows))
	for i, r := range rows {
		out[i] = r.SiteEvaluation
		out[i].Payload = json.RawMessage(r.PayloadText)
	}
	return out, nil
}

// HasEvaluation reports whether the day is already evaluated.
func (s *Store) HasEvaluation(agentID, battery, date string) (bool, error) {
	var n int
	err := s.db.Get(&n, `SELECT COUNT(*) FROM site_evaluations WHERE agent_id = ? AND battery_name = ? AND date = ?`,
		agentID, battery, date)
	return n > 0, err
}
