package server

import (
	"log/slog"
	"sync"
	"time"
)

// Site events (P-188): faults the control server can see for itself, stored in
// site_events and served as alarms by the service API. Vendor alarm words are
// not among them: the agent does not send them.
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
