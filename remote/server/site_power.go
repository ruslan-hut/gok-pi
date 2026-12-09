package server

import (
	"encoding/json"
	"log/slog"
	"math"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Site power for evsys (GET /api/site-power).
//
// evsys polls this every ~10s to budget its chargers against the site's grid
// contract. The grid meter bills the peak of the import averaged over each
// 15-minute window of the UTC clock (:00/:15/:30/:45), so besides the latest
// frame the endpoint reports the import energy accumulated in the window in
// progress, integrated from the frames the agent sent.
const (
	// sitePowerQuarter is the meter's averaging window.
	sitePowerQuarter = 15 * time.Minute

	// sitePowerFreshFor is how old a frame may be and still count as current.
	// Agents send a frame every ~10s.
	sitePowerFreshFor = 60 * time.Second

	// sitePowerMaxHold is how long one frame's power is assumed to last when the
	// next frame is late. Beyond it the window has a gap: the energy is not
	// counted and quarter_coverage drops below 1.
	sitePowerMaxHold = 30 * time.Second
)

// sitePowerSample is a fresh frame's grid import, as used for integration.
type sitePowerSample struct {
	at      time.Time
	importW float64
}

// sitePowerStream is the state of one battery on one agent.
type sitePowerStream struct {
	latest   TelemetrySnapshot // newest frame by measured time, whatever its status
	latestAt time.Time

	last    sitePowerSample // newest fresh frame; its power holds until the next one
	hasLast bool

	quarterStart   time.Time     // window the accumulator covers
	quarterWh      float64       // import energy between frames inside the window
	quarterCovered time.Duration // part of the window those frames cover
}

// sitePowerTracker keeps the latest frame and the 15-minute import integral per
// battery. Unlike agentConnection.telemetry it survives a disconnect, so evsys
// still gets the last known values (with fresh=false) while an agent is away.
type sitePowerTracker struct {
	mu      sync.Mutex
	streams map[streamKey]*sitePowerStream
}

func newSitePowerTracker() *sitePowerTracker {
	return &sitePowerTracker{streams: make(map[streamKey]*sitePowerStream)}
}

// netImportW flips the agent's grid sign (+ export, − import) to + import.
func netImportW(snap TelemetrySnapshot) float64 {
	if snap.GridFeedInW == 0 {
		return 0 // not -0
	}
	return -snap.GridFeedInW
}

// gridImportW is the import alone, as the meter's import register counts it.
func gridImportW(snap TelemetrySnapshot) float64 {
	return math.Max(0, netImportW(snap))
}

// Observe folds one frame in. Frames are placed by their own timestamp, so
// telemetry replayed from an agent's spool after a reconnect fills the gap it
// left; a frame older than one already seen is ignored.
func (t *sitePowerTracker) Observe(agentID string, snap TelemetrySnapshot, now time.Time) {
	if t == nil || agentID == "" || snap.Name == "" {
		return
	}
	at := snap.UpdatedAt.UTC()
	if at.IsZero() {
		at = now.UTC()
	}
	key := streamKey{agentID: agentID, battery: snap.Name}

	t.mu.Lock()
	defer t.mu.Unlock()

	stream, ok := t.streams[key]
	if !ok {
		stream = &sitePowerStream{}
		t.streams[key] = stream
	}
	if !stream.latestAt.IsZero() && at.Before(stream.latestAt) {
		return
	}
	stream.latest = snap
	stream.latestAt = at

	if stream.hasLast {
		if !at.After(stream.last.at) {
			return // the same frame again
		}
		stream.hold(stream.last, at)
	}
	if !isFreshReading(snap) {
		// The battery is unreachable and the values are a repeat, not a
		// measurement: the previous frame holds only until now.
		stream.hasLast = false
		return
	}
	stream.last = sitePowerSample{at: at, importW: gridImportW(snap)}
	stream.hasLast = true
	stream.roll(at.Truncate(sitePowerQuarter))
}

// hold adds sample's power from its time until `until`, at most sitePowerMaxHold,
// split across window boundaries.
func (s *sitePowerStream) hold(sample sitePowerSample, until time.Time) {
	end := sample.at.Add(sitePowerMaxHold)
	if until.Before(end) {
		end = until
	}
	for from := sample.at; from.Before(end); {
		quarter := from.Truncate(sitePowerQuarter)
		to := quarter.Add(sitePowerQuarter)
		if end.Before(to) {
			to = end
		}
		if s.roll(quarter) {
			d := to.Sub(from)
			s.quarterWh += sample.importW * d.Hours()
			s.quarterCovered += d
		}
		from = to
	}
}

// roll moves the accumulator to quarter if that is newer and reports whether
// quarter is the accumulator's window (an older one is gone).
func (s *sitePowerStream) roll(quarter time.Time) bool {
	switch {
	case quarter.After(s.quarterStart):
		s.quarterStart = quarter
		s.quarterWh = 0
		s.quarterCovered = 0
		return true
	case quarter.Equal(s.quarterStart):
		return true
	default:
		return false
	}
}

// sitePowerView is a consistent read of one stream at a moment.
type sitePowerView struct {
	latest    TelemetrySnapshot
	latestAt  time.Time
	hasLatest bool

	reference    time.Time // the moment the window figures are for
	quarterStart time.Time
	quarterWh    float64
	coverage     float64
}

// View returns the stream's latest frame and the window in progress at now.
// The newest fresh frame's power is held up to now (at most sitePowerMaxHold),
// so energy and coverage are both "as of now" and agree with each other.
func (t *sitePowerTracker) View(agentID, battery string, now time.Time) (sitePowerView, bool) {
	if t == nil {
		return sitePowerView{}, false
	}
	t.mu.Lock()
	defer t.mu.Unlock()

	stream, ok := t.streams[streamKey{agentID: agentID, battery: battery}]
	if !ok {
		return sitePowerView{}, false
	}

	ref := now.UTC()
	// A Pi clock slightly ahead of ours must not put the frame in the future.
	if stream.hasLast && stream.last.at.After(ref) {
		ref = stream.last.at
	}
	quarter := ref.Truncate(sitePowerQuarter)

	var wh float64
	var covered time.Duration
	if stream.quarterStart.Equal(quarter) {
		wh, covered = stream.quarterWh, stream.quarterCovered
	}
	if stream.hasLast {
		from := stream.last.at
		if from.Before(quarter) {
			from = quarter
		}
		to := stream.last.at.Add(sitePowerMaxHold)
		if ref.Before(to) {
			to = ref
		}
		if to.After(from) {
			d := to.Sub(from)
			wh += stream.last.importW * d.Hours()
			covered += d
		}
	}

	var coverage float64
	if elapsed := ref.Sub(quarter); elapsed > 0 {
		coverage = math.Min(1, covered.Seconds()/elapsed.Seconds())
	} else if stream.hasLast && ref.Sub(stream.last.at) <= sitePowerMaxHold {
		coverage = 1 // the window has just begun and the data is current
	}

	return sitePowerView{
		latest:       stream.latest,
		latestAt:     stream.latestAt,
		hasLatest:    !stream.latestAt.IsZero(),
		reference:    ref,
		quarterStart: quarter,
		quarterWh:    wh,
		coverage:     coverage,
	}, true
}

// SitePowerResponse is the body of GET /api/site-power. Measurements are null
// when the server has no frame for the battery yet. Signs: battery_w is
// positive while discharging, grid_import_w positive while importing and
// negative while exporting. grid_import_quarter_wh counts import only.
type SitePowerResponse struct {
	AgentID string `json:"agent_id"`
	Battery string `json:"battery"`

	Soc             *float64   `json:"soc"`
	DischargeableWh *float64   `json:"dischargeable_wh"`
	BatteryW        *float64   `json:"battery_w"`
	PvW             *float64   `json:"pv_w"`
	GridImportW     *float64   `json:"grid_import_w"`
	LoadW           *float64   `json:"load_w"`
	Status          string     `json:"status,omitempty"`
	MeasuredAt      *time.Time `json:"measured_at"`

	Fresh            bool `json:"fresh"`
	AgentConnected   bool `json:"agent_connected"`
	TelemetryStalled bool `json:"telemetry_stalled"`

	QuarterStart        time.Time `json:"quarter_start"`
	GridImportQuarterWh float64   `json:"grid_import_quarter_wh"`
	QuarterCoverage     float64   `json:"quarter_coverage"`
	ServerTime          time.Time `json:"server_time"`
}

// handleSitePower serves GET /api/site-power?agent_id=…&battery=… to evsys.
// It is read-only and uses the evsys webhook token; like the webhook it does
// not exist while that token is unset.
func (s *Server) handleSitePower(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	token := strings.TrimSpace(s.cfg.ChargerWebhookToken)
	if token == "" {
		http.NotFound(w, r)
		return
	}
	if !validChargerToken(r.Header.Get("Authorization"), token) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	agentID := strings.TrimSpace(r.URL.Query().Get("agent_id"))
	battery := strings.TrimSpace(r.URL.Query().Get("battery"))
	if agentID == "" || battery == "" {
		http.Error(w, "agent_id and battery are required", http.StatusBadRequest)
		return
	}

	resp, ok := s.sitePowerResponse(agentID, battery, time.Now())
	if !ok {
		http.Error(w, "agent or battery not found", http.StatusNotFound)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if err := json.NewEncoder(w).Encode(resp); err != nil {
		s.log.With(slog.Any("error", err)).Error("encode site power response")
	}
}

// sitePowerResponse builds the answer for one battery, or reports that the
// agent or the battery is unknown.
func (s *Server) sitePowerResponse(agentID, battery string, now time.Time) (SitePowerResponse, bool) {
	s.agentsMu.RLock()
	agent, connected := s.agents[agentID]
	s.agentsMu.RUnlock()

	var stalled, liveBattery bool
	if connected {
		agent.mu.RLock()
		stalled = agent.telemetryStalled
		_, liveBattery = agent.telemetry[battery]
		agent.mu.RUnlock()
	}

	view, tracked := s.sitePower.View(agentID, battery, now)
	if !tracked && !liveBattery && !s.configuredBattery(agentID, battery) {
		return SitePowerResponse{}, false
	}

	now = now.UTC()
	resp := SitePowerResponse{
		AgentID:          agentID,
		Battery:          battery,
		AgentConnected:   connected,
		TelemetryStalled: stalled,
		QuarterStart:     now.Truncate(sitePowerQuarter),
		ServerTime:       now,
	}
	if !tracked {
		return resp, true
	}

	resp.QuarterStart = view.quarterStart
	resp.GridImportQuarterWh = roundTo(view.quarterWh, 1)
	resp.QuarterCoverage = roundTo(view.coverage, 3)
	if !view.hasLatest {
		return resp, true
	}

	snap := view.latest
	measuredAt := view.latestAt
	// USOC, the value the agent's controller works with (it has no RSOC
	// fallback either). Sonnen reports the two separately; the Huawei driver
	// fills both from the same register.
	resp.Soc = floatPtr(snap.USOC)
	resp.DischargeableWh = floatPtr(snap.RemainingCapacityWh)
	resp.BatteryW = floatPtr(snap.PacTotalW)
	resp.PvW = floatPtr(snap.ProductionW)
	resp.GridImportW = floatPtr(netImportW(snap))
	resp.LoadW = floatPtr(snap.ConsumptionW)
	resp.Status = snap.Status
	resp.MeasuredAt = &measuredAt

	age := now.Sub(measuredAt)
	resp.Fresh = connected && !stalled && isFreshReading(snap) &&
		age < sitePowerFreshFor && age > -sitePowerFreshFor
	return resp, true
}

// configuredBattery reports whether the agent's stored config has the battery.
func (s *Server) configuredBattery(agentID, battery string) bool {
	cfg, ok := s.configs.Get(agentID)
	if !ok {
		return false
	}
	for _, b := range cfg.Batteries {
		if b.Name == battery {
			return true
		}
	}
	return false
}

func floatPtr(v float64) *float64 { return &v }

func roundTo(v float64, decimals int) float64 {
	p := math.Pow(10, float64(decimals))
	return math.Round(v*p) / p
}

// Batteries returns the batteries of an agent that have sent a frame.
func (t *sitePowerTracker) Batteries(agentID string) []string {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []string
	for key := range t.streams {
		if key.agentID == agentID {
			out = append(out, key.battery)
		}
	}
	return out
}
