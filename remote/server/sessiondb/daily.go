package sessiondb

import (
	"fmt"
	"time"

	"github.com/jmoiron/sqlx"
)

// DailyTotal is one battery's energy for one local day of its site, computed
// from the minute history. Minute buckets are deleted after 90 days; these rows
// are kept for good, so energy over long periods is answered from them.
//
// Energies are Wh. ChargeWh and DischargeWh are the battery's own, GridChargeWh
// is the part of ChargeWh taken while the site was importing. Minutes is how
// many minutes carry data and ExpectedMinutes how long the local day is (1380
// or 1500 on the DST change days).
type DailyTotal struct {
	AgentID     string `db:"agent_id"     json:"agent_id"`
	BatteryName string `db:"battery_name" json:"battery_name"`
	Date        string `db:"date"         json:"date"` // YYYY-MM-DD in Timezone
	Timezone    string `db:"timezone"     json:"timezone"`

	PVWh         float64 `db:"pv_wh"          json:"pv_wh"`
	LoadWh       float64 `db:"load_wh"        json:"load_wh"`
	ImportWh     float64 `db:"import_wh"      json:"import_wh"`
	ExportWh     float64 `db:"export_wh"      json:"export_wh"`
	ChargeWh     float64 `db:"charge_wh"      json:"charge_wh"`
	DischargeWh  float64 `db:"discharge_wh"   json:"discharge_wh"`
	GridChargeWh float64 `db:"grid_charge_wh" json:"grid_charge_wh"`

	SocMin float64 `db:"soc_min" json:"soc_min"`
	SocMax float64 `db:"soc_max" json:"soc_max"`
	SocEnd float64 `db:"soc_end" json:"soc_end"`

	Minutes         int    `db:"minutes"          json:"minutes"`
	ExpectedMinutes int    `db:"expected_minutes" json:"expected_minutes"`
	ComputedAt      string `db:"computed_at"      json:"computed_at"`
}

func migrateDaily(db *sqlx.DB) error {
	_, err := db.Exec(`
		CREATE TABLE IF NOT EXISTS daily_totals (
			agent_id         TEXT    NOT NULL,
			battery_name     TEXT    NOT NULL,
			date             TEXT    NOT NULL,
			timezone         TEXT    NOT NULL,
			pv_wh            REAL    NOT NULL DEFAULT 0,
			load_wh          REAL    NOT NULL DEFAULT 0,
			import_wh        REAL    NOT NULL DEFAULT 0,
			export_wh        REAL    NOT NULL DEFAULT 0,
			charge_wh        REAL    NOT NULL DEFAULT 0,
			discharge_wh     REAL    NOT NULL DEFAULT 0,
			grid_charge_wh   REAL    NOT NULL DEFAULT 0,
			soc_min          REAL    NOT NULL DEFAULT 0,
			soc_max          REAL    NOT NULL DEFAULT 0,
			soc_end          REAL    NOT NULL DEFAULT 0,
			minutes          INTEGER NOT NULL DEFAULT 0,
			expected_minutes INTEGER NOT NULL DEFAULT 0,
			computed_at      TEXT    NOT NULL,
			PRIMARY KEY (agent_id, battery_name, date)
		);
	`)
	return err
}

// UpsertDailyTotals writes the rows in one transaction, replacing any row
// already stored for the same agent, battery and date.
func (s *Store) UpsertDailyTotals(rows []DailyTotal) error {
	if len(rows) == 0 {
		return nil
	}
	tx, err := s.db.Beginx()
	if err != nil {
		return fmt.Errorf("begin daily tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	for _, r := range rows {
		_, err := tx.NamedExec(`
			INSERT INTO daily_totals (
				agent_id, battery_name, date, timezone,
				pv_wh, load_wh, import_wh, export_wh, charge_wh, discharge_wh, grid_charge_wh,
				soc_min, soc_max, soc_end, minutes, expected_minutes, computed_at
			) VALUES (
				:agent_id, :battery_name, :date, :timezone,
				:pv_wh, :load_wh, :import_wh, :export_wh, :charge_wh, :discharge_wh, :grid_charge_wh,
				:soc_min, :soc_max, :soc_end, :minutes, :expected_minutes, :computed_at
			)
			ON CONFLICT(agent_id, battery_name, date) DO UPDATE SET
				timezone = excluded.timezone,
				pv_wh = excluded.pv_wh,
				load_wh = excluded.load_wh,
				import_wh = excluded.import_wh,
				export_wh = excluded.export_wh,
				charge_wh = excluded.charge_wh,
				discharge_wh = excluded.discharge_wh,
				grid_charge_wh = excluded.grid_charge_wh,
				soc_min = excluded.soc_min,
				soc_max = excluded.soc_max,
				soc_end = excluded.soc_end,
				minutes = excluded.minutes,
				expected_minutes = excluded.expected_minutes,
				computed_at = excluded.computed_at`, r)
		if err != nil {
			return fmt.Errorf("upsert daily total: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit daily tx: %w", err)
	}
	return nil
}

// QueryDailyTotals returns the agent's rows with fromDate ≤ date < toDate
// (YYYY-MM-DD), ordered by date then battery. An empty battery selects all.
func (s *Store) QueryDailyTotals(agentID, battery, fromDate, toDate string) ([]DailyTotal, error) {
	query := `SELECT agent_id, battery_name, date, timezone,
	                 pv_wh, load_wh, import_wh, export_wh, charge_wh, discharge_wh, grid_charge_wh,
	                 soc_min, soc_max, soc_end, minutes, expected_minutes, computed_at
	          FROM daily_totals
	          WHERE agent_id = ? AND date >= ? AND date < ?`
	args := []interface{}{agentID, fromDate, toDate}
	if battery != "" {
		query += " AND battery_name = ?"
		args = append(args, battery)
	}
	query += " ORDER BY date ASC, battery_name ASC"

	var rows []DailyTotal
	if err := s.db.Select(&rows, query, args...); err != nil {
		return nil, fmt.Errorf("query daily totals: %w", err)
	}
	return rows, nil
}

// HistoryStream is one (agent, battery) pair with minute history.
type HistoryStream struct {
	AgentID     string `db:"agent_id"`
	BatteryName string `db:"battery_name"`
}

// HistoryStreams returns the pairs with minute history at or after since
// (RFC3339 UTC).
func (s *Store) HistoryStreams(since string) ([]HistoryStream, error) {
	var out []HistoryStream
	err := s.db.Select(&out, `SELECT DISTINCT agent_id, battery_name FROM telemetry_history
		WHERE bucket >= ? ORDER BY agent_id, battery_name`, since)
	if err != nil {
		return nil, fmt.Errorf("query history streams: %w", err)
	}
	return out, nil
}

// HistoryBatteries returns the agent's batteries with minute history in
// [since, until).
func (s *Store) HistoryBatteries(agentID string, since, until time.Time) ([]string, error) {
	var out []string
	err := s.db.Select(&out, `SELECT DISTINCT battery_name FROM telemetry_history
		WHERE agent_id = ? AND bucket >= ? AND bucket < ? ORDER BY battery_name`,
		agentID, since.UTC().Format(time.RFC3339), until.UTC().Format(time.RFC3339))
	if err != nil {
		return nil, fmt.Errorf("query history batteries: %w", err)
	}
	return out, nil
}
