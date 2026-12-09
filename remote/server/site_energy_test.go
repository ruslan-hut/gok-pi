package server

import (
	"math"
	"net/http/httptest"
	"testing"
	"time"

	"gok-pi/remote/server/sessiondb"
)

func madrid(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("Europe/Madrid")
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

// minutePoints returns one bucket per minute in [from, to) built by f.
func minutePoints(from, to time.Time, f func(at time.Time) sessiondb.TelemetryPoint) []sessiondb.TelemetryPoint {
	var out []sessiondb.TelemetryPoint
	for t := from.UTC(); t.Before(to); t = t.Add(time.Minute) {
		p := f(t)
		p.Bucket = t.Format(time.RFC3339)
		if p.Samples == 0 {
			p.Samples = 6
		}
		out = append(out, p)
	}
	return out
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-6 }

func TestLocalDayLength(t *testing.T) {
	loc := madrid(t)
	tests := []struct {
		name    string
		at      time.Time
		date    string
		minutes int
	}{
		{"ordinary day", time.Date(2026, 12, 8, 15, 0, 0, 0, loc), "2026-12-08", 1440},
		{"spring forward", time.Date(2026, 3, 29, 12, 0, 0, 0, loc), "2026-03-29", 1380},
		{"fall back", time.Date(2026, 10, 25, 12, 0, 0, 0, loc), "2026-10-25", 1500},
		{"utc instant late in the local day", time.Date(2026, 12, 8, 23, 30, 0, 0, time.UTC), "2026-12-09", 1440},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			date, day := localDay(tc.at, loc)
			if date != tc.date {
				t.Errorf("date = %s, want %s", date, tc.date)
			}
			if got := int(day.to.Sub(day.from) / time.Minute); got != tc.minutes {
				t.Errorf("minutes = %d, want %d", got, tc.minutes)
			}
		})
	}
}

func TestSeriesBuckets(t *testing.T) {
	loc := madrid(t)
	day := func(y int, m time.Month, d int) timeRange {
		_, r := localDay(time.Date(y, m, d, 12, 0, 0, 0, loc), loc)
		return r
	}
	spring, fall, plain := day(2026, 3, 29), day(2026, 10, 25), day(2026, 12, 8)

	tests := []struct {
		name      string
		from, to  time.Time
		step      seriesStep
		count     int
		firstFrom time.Time
		lastTo    time.Time
		wantErr   bool
	}{
		{name: "1h ordinary day", from: plain.from, to: plain.to, step: step1h, count: 24, firstFrom: plain.from, lastTo: plain.to},
		{name: "1h spring forward", from: spring.from, to: spring.to, step: step1h, count: 23, firstFrom: spring.from, lastTo: spring.to},
		{name: "1h fall back", from: fall.from, to: fall.to, step: step1h, count: 25, firstFrom: fall.from, lastTo: fall.to},
		{name: "15m spring forward", from: spring.from, to: spring.to, step: step15m, count: 92, firstFrom: spring.from, lastTo: spring.to},
		{name: "15m fall back", from: fall.from, to: fall.to, step: step15m, count: 100, firstFrom: fall.from, lastTo: fall.to},
		{
			name: "15m rounds the start down and the end up",
			from: plain.from.Add(7 * time.Minute), to: plain.from.Add(31 * time.Minute), step: step15m,
			count: 3, firstFrom: plain.from, lastTo: plain.from.Add(45 * time.Minute),
		},
		{
			name: "1d across both DST changes",
			from: time.Date(2026, 3, 28, 0, 0, 0, 0, loc), to: time.Date(2026, 10, 27, 0, 0, 0, 0, loc), step: step1d,
			count: 213, firstFrom: time.Date(2026, 3, 28, 0, 0, 0, 0, loc), lastTo: time.Date(2026, 10, 27, 0, 0, 0, 0, loc),
		},
		{
			name: "1d from mid-day starts at local midnight",
			from: plain.from.Add(13 * time.Hour), to: plain.to.Add(time.Hour), step: step1d,
			count: 2, firstFrom: plain.from, lastTo: plain.to.Add(24 * time.Hour),
		},
		{name: "unknown step", from: plain.from, to: plain.to, step: "5m", wantErr: true},
		{name: "empty range", from: plain.to, to: plain.from, step: step1h, wantErr: true},
		{name: "too many buckets", from: plain.from, to: plain.from.AddDate(0, 3, 0), step: step15m, wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := seriesBuckets(tc.from, tc.to, tc.step, loc)
			if tc.wantErr {
				if err == nil {
					t.Fatal("want an error")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != tc.count {
				t.Fatalf("buckets = %d, want %d", len(got), tc.count)
			}
			if !got[0].from.Equal(tc.firstFrom) || !got[len(got)-1].to.Equal(tc.lastTo) {
				t.Errorf("span = %v – %v, want %v – %v", got[0].from, got[len(got)-1].to, tc.firstFrom, tc.lastTo)
			}
			for i := 1; i < len(got); i++ {
				if !got[i].from.Equal(got[i-1].to) {
					t.Fatalf("gap between bucket %d and %d", i-1, i)
				}
			}
		})
	}

	t.Run("1d buckets are 23 and 25 hours on the DST days", func(t *testing.T) {
		got, err := seriesBuckets(time.Date(2026, 3, 29, 0, 0, 0, 0, loc), time.Date(2026, 3, 30, 0, 0, 0, 0, loc), step1d, loc)
		if err != nil || len(got) != 1 || got[0].to.Sub(got[0].from) != 23*time.Hour {
			t.Errorf("spring day = %v, %v", got, err)
		}
		got, err = seriesBuckets(time.Date(2026, 10, 25, 0, 0, 0, 0, loc), time.Date(2026, 10, 26, 0, 0, 0, 0, loc), step1d, loc)
		if err != nil || len(got) != 1 || got[0].to.Sub(got[0].from) != 25*time.Hour {
			t.Errorf("fall day = %v, %v", got, err)
		}
	})
}

func TestAccumulateEnergy(t *testing.T) {
	loc := madrid(t)
	_, fall := localDay(time.Date(2026, 10, 25, 12, 0, 0, 0, loc), loc)
	_, spring := localDay(time.Date(2026, 3, 29, 12, 0, 0, 0, loc), loc)
	_, plain := localDay(time.Date(2026, 12, 8, 12, 0, 0, 0, loc), loc)
	hour := timeRange{from: plain.from.Add(10 * time.Hour), to: plain.from.Add(11 * time.Hour)}

	type want struct {
		pv, load, imp, exp, charge, discharge, gridCharge float64 // Wh
		minutes                                           int
		socMin, socMax, socEnd                            float64
	}
	tests := []struct {
		name   string
		bucket timeRange
		points []sessiondb.TelemetryPoint
		want   want
	}{
		{
			name:   "1 kW load over the 25-hour day",
			bucket: fall,
			points: minutePoints(fall.from, fall.to, func(time.Time) sessiondb.TelemetryPoint {
				return sessiondb.TelemetryPoint{ConsumptionAvgW: 1000, GridAvgW: -1000, USOC: 50}
			}),
			want: want{load: 25000, imp: 25000, minutes: 1500, socMin: 50, socMax: 50, socEnd: 50},
		},
		{
			name:   "1 kW PV over the 23-hour day",
			bucket: spring,
			points: minutePoints(spring.from, spring.to, func(time.Time) sessiondb.TelemetryPoint {
				return sessiondb.TelemetryPoint{ProductionAvgW: 1000, GridAvgW: 1000}
			}),
			want: want{pv: 23000, exp: 23000, minutes: 1380},
		},
		{
			name:   "import and export in alternate minutes are not netted",
			bucket: hour,
			points: minutePoints(hour.from, hour.to, func(at time.Time) sessiondb.TelemetryPoint {
				if at.Minute()%2 == 0 {
					return sessiondb.TelemetryPoint{GridAvgW: -6000}
				}
				return sessiondb.TelemetryPoint{GridAvgW: 6000}
			}),
			want: want{imp: 3000, exp: 3000, minutes: 60},
		},
		{
			name:   "charge from the grid is capped by the import",
			bucket: hour,
			points: minutePoints(hour.from, hour.to, func(at time.Time) sessiondb.TelemetryPoint {
				// 30 min: charge 10 kW, import 4 kW (PV covers the rest).
				// 30 min: discharge 5 kW, no import.
				if at.Sub(hour.from) < 30*time.Minute {
					return sessiondb.TelemetryPoint{PacAvgW: -10000, GridAvgW: -4000, ProductionAvgW: 6000, USOC: float64(at.Minute())}
				}
				return sessiondb.TelemetryPoint{PacAvgW: 5000, ConsumptionAvgW: 5000, USOC: float64(at.Minute())}
			}),
			want: want{
				pv: 3000, load: 2500, imp: 2000, charge: 5000, discharge: 2500, gridCharge: 2000,
				minutes: 60, socMin: 0, socMax: 59, socEnd: 59,
			},
		},
		{
			name:   "gaps and empty buckets",
			bucket: hour,
			points: append(
				minutePoints(hour.from, hour.from.Add(15*time.Minute), func(time.Time) sessiondb.TelemetryPoint {
					return sessiondb.TelemetryPoint{ConsumptionAvgW: 2000}
				}),
				sessiondb.TelemetryPoint{Bucket: hour.from.Add(20 * time.Minute).UTC().Format(time.RFC3339), ConsumptionAvgW: 9999},
			),
			want: want{load: 500, minutes: 15},
		},
		{
			name:   "points outside the bucket are ignored",
			bucket: hour,
			points: minutePoints(hour.from.Add(-time.Hour), hour.to.Add(time.Hour), func(time.Time) sessiondb.TelemetryPoint {
				return sessiondb.TelemetryPoint{ConsumptionAvgW: 600}
			}),
			want: want{load: 600, minutes: 60},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			a := accumulateBuckets(tc.points, nil, []timeRange{tc.bucket}, loc, nil)[0]
			got := want{a.pvWh, a.loadWh, a.importWh, a.exportWh, a.chargeWh, a.dischargeWh, a.gridChargeWh, a.minutes, a.socMin, a.socMax, a.socEnd}
			if !near(got.pv, tc.want.pv) || !near(got.load, tc.want.load) || !near(got.imp, tc.want.imp) ||
				!near(got.exp, tc.want.exp) || !near(got.charge, tc.want.charge) || !near(got.discharge, tc.want.discharge) ||
				!near(got.gridCharge, tc.want.gridCharge) || got.minutes != tc.want.minutes ||
				!near(got.socMin, tc.want.socMin) || !near(got.socMax, tc.want.socMax) || !near(got.socEnd, tc.want.socEnd) {
				t.Errorf("got  %+v\nwant %+v", got, tc.want)
			}
		})
	}
}

func TestAccumulateUsesTrustedDays(t *testing.T) {
	loc := madrid(t)
	_, d1 := localDay(time.Date(2026, 10, 25, 12, 0, 0, 0, loc), loc)
	_, d2 := localDay(d1.to, loc)
	week := timeRange{from: d1.from, to: d2.to}

	points := minutePoints(week.from, week.to, func(time.Time) sessiondb.TelemetryPoint {
		return sessiondb.TelemetryPoint{ConsumptionAvgW: 1000}
	})
	stored := []sessiondb.DailyTotal{{Date: "2026-10-25", LoadWh: 7000, Minutes: 1000, SocMin: 10, SocMax: 90, SocEnd: 40}}

	tests := []struct {
		name        string
		buckets     []timeRange
		trustBefore time.Time
		wantLoad    []float64
		wantDaily   []int
	}{
		{"trusted whole day replaces its minutes", []timeRange{week}, d2.to, []float64{7000 + 24000}, []int{1}},
		{"day not yet trusted uses minutes", []timeRange{week}, d1.to.Add(-time.Hour), []float64{25000 + 24000}, []int{0}},
		{"day split across buckets uses minutes", []timeRange{{d1.from, d1.from.Add(12 * time.Hour)}, {d1.from.Add(12 * time.Hour), d2.to}}, d2.to, []float64{12000, 13000 + 24000}, []int{0, 0}},
		{"one bucket per day", []timeRange{d1, d2}, d2.to, []float64{7000, 24000}, []int{1, 0}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			trusted := func(_ sessiondb.DailyTotal, day timeRange) bool { return !day.to.After(tc.trustBefore) }
			accs := accumulateBuckets(points, stored, tc.buckets, loc, trusted)
			for i, a := range accs {
				if !near(a.loadWh, tc.wantLoad[i]) || a.dailyDays != tc.wantDaily[i] {
					t.Errorf("bucket %d: load %v Wh, daily days %d; want %v, %d", i, a.loadWh, a.dailyDays, tc.wantLoad[i], tc.wantDaily[i])
				}
			}
		})
	}
}

func TestExpectedMinutes(t *testing.T) {
	base := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	r := timeRange{base, base.Add(time.Hour)}
	tests := []struct {
		name string
		now  time.Time
		want int
	}{
		{"finished", base.Add(2 * time.Hour), 60},
		{"in progress", base.Add(20*time.Minute + 30*time.Second), 20},
		{"future", base.Add(-time.Minute), 0},
	}
	for _, tc := range tests {
		if got := expectedMinutes(r, tc.now); got != tc.want {
			t.Errorf("%s: %d, want %d", tc.name, got, tc.want)
		}
	}
}

func TestParseSvcRange(t *testing.T) {
	loc := madrid(t)
	now := time.Date(2026, 12, 9, 13, 0, 0, 0, loc)
	tests := []struct {
		name     string
		query    string
		from, to time.Time
		wantErr  bool
	}{
		{"default is today so far", "", time.Date(2026, 12, 9, 0, 0, 0, 0, loc), now, false},
		{"one past day by from", "from=2026-12-08", time.Date(2026, 12, 8, 0, 0, 0, 0, loc), time.Date(2026, 12, 9, 0, 0, 0, 0, loc), false},
		{"to date includes the day", "from=2026-12-01&to=2026-12-08", time.Date(2026, 12, 1, 0, 0, 0, 0, loc), time.Date(2026, 12, 9, 0, 0, 0, 0, loc), false},
		{"fall-back day is 25 hours", "from=2026-10-25&to=2026-10-25", time.Date(2026, 10, 25, 0, 0, 0, 0, loc), time.Date(2026, 10, 26, 0, 0, 0, 0, loc), false},
		{"rfc3339", "from=2026-12-08T10:00:00Z&to=2026-12-08T11:00:00Z", time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC), time.Date(2026, 12, 8, 11, 0, 0, 0, time.UTC), false},
		{"today by from stops at now", "from=2026-12-09", time.Date(2026, 12, 9, 0, 0, 0, 0, loc), now, false},
		{"bad date", "from=08.12.2026", time.Time{}, time.Time{}, true},
		{"reversed", "from=2026-12-08&to=2026-12-01", time.Time{}, time.Time{}, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest("GET", "/x?"+tc.query, nil)
			got, err := parseSvcRange(r, loc, now)
			if tc.wantErr {
				if err == nil {
					t.Fatal("want an error")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !got.from.Equal(tc.from) || !got.to.Equal(tc.to) {
				t.Errorf("got %v – %v, want %v – %v", got.from, got.to, tc.from, tc.to)
			}
			if tc.name == "fall-back day is 25 hours" && got.to.Sub(got.from) != 25*time.Hour {
				t.Errorf("length %v", got.to.Sub(got.from))
			}
		})
	}
}

func TestDailyRule(t *testing.T) {
	loc := madrid(t)
	now := time.Date(2026, 12, 9, 13, 0, 0, 0, loc)
	rule := newDailyRule(now, loc, "Europe/Madrid")
	day := func(y int, m time.Month, d int) timeRange {
		_, r := localDay(time.Date(y, m, d, 12, 0, 0, 0, loc), loc)
		return r
	}
	row := func(tz string, computed time.Time) sessiondb.DailyTotal {
		return sessiondb.DailyTotal{Timezone: tz, ComputedAt: computed.UTC().Format(time.RFC3339)}
	}
	old := day(2026, 11, 20)  // 19 days back: past the recompute window
	young := day(2026, 12, 5) // still recomputed every night
	gone := day(2026, 8, 1)   // its minutes are deleted

	tests := []struct {
		name string
		row  sessiondb.DailyTotal
		day  timeRange
		want bool
	}{
		{"old and computed at its last nightly pass", row("Europe/Madrid", old.to.AddDate(0, 0, 6).Add(10*time.Minute)), old, true},
		{"old but computed early (server was down)", row("Europe/Madrid", old.to.Add(10*time.Minute)), old, false},
		{"old but in another timezone", row("UTC", old.to.AddDate(0, 0, 7)), old, false},
		{"young day uses minutes", row("Europe/Madrid", now), young, false},
		{"minutes gone: any row is better than none", row("UTC", gone.to.Add(time.Minute)), gone, true},
		{"unparseable computed_at", sessiondb.DailyTotal{Timezone: "Europe/Madrid", ComputedAt: "?"}, old, false},
	}
	for _, tc := range tests {
		if got := rule.use(tc.row, tc.day); got != tc.want {
			t.Errorf("%s: use = %v, want %v", tc.name, got, tc.want)
		}
	}
}
