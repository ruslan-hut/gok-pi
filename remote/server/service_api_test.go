package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gok-pi/battery/entity"
	"gok-pi/remote/server/sessiondb"
)

const testServiceToken = "svc-s3cret"

func newServiceTestServer(t *testing.T, serviceToken string) (*Server, *http.ServeMux) {
	t.Helper()
	dir := chargerTempDir(t)
	srv := New(Config{
		ChargerWebhookToken: testChargerToken,
		ServiceToken:        serviceToken,
		ChargerLinks:        filepath.Join(dir, "charger-links.json"),
		ChargerSessions:     filepath.Join(dir, "charger-sessions.json"),
		ConfigStore:         filepath.Join(dir, "agent-configs.json"),
		SessionDB:           filepath.Join(dir, "sessions.db"),
	}, testLogger())
	mux := http.NewServeMux()
	srv.registerServiceAPI(mux)
	return srv, mux
}

func seedSite(t *testing.T, srv *Server, agentID string) {
	t.Helper()
	if _, err := srv.configs.Save(agentID, AgentConfigRequest{
		DeviceName: "Pedernoso",
		Timezone:   "Europe/Madrid",
		Batteries:  []entity.BatteryConfig{{Name: "ess", Driver: "huawei", Enabled: true, Url: "modbus://10.0.0.1", Token: "battery-secret"}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := srv.chargerLinks.Set([]ChargerLink{{
		Name: "elp", Enabled: true, LocationId: "loc-elp", AgentId: agentID, BatteryName: "ess", PowerLimit: 1000,
	}}); err != nil {
		t.Fatal(err)
	}
}

func svcGet(mux *http.ServeMux, path, auth string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func decode[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode: %v\n%s", err, rec.Body.String())
	}
	return v
}

func TestServiceAPIAuth(t *testing.T) {
	_, mux := newServiceTestServer(t, testServiceToken)
	paths := []string{
		"/api/svc/v1/sites",
		"/api/svc/v1/sites/agent-1/now",
		"/api/svc/v1/sites/agent-1/energy",
	}
	tests := []struct {
		name string
		auth string
		want int
	}{
		{"no token", "", http.StatusUnauthorized},
		{"webhook token", "Token " + testChargerToken, http.StatusUnauthorized},
		{"wrong token", "Token nope", http.StatusUnauthorized},
		{"bearer scheme", "Bearer " + testServiceToken, http.StatusUnauthorized},
		{"service token", "Token " + testServiceToken, http.StatusOK},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if rec := svcGet(mux, paths[0], tc.auth); rec.Code != tc.want {
				t.Errorf("%s: status = %d, want %d", paths[0], rec.Code, tc.want)
			}
			if tc.want == http.StatusUnauthorized {
				for _, p := range paths[1:] {
					if rec := svcGet(mux, p, tc.auth); rec.Code != tc.want {
						t.Errorf("%s: status = %d, want %d", p, rec.Code, tc.want)
					}
				}
			}
		})
	}

	t.Run("unknown site", func(t *testing.T) {
		if rec := svcGet(mux, "/api/svc/v1/sites/nope/now", "Token "+testServiceToken); rec.Code != http.StatusNotFound {
			t.Errorf("status = %d, want 404", rec.Code)
		}
	})

	t.Run("service token equal to the webhook token is refused", func(t *testing.T) {
		_, same := newServiceTestServer(t, testChargerToken)
		if rec := svcGet(same, "/api/svc/v1/sites", "Token "+testChargerToken); rec.Code != http.StatusNotFound {
			t.Errorf("status = %d, want 404", rec.Code)
		}
	})

	t.Run("not configured", func(t *testing.T) {
		_, off := newServiceTestServer(t, "")
		for _, auth := range []string{"", "Token " + testChargerToken} {
			if rec := svcGet(off, "/api/svc/v1/sites", auth); rec.Code != http.StatusNotFound {
				t.Errorf("auth %q: status = %d, want 404", auth, rec.Code)
			}
		}
	})

	t.Run("read only", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/svc/v1/sites", nil)
		req.Header.Set("Authorization", "Token "+testServiceToken)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("status = %d, want 405", rec.Code)
		}
	})
}

func TestServiceAPISites(t *testing.T) {
	srv, mux := newServiceTestServer(t, testServiceToken)
	seedSite(t, srv, "agent-1")
	connectTestAgent(srv, "agent-1")

	got := decode[struct {
		Sites []svcSite `json:"sites"`
	}](t, svcGet(mux, "/api/svc/v1/sites", "Token "+testServiceToken))

	if len(got.Sites) != 1 {
		t.Fatalf("sites = %+v", got.Sites)
	}
	s := got.Sites[0]
	if s.AgentID != "agent-1" || s.Name != "Pedernoso" || s.Timezone != "Europe/Madrid" || !s.Online {
		t.Errorf("site = %+v", s)
	}
	if len(s.Batteries) != 1 || s.Batteries[0].Name != "ess" || s.Batteries[0].Driver != "huawei" {
		t.Errorf("batteries = %+v", s.Batteries)
	}
	if len(s.EVSysLocationIDs) != 1 || s.EVSysLocationIDs[0] != "loc-elp" {
		t.Errorf("evsys_location_ids = %v", s.EVSysLocationIDs)
	}

	body := svcGet(mux, "/api/svc/v1/sites", "Token "+testServiceToken).Body.String()
	for _, secret := range []string{"battery-secret", "modbus://"} {
		if strings.Contains(body, secret) {
			t.Errorf("response leaks %q", secret)
		}
	}
}

func TestServiceAPIEnergyAndSeries(t *testing.T) {
	srv, mux := newServiceTestServer(t, testServiceToken)
	seedSite(t, srv, "agent-1")
	loc := madrid(t)

	// Yesterday, a full day: 2 kW load, 1 kW PV, the rest imported; the battery
	// charges at 3 kW from the grid for the first hour.
	_, yesterday := localDay(time.Now().In(loc).AddDate(0, 0, -1), loc)
	points := minutePoints(yesterday.from, yesterday.to, func(at time.Time) sessiondb.TelemetryPoint {
		p := sessiondb.TelemetryPoint{ConsumptionAvgW: 2000, ProductionAvgW: 1000, GridAvgW: -1000, USOC: 60}
		if at.Sub(yesterday.from) < time.Hour {
			p.PacAvgW, p.GridAvgW, p.USOC = -3000, -4000, 40
		}
		return p
	})
	for i := range points {
		points[i].AgentID, points[i].BatteryName = "agent-1", "ess"
	}
	if err := srv.db.UpsertTelemetryPoints(points); err != nil {
		t.Fatal(err)
	}
	hours := yesterday.to.Sub(yesterday.from).Hours()
	date := yesterday.from.Format(time.DateOnly)

	type energyResp struct {
		Site      svcEnergy          `json:"site"`
		Batteries []svcBatteryEnergy `json:"batteries"`
	}
	got := decode[energyResp](t, svcGet(mux, "/api/svc/v1/sites/agent-1/energy?from="+date+"&to="+date, "Token "+testServiceToken))

	want := svcEnergy{
		PvKWh: hours, LoadKWh: 2 * hours, ImportKWh: hours + 3, ChargeKWh: 3, GridChargeKWh: 3,
		Minutes: int(hours * 60), ExpectedMinutes: int(hours * 60), Coverage: 1,
	}
	e := got.Site
	if !near(e.PvKWh, want.PvKWh) || !near(e.LoadKWh, want.LoadKWh) || !near(e.ImportKWh, want.ImportKWh) ||
		!near(e.ChargeKWh, want.ChargeKWh) || !near(e.GridChargeKWh, want.GridChargeKWh) || e.ExportKWh != 0 ||
		e.Minutes != want.Minutes || e.ExpectedMinutes != want.ExpectedMinutes || e.Coverage != 1 {
		t.Errorf("site energy\n got %+v\nwant %+v", e, want)
	}
	if len(got.Batteries) != 1 || got.Batteries[0].SocMin == nil || *got.Batteries[0].SocMin != 40 || *got.Batteries[0].SocEnd != 60 {
		t.Errorf("batteries = %+v", got.Batteries)
	}

	series := decode[struct {
		Site      []svcPoint         `json:"site"`
		Batteries []svcBatterySeries `json:"batteries"`
	}](t, svcGet(mux, "/api/svc/v1/sites/agent-1/series?bucket=1h&from="+date+"&to="+date, "Token "+testServiceToken))
	if len(series.Site) != int(hours) {
		t.Fatalf("series points = %d, want %v", len(series.Site), hours)
	}
	first := series.Site[0]
	if first.BatteryW == nil || *first.BatteryW != -3000 || *first.GridImportW != 4000 || *first.SocEnd != 40 || first.Coverage != 1 {
		t.Errorf("first hour = %+v", first)
	}
	if last := series.Site[len(series.Site)-1]; *last.LoadW != 2000 || *last.GridImportW != 1000 {
		t.Errorf("last hour = %+v", last)
	}

	t.Run("daily totals give the same answer", func(t *testing.T) {
		srv.refreshDailyTotals(time.Now(), true)
		rows, err := srv.db.QueryDailyTotals("agent-1", "ess", date, yesterday.to.Format(time.DateOnly))
		if err != nil || len(rows) != 1 {
			t.Fatalf("daily rows = %+v, %v", rows, err)
		}
		r := rows[0]
		if !near(r.LoadWh, 2000*hours) || !near(r.GridChargeWh, 3000) || r.Minutes != int(hours*60) ||
			r.ExpectedMinutes != int(hours*60) || r.SocMin != 40 || r.SocMax != 60 || r.Timezone != "Europe/Madrid" {
			t.Errorf("daily row = %+v", r)
		}

		// Pretend the day is old: its minutes are gone, only the row answers.
		acc := accumulateBuckets(nil, rows, []timeRange{yesterday}, loc, func(sessiondb.DailyTotal, timeRange) bool { return true })[0]
		if !near(acc.loadWh, r.LoadWh) || acc.dailyDays != 1 || acc.minutes != r.Minutes {
			t.Errorf("from daily = %+v", acc)
		}
	})
}

func TestServiceAPINowAndAlarms(t *testing.T) {
	srv, mux := newServiceTestServer(t, testServiceToken)
	seedSite(t, srv, "agent-1")
	agent := connectTestAgent(srv, "agent-1")

	now := time.Now()
	agent.updateTelemetry(AgentTelemetry{Snapshot: TelemetrySnapshot{
		Name: "ess", Status: "Connected", USOC: 55, RemainingCapacityWh: 120000,
		PacTotalW: 5000, ProductionW: 8000, GridFeedInW: -2000, ConsumptionW: 15000,
		OperatingMode: "2", OperatingModeSet: true, UpdatedAt: now,
	}})

	got := decode[struct {
		Online    bool            `json:"online"`
		Site      svcSiteNow      `json:"site"`
		Batteries []svcBatteryNow `json:"batteries"`
		Alarms    []svcAlarm      `json:"alarms"`
	}](t, svcGet(mux, "/api/svc/v1/sites/agent-1/now", "Token "+testServiceToken))

	if !got.Online || len(got.Batteries) != 1 {
		t.Fatalf("now = %+v", got)
	}
	b := got.Batteries[0]
	if *b.Soc != 55 || *b.DischargeableKWh != 120 || *b.BatteryW != 5000 || *b.GridImportW != 2000 || !b.Fresh {
		t.Errorf("battery = %+v", b)
	}
	if !got.Site.Fresh || *got.Site.LoadW != 15000 || *got.Site.PvW != 8000 {
		t.Errorf("site = %+v", got.Site)
	}
	if len(got.Alarms) != 0 {
		t.Errorf("alarms = %+v", got.Alarms)
	}

	// The battery stops answering for longer than the debounce.
	for d := 10 * time.Second; d <= batteryUnreachableAfter+10*time.Second; d += 10 * time.Second {
		agent.updateTelemetry(AgentTelemetry{Snapshot: TelemetrySnapshot{Name: "ess", Status: "Disconnected", UpdatedAt: now.Add(d)}})
	}
	got = decode[struct {
		Online    bool            `json:"online"`
		Site      svcSiteNow      `json:"site"`
		Batteries []svcBatteryNow `json:"batteries"`
		Alarms    []svcAlarm      `json:"alarms"`
	}](t, svcGet(mux, "/api/svc/v1/sites/agent-1/now", "Token "+testServiceToken))
	if len(got.Alarms) != 1 || got.Alarms[0].Kind != eventBatteryUnreachable || !got.Alarms[0].Active || got.Alarms[0].Battery != "ess" {
		t.Fatalf("alarms = %+v", got.Alarms)
	}

	// It recovers: the event closes and stays in the history.
	agent.updateTelemetry(AgentTelemetry{Snapshot: TelemetrySnapshot{Name: "ess", Status: "Connected", UpdatedAt: now.Add(5 * time.Minute)}})
	hist := decode[struct {
		Alarms []svcAlarm `json:"alarms"`
	}](t, svcGet(mux, "/api/svc/v1/sites/agent-1/alarms?from="+now.Add(-time.Hour).UTC().Format(time.RFC3339)+"&to="+now.Add(time.Hour).UTC().Format(time.RFC3339), "Token "+testServiceToken))
	if len(hist.Alarms) != 1 || hist.Alarms[0].Active || hist.Alarms[0].EndedAt == nil {
		t.Errorf("history = %+v", hist.Alarms)
	}
}

func TestSiteEventsBatteryDebounce(t *testing.T) {
	srv, _ := newServiceTestServer(t, testServiceToken)
	base := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	frame := func(d time.Duration, status string) TelemetrySnapshot {
		return TelemetrySnapshot{Name: "ess", Status: status, UpdatedAt: base.Add(d)}
	}

	tests := []struct {
		name     string
		frames   []TelemetrySnapshot
		wantOpen int
		wantAll  int
	}{
		{"one lost poll is not an event", []TelemetrySnapshot{frame(0, "Connected"), frame(10*time.Second, "Disconnected"), frame(20*time.Second, "Connected")}, 0, 0},
		{"a long run opens one event", []TelemetrySnapshot{frame(0, "Disconnected"), frame(time.Minute, "Disconnected"), frame(2*time.Minute, "Disconnected"), frame(3*time.Minute, "Disconnected")}, 1, 1},
		{"and recovery closes it", []TelemetrySnapshot{frame(4*time.Minute, "Connected")}, 0, 1},
		{"a disabled battery is not a fault", []TelemetrySnapshot{frame(5*time.Minute, "Disabled"), frame(10*time.Minute, "Disabled"), frame(20*time.Minute, "Disabled")}, 0, 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			for _, f := range tc.frames {
				srv.events.observeFrame("agent-1", f, f.UpdatedAt)
			}
			open, _ := srv.db.OpenEvents("agent-1")
			all, _ := srv.db.QueryEvents("agent-1", base.Add(-time.Hour), base.Add(time.Hour))
			if len(open) != tc.wantOpen || len(all) != tc.wantAll {
				t.Errorf("open %d, all %d; want %d, %d", len(open), len(all), tc.wantOpen, tc.wantAll)
			}
			if len(all) == 1 && !all[0].StartedAt.Equal(base) {
				t.Errorf("started_at = %v, want the first failed frame %v", all[0].StartedAt, base)
			}
		})
	}

	t.Run("reconcile closes events a connected agent no longer has", func(t *testing.T) {
		agent := connectTestAgent(srv, "agent-2")
		srv.events.open("agent-2", "", eventAgentOffline, "", base)
		srv.events.open("agent-2", "", eventTelemetryStalled, "", base)
		srv.events.reconcile(srv.connectedAgents(), base.Add(time.Minute))
		if open, _ := srv.db.OpenEvents("agent-2"); len(open) != 0 {
			t.Errorf("still open: %+v", open)
		}
		agent.mu.Lock()
		agent.telemetryStalled = true
		agent.mu.Unlock()
		srv.events.open("agent-2", "", eventTelemetryStalled, "", base.Add(2*time.Minute))
		srv.events.reconcile(srv.connectedAgents(), base.Add(3*time.Minute))
		if open, _ := srv.db.OpenEvents("agent-2"); len(open) != 1 {
			t.Errorf("a real stall must stay open: %+v", open)
		}
	})

	t.Run("agent events open once and close on reconnect", func(t *testing.T) {
		srv.events.open("agent-1", "", eventAgentOffline, "", base)
		srv.events.open("agent-1", "", eventAgentOffline, "", base.Add(time.Minute))
		open, _ := srv.db.OpenEvents("agent-1")
		if len(open) != 1 || open[0].Kind != eventAgentOffline {
			t.Fatalf("open = %+v", open)
		}
		srv.events.close("agent-1", "", eventAgentOffline, true, base.Add(time.Hour))
		if open, _ := srv.db.OpenEvents("agent-1"); len(open) != 0 {
			t.Errorf("still open: %+v", open)
		}
	})
}

func TestServiceAPIEnergyMixesRowsAndMinutesPerBattery(t *testing.T) {
	srv, mux := newServiceTestServer(t, testServiceToken)
	seedSite(t, srv, "agent-1")
	loc := madrid(t)

	// Ten days back: past the recompute window, still within the minutes.
	_, day := localDay(time.Now().In(loc).AddDate(0, 0, -10), loc)
	date := day.from.Format(time.DateOnly)
	hours := day.to.Sub(day.from).Hours()

	for _, b := range []string{"ess", "second"} {
		points := minutePoints(day.from, day.to, func(time.Time) sessiondb.TelemetryPoint {
			return sessiondb.TelemetryPoint{ConsumptionAvgW: 1000}
		})
		for i := range points {
			points[i].AgentID, points[i].BatteryName = "agent-1", b
		}
		if err := srv.db.UpsertTelemetryPoints(points); err != nil {
			t.Fatal(err)
		}
	}
	// Only "ess" has a stored, final row; it deliberately disagrees with its
	// minutes so the test can tell which one was used.
	if err := srv.db.UpsertDailyTotals([]sessiondb.DailyTotal{{
		AgentID: "agent-1", BatteryName: "ess", Date: date, Timezone: "Europe/Madrid",
		LoadWh: 5000, Minutes: int(hours * 60), ExpectedMinutes: int(hours * 60),
		ComputedAt: time.Now().UTC().Format(time.RFC3339),
	}}); err != nil {
		t.Fatal(err)
	}

	got := decode[struct {
		Site      svcEnergy          `json:"site"`
		Batteries []svcBatteryEnergy `json:"batteries"`
	}](t, svcGet(mux, "/api/svc/v1/sites/agent-1/energy?from="+date, "Token "+testServiceToken))

	byName := map[string]svcEnergy{}
	for _, b := range got.Batteries {
		byName[b.Battery] = b.svcEnergy
	}
	if e := byName["ess"]; !near(e.LoadKWh, 5) || e.DailyDays != 1 {
		t.Errorf("ess = %+v, want the stored row", e)
	}
	if e := byName["second"]; !near(e.LoadKWh, hours) || e.DailyDays != 0 {
		t.Errorf("second = %+v, want its minutes", e)
	}
	if !near(got.Site.LoadKWh, 5+hours) {
		t.Errorf("site load = %v", got.Site.LoadKWh)
	}
}
