package recommend

import (
	"math"
	"sort"
	"time"

	"gok-pi/remote/server/sessiondb"
)

// minMinutesPerHour is how much of an hour the history must cover for the
// hour to count, in the load forecast and in the evaluation.
const minMinutesPerHour = 30

// hourAgg is one UTC hour of minute buckets.
type hourAgg struct {
	minutes     int
	loadW       float64 // sums of the minute means
	pvW         float64
	importWh    float64 // Σ max(0, −grid) / 60 over the minutes present
	exportWh    float64
	dischargeWh float64
}

func (a *hourAgg) loadKW() float64 { return a.loadW / float64(a.minutes) / 1000 }
func (a *hourAgg) pvKW() float64   { return a.pvW / float64(a.minutes) / 1000 }

// scale extends a partial hour's energy to the full hour.
func (a *hourAgg) scale() float64 { return 60 / float64(a.minutes) / 1000 }

// aggregateHours groups minute buckets by UTC hour. Minute buckets average
// power, so the import is taken minute by minute before summing: averaging
// first would net an hour's export against its import.
func aggregateHours(points []sessiondb.TelemetryPoint) map[time.Time]*hourAgg {
	out := make(map[time.Time]*hourAgg)
	for _, p := range points {
		if p.Samples <= 0 {
			continue
		}
		t, err := time.Parse(time.RFC3339, p.Bucket)
		if err != nil {
			continue
		}
		h := t.UTC().Truncate(time.Hour)
		a, ok := out[h]
		if !ok {
			a = &hourAgg{}
			out[h] = a
		}
		a.minutes++
		a.loadW += p.ConsumptionAvgW
		a.pvW += p.ProductionAvgW
		// Grid is + export, − import; battery power is + discharge.
		a.importWh += math.Max(0, -p.GridAvgW) / 60
		a.exportWh += math.Max(0, p.GridAvgW) / 60
		a.dischargeWh += math.Max(0, p.PacAvgW) / 60
	}
	return out
}

// loadForecast is the forecast load per target hour.
type loadForecast struct {
	mean, quantile []float64 // kW
	samples        []int     // past days behind each hour (0 = no history, load 0)
	days           int       // distinct past days with usable history
}

type dayHour struct {
	date string // local
	hour int    // local
}

// forecastLoad forecasts each target hour from the same local hour of past
// days of the same day type (workday, or weekend/holiday): the mean and the
// configured quantile. An hour with no same-type history falls back to all
// past days.
func (s *site) forecastLoad(hist map[time.Time]*hourAgg, targets []time.Time) loadForecast {
	type acc struct {
		minutes int
		loadW   float64
	}
	byDayHour := make(map[dayHour]*acc)
	for h, a := range hist {
		l := h.In(s.loc)
		k := dayHour{date: l.Format("2006-01-02"), hour: l.Hour()}
		x, ok := byDayHour[k]
		if !ok {
			x = &acc{}
			byDayHour[k] = x
		}
		// The DST fall-back hour occurs twice; both go into the same local hour.
		x.minutes += a.minutes
		x.loadW += a.loadW
	}

	type sample struct {
		off bool
		kw  float64
	}
	byHour := make(map[int][]sample)
	days := make(map[string]struct{})
	for k, x := range byDayHour {
		if x.minutes < minMinutesPerHour {
			continue
		}
		d, _ := time.ParseInLocation("2006-01-02", k.date, s.loc)
		byHour[k.hour] = append(byHour[k.hour], sample{off: s.calendar.OffDay(d), kw: x.loadW / float64(x.minutes) / 1000})
		days[k.date] = struct{}{}
	}

	f := loadForecast{
		mean:     make([]float64, len(targets)),
		quantile: make([]float64, len(targets)),
		samples:  make([]int, len(targets)),
		days:     len(days),
	}
	for i, t := range targets {
		l := t.In(s.loc)
		off := s.calendar.OffDay(l)
		var same, all []float64
		for _, smp := range byHour[l.Hour()] {
			all = append(all, smp.kw)
			if smp.off == off {
				same = append(same, smp.kw)
			}
		}
		vals := same
		if len(vals) == 0 {
			vals = all
		}
		if len(vals) == 0 {
			continue
		}
		f.samples[i] = len(vals)
		f.mean[i] = mean(vals)
		f.quantile[i] = quantile(vals, s.quantile)
	}
	return f
}

func mean(v []float64) float64 {
	var s float64
	for _, x := range v {
		s += x
	}
	return s / float64(len(v))
}

// quantile interpolates linearly between order statistics (numpy's default).
func quantile(v []float64, q float64) float64 {
	s := append([]float64(nil), v...)
	sort.Float64s(s)
	pos := q * float64(len(s)-1)
	i := int(pos)
	if i >= len(s)-1 {
		return s[len(s)-1]
	}
	f := pos - float64(i)
	return s[i]*(1-f) + s[i+1]*f
}

// socAt returns the USOC of the minute bucket nearest to t within tol.
func socAt(points []sessiondb.TelemetryPoint, t time.Time, tol time.Duration) (float64, time.Time, bool) {
	best := tol + 1
	var soc float64
	var at time.Time
	for _, p := range points {
		if p.Samples <= 0 {
			continue
		}
		b, err := time.Parse(time.RFC3339, p.Bucket)
		if err != nil {
			continue
		}
		d := b.Sub(t)
		if d < 0 {
			d = -d
		}
		if d < best {
			best, soc, at = d, p.USOC, b
		}
	}
	return soc, at, best <= tol
}
