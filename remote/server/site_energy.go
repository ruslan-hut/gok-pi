package server

import (
	"fmt"
	"math"
	"time"

	"gok-pi/remote/server/sessiondb"
)

// Site energy from the minute history (service API, P-188).
//
// A minute bucket holds mean powers, so each minute contributes mean/60 Wh.
// Import and export, charge and discharge are split minute by minute before
// summing: netting first would hide an hour that both imported and exported.
// Minutes with no data contribute nothing; coverage says how many there were.

// defaultSiteTimezone is used when an agent's config names no timezone.
const defaultSiteTimezone = "Europe/Madrid"

// timeRange is a half-open interval [from, to).
type timeRange struct {
	from, to time.Time
}

// energyAcc accumulates energy over an interval, from minute buckets and
// stored daily totals.
type energyAcc struct {
	pvWh, loadWh           float64
	importWh, exportWh     float64
	chargeWh, dischargeWh  float64
	gridChargeWh           float64
	minutes                int
	socMin, socMax, socEnd float64
	socEndAt               time.Time
	hasSoc                 bool
	dailyDays              int // days taken from daily_totals
}

// addMinute folds one minute bucket in.
func (a *energyAcc) addMinute(p sessiondb.TelemetryPoint, at time.Time) {
	if p.Samples <= 0 {
		return
	}
	importW := math.Max(0, -p.GridAvgW) // grid is + export, − import
	chargeW := math.Max(0, -p.PacAvgW)  // battery is + discharge, − charge

	a.pvWh += math.Max(0, p.ProductionAvgW) / 60
	a.loadWh += math.Max(0, p.ConsumptionAvgW) / 60
	a.importWh += importW / 60
	a.exportWh += math.Max(0, p.GridAvgW) / 60
	a.chargeWh += chargeW / 60
	a.dischargeWh += math.Max(0, p.PacAvgW) / 60
	// Charging while importing draws the charge from the grid, up to the import.
	a.gridChargeWh += math.Min(chargeW, importW) / 60
	a.minutes++
	a.observeSoc(p.USOC, p.USOC, p.USOC, at)
}

// addDaily folds a stored day in.
func (a *energyAcc) addDaily(d sessiondb.DailyTotal, end time.Time) {
	a.pvWh += d.PVWh
	a.loadWh += d.LoadWh
	a.importWh += d.ImportWh
	a.exportWh += d.ExportWh
	a.chargeWh += d.ChargeWh
	a.dischargeWh += d.DischargeWh
	a.gridChargeWh += d.GridChargeWh
	a.minutes += d.Minutes
	a.dailyDays++
	if d.Minutes > 0 {
		a.observeSoc(d.SocMin, d.SocMax, d.SocEnd, end)
	}
}

func (a *energyAcc) observeSoc(lo, hi, end float64, at time.Time) {
	if !a.hasSoc {
		a.socMin, a.socMax = lo, hi
		a.hasSoc = true
	} else {
		a.socMin = math.Min(a.socMin, lo)
		a.socMax = math.Max(a.socMax, hi)
	}
	if !at.Before(a.socEndAt) {
		a.socEnd, a.socEndAt = end, at
	}
}

// merge adds another battery's interval into a site total.
func (a *energyAcc) merge(b energyAcc) {
	a.pvWh += b.pvWh
	a.loadWh += b.loadWh
	a.importWh += b.importWh
	a.exportWh += b.exportWh
	a.chargeWh += b.chargeWh
	a.dischargeWh += b.dischargeWh
	a.gridChargeWh += b.gridChargeWh
}

// localDay returns the local day containing t: its date and [start, end).
// DST days are 23 or 25 hours long.
func localDay(t time.Time, loc *time.Location) (string, timeRange) {
	l := t.In(loc)
	start := time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, loc)
	end := time.Date(l.Year(), l.Month(), l.Day()+1, 0, 0, 0, 0, loc)
	return start.Format(time.DateOnly), timeRange{from: start, to: end}
}

// seriesStep is a series bucket size.
type seriesStep string

const (
	step15m seriesStep = "15m"
	step1h  seriesStep = "1h"
	step1d  seriesStep = "1d"
)

// maxSeriesBuckets caps one series response.
const maxSeriesBuckets = 5000

// seriesBuckets splits [from, to) into buckets of step. The first bucket starts
// at from rounded down to the step: 15m and 1h buckets on the clock (absolute
// time, so a DST day has 92/100 quarters and 23/25 hours), 1d buckets at local
// midnight. The last bucket ends at its natural end, which may be after to.
func seriesBuckets(from, to time.Time, step seriesStep, loc *time.Location) ([]timeRange, error) {
	if !to.After(from) {
		return nil, fmt.Errorf("to must be after from")
	}
	var out []timeRange
	switch step {
	case step15m, step1h:
		d := 15 * time.Minute
		if step == step1h {
			d = time.Hour
		}
		// Truncate works on absolute time; for whole- and half-hour offsets the
		// clock and the absolute grid agree.
		for t := from.Truncate(d); t.Before(to); t = t.Add(d) {
			if len(out) == maxSeriesBuckets {
				return nil, fmt.Errorf("more than %d buckets: narrow the range or use a larger bucket", maxSeriesBuckets)
			}
			out = append(out, timeRange{from: t, to: t.Add(d)})
		}
	case step1d:
		_, day := localDay(from, loc)
		for t := day.from; t.Before(to); {
			if len(out) == maxSeriesBuckets {
				return nil, fmt.Errorf("more than %d buckets: narrow the range", maxSeriesBuckets)
			}
			_, d := localDay(t, loc)
			out = append(out, d)
			t = d.to
		}
	default:
		return nil, fmt.Errorf("bucket must be 15m, 1h or 1d")
	}
	return out, nil
}

// expectedMinutes is the length of r up to now, in whole minutes: a bucket in
// progress is measured against its elapsed part.
func expectedMinutes(r timeRange, now time.Time) int {
	to := r.to
	if now.Before(to) {
		to = now
	}
	if !to.After(r.from) {
		return 0
	}
	return int(to.Sub(r.from) / time.Minute)
}

// accumulateBuckets sums one battery's data into each bucket. A stored day is
// used in place of its minutes when the day lies wholly inside a bucket and
// useDaily accepts it (see dailyRule). Points outside every bucket are
// ignored; buckets must be sorted and must not overlap.
func accumulateBuckets(points []sessiondb.TelemetryPoint, daily []sessiondb.DailyTotal, buckets []timeRange, loc *time.Location, useDaily func(sessiondb.DailyTotal, timeRange) bool) []energyAcc {
	acc := make([]energyAcc, len(buckets))
	if len(buckets) == 0 {
		return acc
	}

	usedDays := make(map[string]bool)
	for _, d := range daily {
		start, err := time.ParseInLocation(time.DateOnly, d.Date, loc)
		if err != nil {
			continue
		}
		_, day := localDay(start, loc)
		if useDaily == nil || !useDaily(d, day) {
			continue
		}
		i := bucketIndex(buckets, day.from)
		if i < 0 || day.to.After(buckets[i].to) {
			continue
		}
		acc[i].addDaily(d, day.to)
		usedDays[d.Date] = true
	}

	for _, p := range points {
		at, err := time.Parse(time.RFC3339, p.Bucket)
		if err != nil {
			continue
		}
		if len(usedDays) > 0 && usedDays[at.In(loc).Format(time.DateOnly)] {
			continue
		}
		if i := bucketIndex(buckets, at); i >= 0 {
			acc[i].addMinute(p, at)
		}
	}
	return acc
}

// bucketIndex finds the bucket containing t, or −1.
func bucketIndex(buckets []timeRange, t time.Time) int {
	lo, hi := 0, len(buckets)
	for lo < hi {
		mid := (lo + hi) / 2
		switch {
		case t.Before(buckets[mid].from):
			hi = mid
		case !t.Before(buckets[mid].to):
			lo = mid + 1
		default:
			return mid
		}
	}
	return -1
}

// dailyTotal turns one day's accumulated minutes into a stored row.
func dailyTotal(agentID, battery, date, tz string, day timeRange, a energyAcc, now time.Time) sessiondb.DailyTotal {
	return sessiondb.DailyTotal{
		AgentID:         agentID,
		BatteryName:     battery,
		Date:            date,
		Timezone:        tz,
		PVWh:            roundTo(a.pvWh, 1),
		LoadWh:          roundTo(a.loadWh, 1),
		ImportWh:        roundTo(a.importWh, 1),
		ExportWh:        roundTo(a.exportWh, 1),
		ChargeWh:        roundTo(a.chargeWh, 1),
		DischargeWh:     roundTo(a.dischargeWh, 1),
		GridChargeWh:    roundTo(a.gridChargeWh, 1),
		SocMin:          a.socMin,
		SocMax:          a.socMax,
		SocEnd:          a.socEnd,
		Minutes:         a.minutes,
		ExpectedMinutes: int(day.to.Sub(day.from) / time.Minute),
		ComputedAt:      now.UTC().Format(time.RFC3339),
	}
}

// coverage is the share of expected minutes that carry data, capped at 1.
func coverage(minutes, expected int) float64 {
	if expected <= 0 {
		return 0
	}
	return roundTo(math.Min(1, float64(minutes)/float64(expected)), 3)
}

func kwh(wh float64) float64 { return roundTo(wh/1000, 3) }
