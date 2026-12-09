package server

import (
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"time"

	"gok-pi/remote/server/sessiondb"
)

// eventAgentDeleted marks the deletion of an agent in its event history.
const eventAgentDeleted = "agent_deleted"

// agentPresences remembers agents the server has no connection to: when each
// was last heard from and how it described itself. It is kept in sessions.db so
// that the list survives a restart (doc/agent-lifecycle.md).
type agentPresences struct {
	mu    sync.Mutex
	known map[string]sessiondb.AgentPresence
}

func newAgentPresences(db *sessiondb.Store, log *slog.Logger) *agentPresences {
	p := &agentPresences{known: map[string]sessiondb.AgentPresence{}}
	if db == nil {
		return p
	}
	rows, err := db.AgentPresences()
	if err != nil {
		log.Warn("load agent presence", slog.Any("error", err))
		return p
	}
	for _, r := range rows {
		p.known[r.AgentID] = r
	}
	return p
}

func (p *agentPresences) get(agentID string) (sessiondb.AgentPresence, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	a, ok := p.known[agentID]
	return a, ok
}

func (p *agentPresences) set(a sessiondb.AgentPresence) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if cur, ok := p.known[a.AgentID]; ok && cur.LastSeen.After(a.LastSeen) {
		return
	}
	p.known[a.AgentID] = a
}

// recorded returns the agents with a presence of their own, not one guessed
// from telemetry history: those are the agents connected at some point.
func (p *agentPresences) recorded() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]string, 0, len(p.known))
	for id, a := range p.known {
		if a.Recorded {
			out = append(out, id)
		}
	}
	return out
}

func (p *agentPresences) forget(agentID string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.known, agentID)
}

func presenceOf(s AgentSummary, now time.Time) sessiondb.AgentPresence {
	at := s.LastSeen
	if at.IsZero() {
		at = now
	}
	return sessiondb.AgentPresence{
		AgentID: s.Agent.ID, LastSeen: at.UTC().Truncate(time.Second),
		Env: s.Agent.Env, Hostname: s.Agent.Hostname, Version: s.Agent.Version,
		Recorded: true,
	}
}

// rememberAgents records the given agents as seen, in memory and in the store.
func (s *Server) rememberAgents(summaries []AgentSummary, now time.Time) {
	rows := make([]sessiondb.AgentPresence, 0, len(summaries))
	for _, sum := range summaries {
		a := presenceOf(sum, now)
		s.presence.set(a)
		rows = append(rows, a)
	}
	if s.db == nil {
		return
	}
	if err := s.db.SaveAgentPresence(rows); err != nil {
		s.log.Warn("save agent presence", slog.Any("error", err))
	}
}

// rememberConnected records every connected agent as seen now, so a restart
// knows when each was last heard from.
func (s *Server) rememberConnected(now time.Time) {
	agents := s.connectedAgents()
	summaries := make([]AgentSummary, 0, len(agents))
	for _, a := range agents {
		summaries = append(summaries, a.summary())
	}
	s.rememberAgents(summaries, now)
}

// offlineSummary describes an agent the server knows but is not connected to.
func (s *Server) offlineSummary(agentID string) AgentSummary {
	sum := AgentSummary{
		Agent:     AgentDescriptor{ID: agentID},
		Telemetry: map[string]TelemetrySnapshot{},
	}
	if a, ok := s.presence.get(agentID); ok {
		sum.LastSeen = a.LastSeen
		sum.Agent.Env, sum.Agent.Hostname, sum.Agent.Version = a.Env, a.Hostname, a.Version
	}
	if sum.Agent.Env == "" {
		if cfg, ok := s.configs.Get(agentID); ok {
			sum.Agent.Env = cfg.Env
		}
	}
	return sum
}

// knownAgentIDs is every agent the UI lists: stored configs and agents that
// were connected at some point, connected or not.
func (s *Server) knownAgentIDs() []string {
	ids := append(s.configs.agentIDs(), s.presence.recorded()...)
	slices.Sort(ids)
	return slices.Compact(ids)
}

func (s *Server) isConnected(agentID string) bool {
	s.agentsMu.RLock()
	defer s.agentsMu.RUnlock()
	_, ok := s.agents[agentID]
	return ok
}

// AgentDeleted is the answer to DELETE /api/agents/{id}: what went with it.
type AgentDeleted struct {
	AgentID      string `json:"agent_id"`
	Config       bool   `json:"config"`
	ChargerLinks int    `json:"charger_links"`
}

// handleAgentDelete removes an agent the server has no connection to, with
// what is kept for it outside sessions.db; the history stays. Admin only, by
// the route's method. A connected agent is refused: it would only come back.
func (s *Server) handleAgentDelete(w http.ResponseWriter, r *http.Request, agentID string) {
	if s.isConnected(agentID) {
		http.Error(w, "agent is connected", http.StatusConflict)
		return
	}
	if !slices.Contains(s.knownAgentIDs(), agentID) {
		http.Error(w, "agent not found", http.StatusNotFound)
		return
	}
	me, _, _ := s.auth.authenticate(r.Header.Get(headerAuthToken))
	log := s.log.With(slog.String("agent", agentID), slog.String("by", me.Username))
	now := time.Now()

	res := AgentDeleted{AgentID: agentID}
	var err error
	if res.Config, err = s.configs.Delete(agentID); err != nil {
		log.Error("delete agent config", slog.Any("error", err))
		http.Error(w, "delete config failed", http.StatusInternalServerError)
		return
	}
	if res.ChargerLinks, err = s.chargerLinks.RemoveAgent(agentID); err != nil {
		log.Error("delete agent charger links", slog.Any("error", err))
		http.Error(w, "delete charger links failed", http.StatusInternalServerError)
		return
	}
	if err := s.emailScheduler.Forget(agentID); err != nil {
		log.Warn("forget agent email state", slog.Any("error", err))
	}
	s.agentWatch.forget(agentID)
	s.events.agentGone(agentID, now)
	s.vendorAlarms.forget(agentID)
	s.presence.forget(agentID)
	if s.db != nil {
		if err := s.db.DeleteAgentPresence(agentID); err != nil {
			log.Warn("delete agent presence", slog.Any("error", err))
		}
		if err := s.db.CloseAgentEvents(agentID, now); err != nil {
			log.Warn("close agent events", slog.Any("error", err))
		}
		if err := s.db.RecordEvent(agentID, eventAgentDeleted, me.Username, now); err != nil {
			log.Warn("record agent deletion", slog.Any("error", err))
		}
	}

	log.Info("agent deleted", slog.Bool("config", res.Config), slog.Int("charger_links", res.ChargerLinks))
	s.broadcastAgentRemoved(agentID)

	writeJSON(w, s.log, res)
}
