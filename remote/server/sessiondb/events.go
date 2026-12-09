package sessiondb

import (
	"database/sql"
	"fmt"
	"time"

	"github.com/jmoiron/sqlx"
)

// SiteEvent is a fault the control server observed for an agent or one of its
// batteries: the agent offline, its telemetry stopped, a battery unreachable.
// BatteryName is empty for agent-level events. EndedAt is nil while the event
// is active.
//
// These are what the server itself can see. Vendor alarm words (Huawei) are not
// sent by the agent and are not here.
type SiteEvent struct {
	ID          int64      `json:"id"`
	AgentID     string     `json:"agent_id"`
	BatteryName string     `json:"battery,omitempty"`
	Kind        string     `json:"kind"`
	Detail      string     `json:"detail,omitempty"`
	StartedAt   time.Time  `json:"started_at"`
	EndedAt     *time.Time `json:"ended_at"`
}

type siteEventRow struct {
	ID          int64          `db:"id"`
	AgentID     string         `db:"agent_id"`
	BatteryName string         `db:"battery_name"`
	Kind        string         `db:"kind"`
	Detail      string         `db:"detail"`
	StartedAt   string         `db:"started_at"`
	EndedAt     sql.NullString `db:"ended_at"`
}

func (r siteEventRow) event() SiteEvent {
	ev := SiteEvent{
		ID: r.ID, AgentID: r.AgentID, BatteryName: r.BatteryName,
		Kind: r.Kind, Detail: r.Detail,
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

// QueryEvents returns the agent's events that overlap [since, until), oldest
// first: those that started before until and had not ended by since.
func (s *Store) QueryEvents(agentID string, since, until time.Time) ([]SiteEvent, error) {
	var rows []siteEventRow
	err := s.db.Select(&rows, `
		SELECT id, agent_id, battery_name, kind, detail, started_at, ended_at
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
		SELECT id, agent_id, battery_name, kind, detail, started_at, ended_at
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
