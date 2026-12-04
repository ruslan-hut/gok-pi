package server

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"gok-pi/battery/entity"
)

// base is a window boundary: 10:00:00 UTC.
var sitePowerBase = time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)

func spAt(d time.Duration) time.Time { return sitePowerBase.Add(d) }

// frame is a Connected frame of battery "ess" with the given grid power
// (agent sign: + export, − import).
func spFrame(t time.Time, gridFeedInW float64) TelemetrySnapshot {
	return TelemetrySnapshot{
		Name:        "ess",
		Status:      "Connected",
		GridFeedInW: gridFeedInW,
		UpdatedAt:   t,
	}
}

// frames returns a frame every step in [from, to] with a constant grid power.
func spFrames(from, to, step time.Duration, gridFeedInW float64) []TelemetrySnapshot {
	var out []TelemetrySnapshot
	for d := from; d <= to; d += step {
		out = append(out, spFrame(spAt(d), gridFeedInW))
	}
	return out
}

func concat(parts ...[]TelemetrySnapshot) []TelemetrySnapshot {
	var out []TelemetrySnapshot
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

func TestSitePowerQuarterWindow(t *testing.T) {
	const s10 = 10 * time.Second

	disconnected := spFrame(spAt(2*time.Minute+10*time.Second), -40000)
	disconnected.Status = "Disconnected"

	tests := []struct {
		name         string
		frames       []TelemetrySnapshot
		now          time.Time
		wantQuarter  time.Time
		wantWh       float64
		wantCoverage float64
	}{
		{
			name:         "steady import, full coverage",
			frames:       spFrames(0, 5*time.Minute, s10, -50000),
			now:          spAt(5 * time.Minute),
			wantQuarter:  spAt(0),
			wantWh:       50000 * 5.0 / 60,
			wantCoverage: 1,
		},
		{
			name:         "last frame held until now",
			frames:       spFrames(0, 5*time.Minute, s10, -50000),
			now:          spAt(5*time.Minute + 7*time.Second),
			wantQuarter:  spAt(0),
			wantWh:       50000 * (5*60 + 7) / 3600.0,
			wantCoverage: 1,
		},
		{
			name: "window transition keeps only the new window",
			frames: concat(
				spFrames(13*time.Minute, 15*time.Minute-5*time.Second, s10, -90000),
				spFrames(15*time.Minute+5*time.Second, 16*time.Minute+5*time.Second, s10, -60000),
			),
			now:         spAt(16*time.Minute + 5*time.Second),
			wantQuarter: spAt(15 * time.Minute),
			// 14:55 frame holds 5 s into the new window at 90 kW, then 60 kW.
			wantWh:       (90000*5 + 60000*60) / 3600.0,
			wantCoverage: 1,
		},
		{
			name:         "window just begun, previous frame still holding",
			frames:       spFrames(14*time.Minute, 14*time.Minute+58*time.Second, 2*time.Second, -36000),
			now:          spAt(15*time.Minute + 3*time.Second),
			wantQuarter:  spAt(15 * time.Minute),
			wantWh:       36000 * 3 / 3600.0,
			wantCoverage: 1,
		},
		{
			name:         "window boundary exactly",
			frames:       spFrames(14*time.Minute, 15*time.Minute, s10, -36000),
			now:          spAt(15 * time.Minute),
			wantQuarter:  spAt(15 * time.Minute),
			wantWh:       0,
			wantCoverage: 1,
		},
		{
			name: "gap in frames lowers coverage",
			frames: concat(
				spFrames(0, 2*time.Minute, s10, -30000),
				spFrames(4*time.Minute, 5*time.Minute, s10, -30000),
			),
			now:         spAt(5 * time.Minute),
			wantQuarter: spAt(0),
			// 2 min + 30 s hold + 1 min = 3.5 of 5 min.
			wantWh:       30000 * 3.5 / 60,
			wantCoverage: 0.7,
		},
		{
			name:         "frames stopped: tail beyond the hold is not counted",
			frames:       spFrames(0, 2*time.Minute, s10, -30000),
			now:          spAt(5 * time.Minute),
			wantQuarter:  spAt(0),
			wantWh:       30000 * 2.5 / 60,
			wantCoverage: 0.5,
		},
		{
			name:         "export counts no import energy",
			frames:       spFrames(0, 5*time.Minute, s10, 20000),
			now:          spAt(5 * time.Minute),
			wantQuarter:  spAt(0),
			wantWh:       0,
			wantCoverage: 1,
		},
		{
			name: "import then export",
			frames: concat(
				spFrames(0, 2*time.Minute-s10, s10, -60000),
				spFrames(2*time.Minute, 4*time.Minute, s10, 10000),
			),
			now:          spAt(4 * time.Minute),
			wantQuarter:  spAt(0),
			wantWh:       60000 * 2.0 / 60,
			wantCoverage: 1,
		},
		{
			name: "unreachable battery ends the hold",
			frames: append(
				spFrames(0, 2*time.Minute, s10, -40000),
				disconnected,
			),
			now:         spAt(3 * time.Minute),
			wantQuarter: spAt(0),
			// The 2:00 frame holds only until the 2:10 frame says the battery is gone.
			wantWh:       40000 * (2*60 + 10) / 3600.0,
			wantCoverage: (2*60 + 10) / 180.0,
		},
		{
			name:         "no frame in this window",
			frames:       spFrames(0, 2*time.Minute, s10, -40000),
			now:          spAt(20 * time.Minute),
			wantQuarter:  spAt(15 * time.Minute),
			wantWh:       0,
			wantCoverage: 0,
		},
		{
			name: "older and repeated frames are ignored",
			frames: concat(
				spFrames(0, 3*time.Minute, s10, -30000),
				[]TelemetrySnapshot{spFrame(spAt(time.Minute), -900000), spFrame(spAt(3*time.Minute), -900000)},
			),
			now:          spAt(3 * time.Minute),
			wantQuarter:  spAt(0),
			wantWh:       30000 * 3.0 / 60,
			wantCoverage: 1,
		},
		{
			name: "frames without a timestamp use arrival time",
			frames: func() []TelemetrySnapshot {
				f := spFrames(0, time.Minute, s10, -30000)
				for i := range f {
					f[i].UpdatedAt = time.Time{}
				}
				return f
			}(),
			now:          spAt(time.Minute),
			wantQuarter:  spAt(0),
			wantWh:       30000 * 1.0 / 60,
			wantCoverage: 1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tr := newSitePowerTracker()
			for i, f := range tc.frames {
				arrival := f.UpdatedAt
				if arrival.IsZero() {
					arrival = spAt(time.Duration(i) * s10) // frames arrive 10 s apart
				}
				tr.Observe("agent-1", f, arrival)
			}

			view, ok := tr.View("agent-1", "ess", tc.now)
			if !ok {
				t.Fatal("stream not found")
			}
			if !view.quarterStart.Equal(tc.wantQuarter) {
				t.Errorf("quarter_start = %s, want %s", view.quarterStart, tc.wantQuarter)
			}
			if math.Abs(view.quarterWh-tc.wantWh) > 0.01 {
				t.Errorf("quarter Wh = %.3f, want %.3f", view.quarterWh, tc.wantWh)
			}
			if math.Abs(view.coverage-tc.wantCoverage) > 0.001 {
				t.Errorf("coverage = %.4f, want %.4f", view.coverage, tc.wantCoverage)
			}
		})
	}
}

func TestSitePowerSpoolReplayFillsGap(t *testing.T) {
	tr := newSitePowerTracker()
	live := spFrames(0, time.Minute, 10*time.Second, -30000)
	for _, f := range live {
		tr.Observe("agent-1", f, f.UpdatedAt)
	}
	// Agent was away 1:00–4:00 and replays its spool on reconnect, in order.
	for _, f := range spFrames(time.Minute+10*time.Second, 4*time.Minute, 10*time.Second, -30000) {
		tr.Observe("agent-1", f, spAt(4*time.Minute))
	}
	view, _ := tr.View("agent-1", "ess", spAt(4*time.Minute))
	if math.Abs(view.coverage-1) > 0.001 {
		t.Errorf("coverage = %.4f, want 1", view.coverage)
	}
	if want := 30000 * 4.0 / 60; math.Abs(view.quarterWh-want) > 0.01 {
		t.Errorf("quarter Wh = %.3f, want %.3f", view.quarterWh, want)
	}
}

func TestSitePowerStreamsAreSeparate(t *testing.T) {
	tr := newSitePowerTracker()
	tr.Observe("agent-1", spFrame(spAt(0), -10000), spAt(0))
	if _, ok := tr.View("agent-2", "ess", spAt(0)); ok {
		t.Error("another agent's battery must not be found")
	}
	if _, ok := tr.View("agent-1", "other", spAt(0)); ok {
		t.Error("another battery must not be found")
	}
}

// --- HTTP ---

func newSitePowerTestServer(t *testing.T, token string) *Server {
	t.Helper()
	dir := chargerTempDir(t)
	return New(Config{
		ChargerWebhookToken: token,
		ChargerLinks:        filepath.Join(dir, "charger-links.json"),
		ChargerSessions:     filepath.Join(dir, "charger-sessions.json"),
		ConfigStore:         filepath.Join(dir, "agent-configs.json"),
		SessionDB:           filepath.Join(dir, "sessions.db"),
	}, testLogger())
}

func connectTestAgent(srv *Server, id string) *agentConnection {
	agent := &agentConnection{
		id:        id,
		s:         srv,
		send:      make(chan interface{}, 32),
		done:      make(chan struct{}),
		telemetry: make(map[string]TelemetrySnapshot),
	}
	srv.agentsMu.Lock()
	srv.agents[id] = agent
	srv.agentsMu.Unlock()
	return agent
}

func getSitePower(srv *Server, query, auth string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "/api/site-power"+query, nil)
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	rec := httptest.NewRecorder()
	srv.handleSitePower(rec, req)
	return rec
}

func TestSitePowerAuth(t *testing.T) {
	srv := newSitePowerTestServer(t, testChargerToken)
	agent := connectTestAgent(srv, "agent-1")
	agent.updateTelemetry(AgentTelemetry{Snapshot: spFrame(time.Now(), -1000)})
	const q = "?agent_id=agent-1&battery=ess"

	tests := []struct {
		name string
		auth string
		want int
	}{
		{"no header", "", http.StatusUnauthorized},
		{"wrong token", "Token nope", http.StatusUnauthorized},
		{"wrong scheme", "Bearer " + testChargerToken, http.StatusUnauthorized},
		{"token scheme", "Token " + testChargerToken, http.StatusOK},
		{"bare secret", testChargerToken, http.StatusOK},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if rec := getSitePower(srv, q, tc.auth); rec.Code != tc.want {
				t.Errorf("status = %d, want %d", rec.Code, tc.want)
			}
		})
	}

	t.Run("token not configured", func(t *testing.T) {
		off := newSitePowerTestServer(t, "  ")
		if rec := getSitePower(off, q, "Token "+testChargerToken); rec.Code != http.StatusNotFound {
			t.Errorf("status = %d, want 404", rec.Code)
		}
		if rec := getSitePower(off, q, ""); rec.Code != http.StatusNotFound {
			t.Errorf("status = %d, want 404", rec.Code)
		}
	})

	t.Run("method", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/site-power"+q, nil)
		req.Header.Set("Authorization", "Token "+testChargerToken)
		rec := httptest.NewRecorder()
		srv.handleSitePower(rec, req)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("status = %d, want 405", rec.Code)
		}
	})
}

func TestSitePowerLookup(t *testing.T) {
	srv := newSitePowerTestServer(t, testChargerToken)
	agent := connectTestAgent(srv, "agent-1")
	agent.updateTelemetry(AgentTelemetry{Snapshot: spFrame(time.Now(), -1000)})
	if _, _, err := srv.configs.Seed("agent-off", []entity.BatteryConfig{{Name: "ess"}}, nil, time.Now()); err != nil {
		t.Fatalf("seed config: %v", err)
	}
	auth := "Token " + testChargerToken

	tests := []struct {
		name  string
		query string
		want  int
	}{
		{"missing agent_id", "?battery=ess", http.StatusBadRequest},
		{"missing battery", "?agent_id=agent-1", http.StatusBadRequest},
		{"unknown agent", "?agent_id=nobody&battery=ess", http.StatusNotFound},
		{"unknown battery", "?agent_id=agent-1&battery=other", http.StatusNotFound},
		{"known battery", "?agent_id=agent-1&battery=ess", http.StatusOK},
		{"configured, never connected", "?agent_id=agent-off&battery=ess", http.StatusOK},
		{"configured agent, unknown battery", "?agent_id=agent-off&battery=other", http.StatusNotFound},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if rec := getSitePower(srv, tc.query, auth); rec.Code != tc.want {
				t.Errorf("status = %d, want %d (%s)", rec.Code, tc.want, rec.Body.String())
			}
		})
	}

	t.Run("never connected has null values", func(t *testing.T) {
		rec := getSitePower(srv, "?agent_id=agent-off&battery=ess", auth)
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode: %v", err)
		}
		for _, k := range []string{"soc", "dischargeable_wh", "battery_w", "pv_w", "grid_import_w", "load_w", "measured_at"} {
			if v, ok := body[k]; !ok || v != nil {
				t.Errorf("%s = %v, want null", k, v)
			}
		}
		if body["fresh"] != false {
			t.Errorf("fresh = %v, want false", body["fresh"])
		}
	})
}

func TestSitePowerValuesAndSigns(t *testing.T) {
	srv := newSitePowerTestServer(t, testChargerToken)
	agent := connectTestAgent(srv, "agent-1")
	measured := time.Now().Add(-5 * time.Second).UTC().Truncate(time.Millisecond)
	agent.updateTelemetry(AgentTelemetry{Snapshot: TelemetrySnapshot{
		Name:                "ess",
		Status:              "Connected",
		RSOC:                57,
		USOC:                55.5, // soc is USOC, not RSOC
		RemainingCapacityWh: 210000,
		PacTotalW:           -8000, // charging
		ProductionW:         12000,
		GridFeedInW:         -45000, // importing 45 kW
		ConsumptionW:        49000,
		UpdatedAt:           measured,
	}})

	rec := getSitePower(srv, "?agent_id=agent-1&battery=ess", "Token "+testChargerToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var resp SitePowerResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	check := func(name string, got *float64, want float64) {
		t.Helper()
		if got == nil || *got != want {
			t.Errorf("%s = %v, want %v", name, got, want)
		}
	}
	check("soc", resp.Soc, 55.5)
	check("dischargeable_wh", resp.DischargeableWh, 210000)
	check("battery_w", resp.BatteryW, -8000)
	check("pv_w", resp.PvW, 12000)
	check("grid_import_w", resp.GridImportW, 45000)
	check("load_w", resp.LoadW, 49000)
	if resp.MeasuredAt == nil || !resp.MeasuredAt.Equal(measured) {
		t.Errorf("measured_at = %v, want %v (frame time, not request time)", resp.MeasuredAt, measured)
	}
	if !resp.Fresh || !resp.AgentConnected || resp.TelemetryStalled {
		t.Errorf("fresh=%v connected=%v stalled=%v, want true/true/false", resp.Fresh, resp.AgentConnected, resp.TelemetryStalled)
	}
	if resp.QuarterStart.Minute()%15 != 0 || resp.QuarterStart.Second() != 0 {
		t.Errorf("quarter_start %s is not on a 15-minute boundary", resp.QuarterStart)
	}
	if resp.QuarterStart.Location() != time.UTC {
		t.Errorf("quarter_start %s is not UTC", resp.QuarterStart)
	}

	// Export reads as negative grid_import_w.
	agent.updateTelemetry(AgentTelemetry{Snapshot: TelemetrySnapshot{
		Name: "ess", Status: "Connected", GridFeedInW: 7000, UpdatedAt: time.Now(),
	}})
	resp, _ = srv.sitePowerResponse("agent-1", "ess", time.Now())
	check("grid_import_w on export", resp.GridImportW, -7000)
}

func TestSitePowerFresh(t *testing.T) {
	tests := []struct {
		name      string
		age       time.Duration
		status    string
		connected bool
		stalled   bool
		want      bool
	}{
		{"fresh frame", 10 * time.Second, "Connected", true, false, true},
		{"legacy empty status", 10 * time.Second, "", true, false, true},
		{"frame 59 s old", 59 * time.Second, "Connected", true, false, true},
		{"frame 60 s old", 60 * time.Second, "Connected", true, false, false},
		{"frame from the future", -2 * time.Minute, "Connected", true, false, false},
		{"battery unreachable", 5 * time.Second, "Disconnected", true, false, false},
		{"telemetry stalled", 5 * time.Second, "Connected", true, true, false},
		{"agent disconnected keeps last values", 5 * time.Second, "Connected", false, false, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := newSitePowerTestServer(t, testChargerToken)
			now := time.Now().UTC()
			snap := spFrame(now.Add(-tc.age), -20000)
			snap.Status = tc.status
			snap.USOC = 70

			if tc.connected {
				agent := connectTestAgent(srv, "agent-1")
				agent.updateTelemetry(AgentTelemetry{Snapshot: snap})
				if tc.stalled {
					agent.mu.Lock()
					agent.telemetryStalled = true
					agent.mu.Unlock()
				}
			} else {
				// The agent sent this frame and then went away.
				agent := connectTestAgent(srv, "agent-1")
				agent.updateTelemetry(AgentTelemetry{Snapshot: snap})
				srv.unregisterAgent(agent)
			}

			resp, ok := srv.sitePowerResponse("agent-1", "ess", now)
			if !ok {
				t.Fatal("not found")
			}
			if resp.Fresh != tc.want {
				t.Errorf("fresh = %v, want %v", resp.Fresh, tc.want)
			}
			if resp.Soc == nil || *resp.Soc != 70 {
				t.Errorf("soc = %v, want last value 70", resp.Soc)
			}
			if resp.AgentConnected != tc.connected {
				t.Errorf("agent_connected = %v, want %v", resp.AgentConnected, tc.connected)
			}
		})
	}
}
