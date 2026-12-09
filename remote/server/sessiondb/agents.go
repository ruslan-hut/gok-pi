package sessiondb

import (
	"fmt"
	"time"

	"github.com/jmoiron/sqlx"
)

// AgentPresence is what the control server remembers about an agent between
// connections: when it was last heard from and how it described itself.
type AgentPresence struct {
	AgentID  string
	LastSeen time.Time
	Env      string
	Hostname string
	Version  string

	// Recorded is false for an agent known only from its telemetry history.
	Recorded bool
}

type agentPresenceRow struct {
	AgentID  string `db:"agent_id"`
	LastSeen string `db:"last_seen"`
	Env      string `db:"env"`
	Hostname string `db:"hostname"`
	Version  string `db:"version"`
	Recorded bool   `db:"recorded"`
}

func migrateAgents(db *sqlx.DB) error {
	_, err := db.Exec(`
		CREATE TABLE IF NOT EXISTS agent_presence (
			agent_id  TEXT PRIMARY KEY,
			last_seen TEXT NOT NULL,
			env       TEXT NOT NULL DEFAULT '',
			hostname  TEXT NOT NULL DEFAULT '',
			version   TEXT NOT NULL DEFAULT ''
		)`)
	return err
}

// SaveAgentPresence records agents as seen. A row only moves forward in time,
// so a late write cannot set an agent back.
func (s *Store) SaveAgentPresence(agents []AgentPresence) error {
	if len(agents) == 0 {
		return nil
	}
	tx, err := s.db.Beginx()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, a := range agents {
		_, err := tx.Exec(`
			INSERT INTO agent_presence (agent_id, last_seen, env, hostname, version)
			VALUES (?, ?, ?, ?, ?)
			ON CONFLICT (agent_id) DO UPDATE SET
				last_seen = excluded.last_seen, env = excluded.env,
				hostname = excluded.hostname, version = excluded.version
			WHERE excluded.last_seen >= agent_presence.last_seen`,
			a.AgentID, a.LastSeen.UTC().Format(time.RFC3339), a.Env, a.Hostname, a.Version)
		if err != nil {
			return fmt.Errorf("save presence of %s: %w", a.AgentID, err)
		}
	}
	return tx.Commit()
}

// AgentPresences returns every agent the store has seen. An agent that has no
// presence row yet (it was last connected before the table existed) gets the
// minute of its latest telemetry, without a description.
func (s *Store) AgentPresences() ([]AgentPresence, error) {
	var rows []agentPresenceRow
	err := s.db.Select(&rows, `
		SELECT agent_id, last_seen, env, hostname, version, 1 AS recorded FROM agent_presence
		UNION ALL
		SELECT agent_id, MAX(bucket), '', '', '', 0 FROM telemetry_history
		WHERE agent_id NOT IN (SELECT agent_id FROM agent_presence)
		GROUP BY agent_id`)
	if err != nil {
		return nil, err
	}
	out := make([]AgentPresence, 0, len(rows))
	for _, r := range rows {
		at, err := time.Parse(time.RFC3339, r.LastSeen)
		if err != nil {
			continue
		}
		out = append(out, AgentPresence{AgentID: r.AgentID, LastSeen: at, Env: r.Env, Hostname: r.Hostname, Version: r.Version, Recorded: r.Recorded})
	}
	return out, nil
}

// DeleteAgentPresence forgets an agent's presence. Its history stays.
func (s *Store) DeleteAgentPresence(agentID string) error {
	_, err := s.db.Exec(`DELETE FROM agent_presence WHERE agent_id = ?`, agentID)
	return err
}
