package sessiondb

import (
	"database/sql"
	"fmt"
	"time"

	"github.com/jmoiron/sqlx"
)

// SiteEvent is a fault seen for an agent or one of its batteries: the agent
// offline, its telemetry stopped, a battery unreachable, which the control
// server observes itself, and the alarms the battery's own equipment reports
// (kind vendor_alarm, P-192). BatteryName is empty for agent-level events.
// EndedAt is nil while the event is active.
//
// Device, Code and Level are set for vendor alarms only; Detail then holds the
// alarm's name.
type SiteEvent struct {
	ID          int64      `json:"id"`
	AgentID     string     `json:"agent_id"`
	BatteryName string     `json:"battery,omitempty"`
	Kind        string     `json:"kind"`
	Detail      string     `json:"detail,omitempty"`
	Device      string     `json:"device,omitempty"`
	Code        string     `json:"code,omitempty"`
	Level       string     `json:"level,omitempty"`
	StartedAt   time.Time  `json:"started_at"`
	EndedAt     *time.Time `json:"ended_at"`
}

type siteEventRow struct {
	ID          int64          `db:"id"`
	AgentID     string         `db:"agent_id"`
	BatteryName string         `db:"battery_name"`
	Kind        string         `db:"kind"`
	Detail      string         `db:"detail"`
	Device      string         `db:"device"`
	Code        string         `db:"code"`
	Level       string         `db:"level"`
	StartedAt   string         `db:"started_at"`
	EndedAt     sql.NullString `db:"ended_at"`
}

func (r siteEventRow) event() SiteEvent {
	ev := SiteEvent{
		ID: r.ID, AgentID: r.AgentID, BatteryName: r.BatteryName,
		Kind: r.Kind, Detail: r.Detail,
		Device: r.Device, Code: r.Code, Level: r.Level,
	}
	ev.StartedAt, _ = time.Parse(time.RFC3339, r.StartedAt)
	if r.EndedAt.Valid {
		t, _ := time.Parse(time.RFC3339, r.EndedAt.String)
		ev.EndedAt = &t
	}
	return ev
}

func migrateEvents(db *sqlx.DB) error {
	_, err := db.Exec(`
		CREATE TABLE IF NOT EXISTS site_events (
			id           INTEGER PRIMARY KEY AUTOINCREMENT,
			agent_id     TEXT NOT NULL,
			battery_name TEXT NOT NULL DEFAULT '',
			kind         TEXT NOT NULL,
			detail       TEXT NOT NULL DEFAULT '',
			started_at   TEXT NOT NULL,
			ended_at     TEXT
		);
		CREATE INDEX IF NOT EXISTS idx_site_events_agent ON site_events(agent_id, started_at);
	`)
	if err != nil {
		return err
	}
	for _, column := range []string{"device", "code", "level"} {
		if err := addEventColumn(db, column); err != nil {
			return fmt.Errorf("add column %s: %w", column, err)
		}
	}
	return nil
}

// addEventColumn adds a text column to a site_events table created before it.
func addEventColumn(db *sqlx.DB, column string) error {
	var exists bool
	err := db.Get(&exists, `SELECT COUNT(*) > 0 FROM pragma_table_info('site_events') WHERE name = ?`, column)
	if err != nil || exists {
		return err
	}
	_, err = db.Exec(`ALTER TABLE site_events ADD COLUMN ` + column + ` TEXT NOT NULL DEFAULT ''`)
	return err
}

// OpenEvent records the start of an event unless one of the same kind is
// already open for the agent and battery, which covers a server restart in the
// middle of an outage.
func (s *Store) OpenEvent(agentID, battery, kind, detail string, at time.Time) error {
	_, err := s.db.Exec(`
		INSERT INTO site_events (agent_id, battery_name, kind, detail, started_at)
		SELECT ?, ?, ?, ?, ?
		WHERE NOT EXISTS (
			SELECT 1 FROM site_events
			WHERE agent_id = ? AND battery_name = ? AND kind = ? AND ended_at IS NULL
		)`,
		agentID, battery, kind, detail, at.UTC().Format(time.RFC3339),
		agentID, battery, kind)
	if err != nil {
		return fmt.Errorf("open site event: %w", err)
	}
	return nil
}

// CloseEvents ends the open events of the given kind for the agent. An empty
// battery with allBatteries closes the kind for every battery of the agent.
func (s *Store) CloseEvents(agentID, battery, kind string, allBatteries bool, at time.Time) error {
	query := `UPDATE site_events SET ended_at = ?
		WHERE agent_id = ? AND kind = ? AND ended_at IS NULL`
	args := []interface{}{at.UTC().Format(time.RFC3339), agentID, kind}
	if !allBatteries {
		query += " AND battery_name = ?"
		args = append(args, battery)
	}
	if _, err := s.db.Exec(query, args...); err != nil {
		return fmt.Errorf("close site events: %w", err)
	}
	return nil
}

// CloseAgentEvents ends every open event of the agent, of any kind.
func (s *Store) CloseAgentEvents(agentID string, at time.Time) error {
	_, err := s.db.Exec(`UPDATE site_events SET ended_at = ? WHERE agent_id = ? AND ended_at IS NULL`,
		at.UTC().Format(time.RFC3339), agentID)
	if err != nil {
		return fmt.Errorf("close agent events: %w", err)
	}
	return nil
}

// RecordEvent stores an event that has no duration, such as a deletion.
func (s *Store) RecordEvent(agentID, kind, detail string, at time.Time) error {
	ts := at.UTC().Format(time.RFC3339)
	_, err := s.db.Exec(`INSERT INTO site_events (agent_id, battery_name, kind, detail, started_at, ended_at)
		VALUES (?, '', ?, ?, ?, ?)`, agentID, kind, detail, ts, ts)
	if err != nil {
		return fmt.Errorf("record site event: %w", err)
	}
	return nil
}

// QueryEvents returns the agent's events that overlap [since, until), oldest
// first: those that started before until and had not ended by since.
func (s *Store) QueryEvents(agentID string, since, until time.Time) ([]SiteEvent, error) {
	var rows []siteEventRow
	err := s.db.Select(&rows, `
		SELECT id, agent_id, battery_name, kind, detail, device, code, level, started_at, ended_at
		FROM site_events
		WHERE agent_id = ? AND started_at < ? AND (ended_at IS NULL OR ended_at > ?)
		ORDER BY started_at ASC, id ASC`,
		agentID, until.UTC().Format(time.RFC3339), since.UTC().Format(time.RFC3339))
	if err != nil {
		return nil, fmt.Errorf("query site events: %w", err)
	}
	out := make([]SiteEvent, len(rows))
	for i, r := range rows {
		out[i] = r.event()
	}
	return out, nil
}

// OpenEvents returns the agent's active events.
func (s *Store) OpenEvents(agentID string) ([]SiteEvent, error) {
	var rows []siteEventRow
	err := s.db.Select(&rows, `
		SELECT id, agent_id, battery_name, kind, detail, device, code, level, started_at, ended_at
		FROM site_events
		WHERE agent_id = ? AND ended_at IS NULL
		ORDER BY started_at ASC, id ASC`, agentID)
	if err != nil {
		return nil, fmt.Errorf("query open site events: %w", err)
	}
	out := make([]SiteEvent, len(rows))
	for i, r := range rows {
		out[i] = r.event()
	}
	return out, nil
}

// OpenVendorEvent records the start of a vendor alarm unless the same alarm of
// the same device is already open for the battery. It reports whether a row was
// added, so the caller notifies only on a real start.
func (s *Store) OpenVendorEvent(agentID, battery, kind, device, code, level, name string, at time.Time) (bool, error) {
	res, err := s.db.Exec(`
		INSERT INTO site_events (agent_id, battery_name, kind, detail, device, code, level, started_at)
		SELECT ?, ?, ?, ?, ?, ?, ?, ?
		WHERE NOT EXISTS (
			SELECT 1 FROM site_events
			WHERE agent_id = ? AND battery_name = ? AND kind = ? AND device = ? AND code = ? AND ended_at IS NULL
		)`,
		agentID, battery, kind, name, device, code, level, at.UTC().Format(time.RFC3339),
		agentID, battery, kind, device, code)
	if err != nil {
		return false, fmt.Errorf("open vendor event: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("open vendor event: %w", err)
	}
	return n > 0, nil
}

// CloseVendorEvent ends one open vendor alarm of the battery.
func (s *Store) CloseVendorEvent(agentID, battery, kind, device, code string, at time.Time) error {
	_, err := s.db.Exec(`UPDATE site_events SET ended_at = ?
		WHERE agent_id = ? AND battery_name = ? AND kind = ? AND device = ? AND code = ? AND ended_at IS NULL`,
		at.UTC().Format(time.RFC3339), agentID, battery, kind, device, code)
	if err != nil {
		return fmt.Errorf("close vendor event: %w", err)
	}
	return nil
}

// OpenBatteryEvents returns the battery's active events of one kind.
func (s *Store) OpenBatteryEvents(agentID, battery, kind string) ([]SiteEvent, error) {
	var rows []siteEventRow
	err := s.db.Select(&rows, `
		SELECT id, agent_id, battery_name, kind, detail, device, code, level, started_at, ended_at
		FROM site_events
		WHERE agent_id = ? AND battery_name = ? AND kind = ? AND ended_at IS NULL
		ORDER BY started_at ASC, id ASC`, agentID, battery, kind)
	if err != nil {
		return nil, fmt.Errorf("query open battery events: %w", err)
	}
	out := make([]SiteEvent, len(rows))
	for i, r := range rows {
		out[i] = r.event()
	}
	return out, nil
}
