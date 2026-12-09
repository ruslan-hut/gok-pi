package recommend

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gok-pi/electricity/pvforecast"
	"gok-pi/electricity/redata"
	"gok-pi/remote/server/sessiondb"
)

var madrid, _ = time.LoadLocation("Europe/Madrid")

func ip(v int) *int { return &v }

// testConfig uses placeholder values, not a real site.
func testConfig() Config {
	return Config{
		Enabled: true, AgentID: "agent-1", Battery: "BAT-001",
		BatteryModel: BatteryConfig{CapacityKWh: 400, MaxChargeKW: 200, MaxDischargeKW: 200, WearEurKWh: 0.01},
		Grid:         GridConfig{ImportCapKW: 100, MaxChargeKW: 50},
		PV: PVConfig{Latitude: 10, Longitude: 20, Tilt: 30, ACCapKW: 40,
			KWPerKWm2: []float64{30, 30, 35, 40, 40, 40, 40, 40, 40, 35, 30, 30}},
		Price: PriceConfig{K: 1, AdderEurMWh: 10, Loss: 0.1, Tax: 1.05,
			ATREurKWh: []float64{0.03, 0.02, 0.01, 0.008, 0.003, 0.002},
			Holidays:  []string{"12-08", "12-25"}},
	}
}

type fakeSpot struct{ days map[string][]float64 }

func (f fakeSpot) FetchSpotPrices(_ context.Context, date time.Time) ([]redata.HourlyPrice, error) {
	d := date.Format("2006-01-02")
	vals, ok := f.days[d]
	if !ok {
		return nil, redata.ErrNoData
	}
	start, _ := time.ParseInLocation("2006-01-02", d, madrid)
	out := make([]redata.HourlyPrice, len(vals))
	for i, v := range vals {
		t := start.Add(time.Duration(i) * time.Hour)
		out[i] = redata.HourlyPrice{DateTime: t, Hour: t.Hour(), Price: v}
	}
	return out, nil
}

type fakePV struct{ calls int }

func (f *fakePV) GTI(_ context.Context, _ pvforecast.Plane, from, to time.Time) (map[time.Time]float64, error) {
	f.calls++
	out := make(map[time.Time]float64)
	for t := from.Truncate(24 * time.Hour); t.Before(to.Add(24 * time.Hour)); t = t.Add(time.Hour) {
		if h := t.Hour(); h >= 9 && h < 16 {
			out[t] = 400
		}
	}
	return out, nil
}

func daySpot() []float64 {
	v := make([]float64, 24)
	for h := range v {
		switch {
		case h < 7:
			v[h] = 60
		case h >= 18 && h < 22:
			v[h] = 220
		default:
			v[h] = 150
		}
	}
	return v
}

// siteLoadW is the synthetic site load: weekdays 20 kW in 08–20 local.
func siteLoadW(t time.Time) float64 {
	l := t.In(madrid)
	if wd := l.Weekday(); wd == time.Saturday || wd == time.Sunday || l.Format("01-02") == "12-08" {
		return 5000
	}
	if h := l.Hour(); h >= 8 && h < 20 {
		return 20000
	}
	return 2000
}

// memHistory is the telemetry history in memory: inserting weeks of minute
// buckets into SQLite takes most of a minute under the race detector.
type memHistory struct{ points []sessiondb.TelemetryPoint }

func (m *memHistory) QueryTelemetryHistory(q sessiondb.HistoryQuery) ([]sessiondb.TelemetryPoint, error) {
	since := q.Since.UTC().Format(time.RFC3339)
	until := q.Until.UTC().Format(time.RFC3339)
	var out []sessiondb.TelemetryPoint
	for _, p := range m.points {
		if p.AgentID != q.AgentID || p.BatteryName != q.BatteryName || p.Bucket < since || (!q.Until.IsZero() && p.Bucket >= until) {
			continue
		}
		out = append(out, p)
	}
	return out, nil
}

func fillHistory(t *testing.T, hist *memHistory, from, to time.Time, soc func(time.Time) float64) {
	t.Helper()
	var pts []sessiondb.TelemetryPoint
	for m := from; m.Before(to); m = m.Add(time.Minute) {
		load := siteLoadW(m)
		pv := 0.0
		if h := m.UTC().Hour(); h >= 9 && h < 16 {
			pv = 8000
		}
		pac := 0.0
		pts = append(pts, sessiondb.TelemetryPoint{
			AgentID: "agent-1", BatteryName: "BAT-001", Bucket: m.UTC().Format(time.RFC3339),
			USOC: soc(m), ConsumptionAvgW: load, ProductionAvgW: pv, PacAvgW: pac,
			GridAvgW: pv + pac - load, Samples: 6,
		})
	}
	hist.points = append(hist.points, pts...)
}

func newTestService(t *testing.T, now time.Time) (*Service, *sessiondb.Store, *memHistory, *fakePV) {
	t.Helper()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	store, err := sessiondb.Open(filepath.Join(t.TempDir(), "sessions.db"), log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	pv := &fakePV{}
	svc, err := New(log, []Config{testConfig()}, store, fakeSpot{days: map[string][]float64{"2026-12-10": daySpot()}}, pv)
	if err != nil {
		t.Fatal(err)
	}
	svc.now = func() time.Time { return now }
	hist := &memHistory{}
	svc.history = hist
	return svc, store, hist, pv
}

func TestComputeTomorrow(t *testing.T) {
	now := time.Date(2026, 12, 9, 20, 5, 0, 0, madrid)
	svc, _, hist, pv := newTestService(t, now)
	fillHistory(t, hist, now.AddDate(0, 0, -21), now.Add(-time.Minute), func(time.Time) float64 { return 60 })

	date, err := svc.ResolveDate("agent-1", "BAT-001", "")
	if err != nil || date != "2026-12-10" {
		t.Fatalf("default date %q, %v", date, err)
	}
	row, err := svc.Compute(context.Background(), "agent-1", "BAT-001", date)
	if err != nil {
		t.Fatal(err)
	}
	if pv.calls != 1 {
		t.Errorf("pv calls = %d", pv.calls)
	}

	var rec Recommendation
	if err := json.Unmarshal(row.Payload, &rec); err != nil {
		t.Fatal(err)
	}
	if len(rec.Hours) != 24 || rec.Hours[0].Local != "00" || rec.Hours[23].Local != "23" {
		t.Fatalf("hours %d, first %+v", len(rec.Hours), rec.Hours[0])
	}
	if rec.Inputs.StartSocSource != "projected" {
		t.Errorf("start soc source %q", rec.Inputs.StartSocSource)
	}
	// 60 % at 20:05, ~4 h of 2 kW night load to midnight.
	if want := 240 - 4*2/0.95; math.Abs(rec.Inputs.StartSocKWh-want) > 1 {
		t.Errorf("start soc %.1f kWh, want ≈%.1f", rec.Inputs.StartSocKWh, want)
	}
	// 2026-12-10 is a Thursday: the weekday pattern, 20 kW at 10:00.
	if got := rec.Hours[10].LoadMeanKW; math.Abs(got-20) > 1e-9 {
		t.Errorf("load 10:00 = %v kW, want 20", got)
	}
	if rec.Hours[10].Period != 1 || rec.Hours[3].Period != 6 {
		t.Errorf("periods %d %d", rec.Hours[10].Period, rec.Hours[3].Period)
	}
	if want := 1.05 * (1*(150+10)*1.1/1000 + 0.03); math.Abs(rec.Hours[10].BuyEurKWh-want) > 1e-12 {
		t.Errorf("buy 10:00 = %v, want %v", rec.Hours[10].BuyEurKWh, want)
	}
	if rec.Hours[11].PVKW == 0 || rec.Hours[20].PVKW != 0 {
		t.Errorf("pv 11:00 %v, 20:00 %v", rec.Hours[11].PVKW, rec.Hours[20].PVKW)
	}
	if len(rec.Summary) != 3 || row.Summary == "" {
		t.Errorf("summary %q", rec.Summary)
	}
	if rec.Inputs.LoadHistoryDays < 20 {
		t.Errorf("history days %d", rec.Inputs.LoadHistoryDays)
	}
	t.Logf("summary: %s", strings.Join(rec.Summary, " | "))

	got, err := svc.Get("agent-1", "BAT-001", date)
	if err != nil || got == nil || got.ComputedAt != row.ComputedAt {
		t.Fatalf("stored: %+v, %v", got, err)
	}
}

func TestComputeBeforePricesPublished(t *testing.T) {
	now := time.Date(2026, 12, 10, 11, 0, 0, 0, madrid)
	svc, _, _, _ := newTestService(t, now)
	_, err := svc.Compute(context.Background(), "agent-1", "BAT-001", "2026-12-11")
	if !errors.Is(err, ErrPricesNotPublished) {
		t.Fatalf("err = %v, want ErrPricesNotPublished", err)
	}
	if _, err := svc.Compute(context.Background(), "agent-1", "OTHER", "2026-12-11"); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("unknown battery: err = %v", err)
	}
}

func TestTickComputesOnceAndEvaluates(t *testing.T) {
	now := time.Date(2026, 12, 9, 19, 30, 0, 0, madrid)
	svc, store, hist, _ := newTestService(t, now)
	svc.now = func() time.Time { return now }
	fillHistory(t, hist, now.AddDate(0, 0, -14), now, func(time.Time) float64 { return 60 })

	svc.Tick(context.Background()) // before the compute hour
	if r, _ := store.GetRecommendation("agent-1", "BAT-001", "2026-12-10"); r != nil {
		t.Fatal("computed before compute_hour")
	}

	now = time.Date(2026, 12, 9, 20, 1, 0, 0, madrid)
	svc.Tick(context.Background())
	first, _ := store.GetRecommendation("agent-1", "BAT-001", "2026-12-10")
	if first == nil {
		t.Fatal("not computed at compute_hour")
	}
	now = now.Add(30 * time.Minute)
	svc.Tick(context.Background())
	again, _ := store.GetRecommendation("agent-1", "BAT-001", "2026-12-10")
	if again.ComputedAt != first.ComputedAt {
		t.Error("recomputed an existing recommendation")
	}

	// The day happens: the battery falls from 60 % to 30 %.
	dayStart := time.Date(2026, 12, 10, 0, 0, 0, 0, madrid)
	dayEnd := dayStart.AddDate(0, 0, 1)
	fillHistory(t, hist, now, dayEnd.Add(10*time.Minute), func(m time.Time) float64 {
		if m.Before(dayStart) {
			return 60
		}
		if m.After(dayEnd) {
			return 30
		}
		return 60 - 30*float64(m.Sub(dayStart))/float64(24*time.Hour)
	})

	now = time.Date(2026, 12, 11, 0, 30, 0, 0, madrid)
	svc.Tick(context.Background()) // before evaluate_hour
	if ok, _ := store.HasEvaluation("agent-1", "BAT-001", "2026-12-10"); ok {
		t.Fatal("evaluated before evaluate_hour")
	}
	now = time.Date(2026, 12, 11, 1, 2, 0, 0, madrid)
	svc.Tick(context.Background())
	list, err := store.ListEvaluations("agent-1", "BAT-001", "", "")
	if err != nil || len(list) != 1 {
		t.Fatalf("evaluations %+v, %v", list, err)
	}
	ev := list[0]
	if !ev.RecommendedEur.Valid || ev.Coverage < 0.99 {
		t.Errorf("evaluation %+v", ev)
	}
	var rec EvaluationRecord
	if err := json.Unmarshal(ev.Payload, &rec); err != nil {
		t.Fatal(err)
	}
	if rec.PricesFrom != "recommendation" || math.Abs(rec.StartSocPct-60) > 0.1 || math.Abs(rec.EndSocPct-30) > 0.1 {
		t.Errorf("prices from %q, soc %v → %v", rec.PricesFrom, rec.StartSocPct, rec.EndSocPct)
	}
	// Synthetic import: load − PV, with PV 8 kW in 09–16 UTC.
	var wantImport float64
	for h := dayStart; h.Before(dayEnd); h = h.Add(time.Hour) {
		pv := 0.0
		if u := h.UTC().Hour(); u >= 9 && u < 16 {
			pv = 8
		}
		wantImport += math.Max(0, siteLoadW(h)/1000-pv)
	}
	if math.Abs(rec.Actual.ImportKWh-wantImport) > 1e-6 {
		t.Errorf("actual import %.2f kWh, want %.2f", rec.Actual.ImportKWh, wantImport)
	}
	if rec.Optimal.AdjustedEur > rec.Self.AdjustedEur+1e-6 || rec.Optimal.AdjustedEur > rec.Recommended.AdjustedEur+1e-6 {
		t.Errorf("optimal %.2f above self %.2f or recommended %.2f", rec.Optimal.AdjustedEur, rec.Self.AdjustedEur, rec.Recommended.AdjustedEur)
	}
	t.Logf("actual %.2f €, self %.2f €, recommended %.2f €, optimal %.2f € (adjusted)",
		rec.Actual.AdjustedEur, rec.Self.AdjustedEur, rec.Recommended.AdjustedEur, rec.Optimal.AdjustedEur)
}

func TestEvaluateRefusesUnfinishedDay(t *testing.T) {
	svc, _, _, _ := newTestService(t, time.Date(2026, 12, 10, 23, 59, 0, 0, madrid))
	if _, err := svc.Evaluate(context.Background(), "agent-1", "BAT-001", "2026-12-10"); !errors.Is(err, ErrDayNotOver) {
		t.Fatalf("err = %v", err)
	}
}

func TestConfigValidation(t *testing.T) {
	if _, err := build(testConfig()); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
	cases := map[string]func(*Config){
		"no agent":        func(c *Config) { c.AgentID = "" },
		"bad timezone":    func(c *Config) { c.Timezone = "Mars/Base" },
		"no capacity":     func(c *Config) { c.BatteryModel.CapacityKWh = 0 },
		"soc range":       func(c *Config) { c.BatteryModel.SocMaxPct = 3 },
		"eta":             func(c *Config) { c.BatteryModel.EtaCharge = 1.2 },
		"no grid cap":     func(c *Config) { c.Grid.ImportCapKW = 0 },
		"night window":    func(c *Config) { c.Grid.NightStartHour, c.Grid.NightEndHour = ip(7), ip(3) },
		"pv months":       func(c *Config) { c.PV.KWPerKWm2 = []float64{40} },
		"pv no location":  func(c *Config) { c.PV.Latitude, c.PV.Longitude = 0, 0 },
		"pv no ac cap":    func(c *Config) { c.PV.ACCapKW = 0 },
		"atr count":       func(c *Config) { c.Price.ATREurKWh = []float64{0.01} },
		"holiday":         func(c *Config) { c.Price.Holidays = []string{"Dec 25"} },
		"quantile":        func(c *Config) { c.Load.Quantile = 1.5 },
		"plan with":       func(c *Config) { c.Load.PlanWith = "median" },
		"lookback":        func(c *Config) { c.Load.LookbackDays = 120 },
		"compute hour":    func(c *Config) { c.ComputeHour = ip(24) },
		"negative wear":   func(c *Config) { c.BatteryModel.WearEurKWh = -1 },
		"negative charge": func(c *Config) { c.Grid.MaxChargeKW = -5 },
	}
	for name, mutate := range cases {
		c := testConfig()
		mutate(&c)
		if _, err := build(c); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}

	// No PV at all needs no location.
	c := testConfig()
	c.PV = PVConfig{}
	if _, err := build(c); err != nil {
		t.Errorf("no-PV site rejected: %v", err)
	}

	// Disabled configs are not validated; duplicates are an error.
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	if svc, err := New(log, []Config{{Enabled: false}}, nil, nil, nil); err != nil || len(svc.Sites()) != 0 {
		t.Errorf("disabled config: %v", err)
	}
	if _, err := New(log, []Config{testConfig(), testConfig()}, &sessiondb.Store{}, nil, nil); err == nil {
		t.Error("duplicate site accepted")
	}
}

func TestQuantile(t *testing.T) {
	v := []float64{4, 1, 3, 2, 5}
	if got := quantile(v, 0.8); math.Abs(got-4.2) > 1e-12 {
		t.Errorf("p80 = %v, want 4.2", got)
	}
	if got := quantile([]float64{7}, 0.8); got != 7 {
		t.Errorf("single = %v", got)
	}
}
