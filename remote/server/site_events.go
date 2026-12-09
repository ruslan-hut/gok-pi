package server

import (
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"time"

	"gok-pi/remote/server/sessiondb"
)

// Site events (P-188): faults the control server can see for itself, stored in
// site_events and served as alarms by the service API. The batteries' own
// alarms go to the same table through vendorAlarmLog (P-192).
const (
	eventAgentOffline       = "agent_offline"
	eventTelemetryStalled   = "telemetry_stalled"
	eventBatteryUnreachable = "battery_unreachable"

	// batteryStatusDisabled is the status the agent reports for a battery that
	// is switched off in its config: not a fault.
	batteryStatusDisabled = "Disabled"

	// batteryUnreachableAfter is how long a battery must keep reporting a
	// failed read before it counts as an event, so a single lost poll does not.
	batteryUnreachableAfter = 2 * time.Minute
)

// reachState is one battery's run of failed reads.
type reachState struct {
	badSince time.Time // first frame of the current bad run; zero while healthy
	status   string
	opened   bool // an event was opened for this run
}

// siteEventLog turns state transitions into stored events. Agent-level events
// come from existing transitions (outage alert, telemetry stall); battery
// reachability is tracked here from the frames' status.
type siteEventLog struct {
	s *Server

	mu    sync.Mutex
	reach map[streamKey]*reachState
}

func newSiteEventLog(s *Server) *siteEventLog {
	return &siteEventLog{s: s, reach: make(map[streamKey]*reachState)}
}

func (e *siteEventLog) open(agentID, battery, kind, detail string, at time.Time) {
	if e == nil || e.s.db == nil {
		return
	}
	if err := e.s.db.OpenEvent(agentID, battery, kind, detail, at); err != nil {
		e.s.log.Warn("site event: open", slog.String("agent", agentID), slog.String("kind", kind), slog.Any("error", err))
	}
}

func (e *siteEventLog) close(agentID, battery, kind string, allBatteries bool, at time.Time) {
	if e == nil || e.s.db == nil {
		return
	}
	if err := e.s.db.CloseEvents(agentID, battery, kind, allBatteries, at); err != nil {
		e.s.log.Warn("site event: close", slog.String("agent", agentID), slog.String("kind", kind), slog.Any("error", err))
	}
}

// observeFrame tracks whether a battery's reads succeed. The first frame after
// a server start or a reconnect also closes an event left open before it.
func (e *siteEventLog) observeFrame(agentID string, snap TelemetrySnapshot, now time.Time) {
	if e == nil || agentID == "" || snap.Name == "" {
		return
	}
	at := snap.UpdatedAt
	if at.IsZero() {
		at = now
	}
	key := streamKey{agentID: agentID, battery: snap.Name}

	e.mu.Lock()
	st, known := e.reach[key]
	if !known {
		st = &reachState{}
		e.reach[key] = st
	}
	var openAt time.Time
	var detail string
	closeOpen := false
	if isFreshReading(snap) || snap.Status == batteryStatusDisabled {
		closeOpen = !known || st.opened
		*st = reachState{}
	} else {
		if st.badSince.IsZero() {
			st.badSince = at
		}
		st.status = snap.Status
		if !st.opened && at.Sub(st.badSince) >= batteryUnreachableAfter {
			st.opened = true
			openAt, detail = st.badSince, st.status
		}
	}
	e.mu.Unlock()

	if closeOpen {
		e.close(agentID, snap.Name, eventBatteryUnreachable, false, at)
	}
	if !openAt.IsZero() {
		e.open(agentID, snap.Name, eventBatteryUnreachable, detail, openAt)
	}
}

// reconcile closes agent-level events that no longer hold. Opening and closing
// run on different goroutines (the tick and the connection), so a close can
// land just before the open it was meant for; this repairs that on the next
// tick.
func (e *siteEventLog) reconcile(agents []*agentConnection, now time.Time) {
	if e == nil {
		return
	}
	for _, a := range agents {
		a.mu.RLock()
		stalled := a.telemetryStalled
		a.mu.RUnlock()
		e.close(a.id, "", eventAgentOffline, true, now)
		if !stalled {
			e.close(a.id, "", eventTelemetryStalled, true, now)
		}
	}
}

// agentGone closes what can no longer be observed once an agent disconnects:
// its telemetry stall and its batteries' reachability. The outage itself is
// opened later, if it lasts (agentOfflineAfter).
func (e *siteEventLog) agentGone(agentID string, now time.Time) {
	if e == nil {
		return
	}
	e.mu.Lock()
	for key := range e.reach {
		if key.agentID == agentID {
			delete(e.reach, key)
		}
	}
	e.mu.Unlock()
	e.close(agentID, "", eventTelemetryStalled, true, now)
	e.close(agentID, "", eventBatteryUnreachable, true, now)
}

// agentEventsDefaultRange is what GET /api/agents/{id}/events covers without
// from and to.
const agentEventsDefaultRange = 30 * 24 * time.Hour

// handleAgentEvents serves the agent's events for the Service tab: every kind,
// vendor alarms included, that overlaps [from, to), newest first. from and to
// are RFC 3339; the default is the last 30 days.
func (s *Server) handleAgentEvents(w http.ResponseWriter, r *http.Request, agentID string) {
	now := time.Now().UTC()
	from, to := now.Add(-agentEventsDefaultRange), now.Add(time.Minute)
	for name, dst := range map[string]*time.Time{"from": &from, "to": &to} {
		v := r.URL.Query().Get(name)
		if v == "" {
			continue
		}
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			http.Error(w, name+": want RFC 3339", http.StatusBadRequest)
			return
		}
		*dst = t
	}
	if !from.Before(to) {
		http.Error(w, "from must be before to", http.StatusBadRequest)
		return
	}

	events := []sessiondb.SiteEvent{}
	if s.db != nil {
		got, err := s.db.QueryEvents(agentID, from, to)
		if err != nil {
			s.log.Error("agent events", slog.String("agent", agentID), slog.Any("error", err))
			http.Error(w, "query failed", http.StatusInternalServerError)
			return
		}
		slices.Reverse(got)
		events = append(events, got...)
	}
	writeJSON(w, s.log, struct {
		Events []sessiondb.SiteEvent `json:"events"`
	}{events})
}
