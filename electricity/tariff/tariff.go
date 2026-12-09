// Package tariff prices grid energy for a Spanish 3.0TD access tariff on an
// indexed (spot pass-through) supply contract. It is pure: no I/O, no clock.
package tariff

import (
	"fmt"
	"time"
)

// Calendar decides the 3.0TD period of a local hour. Holidays are national
// holidays billed as P6; entries are "MM-DD" (every year) or "YYYY-MM-DD"
// (one date, for movable feasts).
type Calendar struct {
	holidays map[string]struct{}
}

// NewCalendar validates and indexes the holiday list.
func NewCalendar(holidays []string) (Calendar, error) {
	c := Calendar{holidays: make(map[string]struct{}, len(holidays))}
	for _, h := range holidays {
		switch len(h) {
		case len("01-02"):
			if _, err := time.Parse("01-02", h); err != nil {
				return Calendar{}, fmt.Errorf("holiday %q: want MM-DD or YYYY-MM-DD", h)
			}
		case len("2006-01-02"):
			if _, err := time.Parse("2006-01-02", h); err != nil {
				return Calendar{}, fmt.Errorf("holiday %q: want MM-DD or YYYY-MM-DD", h)
			}
		default:
			return Calendar{}, fmt.Errorf("holiday %q: want MM-DD or YYYY-MM-DD", h)
		}
		c.holidays[h] = struct{}{}
	}
	return c, nil
}

// IsHoliday reports whether the local date is a configured holiday.
func (c Calendar) IsHoliday(local time.Time) bool {
	if _, ok := c.holidays[local.Format("01-02")]; ok {
		return true
	}
	_, ok := c.holidays[local.Format("2006-01-02")]
	return ok
}

// OffDay reports a weekend or holiday: the whole day is P6, and load follows
// the weekend pattern.
func (c Calendar) OffDay(local time.Time) bool {
	wd := local.Weekday()
	return wd == time.Saturday || wd == time.Sunday || c.IsHoliday(local)
}

// season of the peninsula 3.0TD calendar (Circular CNMC 3/2020): high (A),
// medium-high (MA), medium (M), low (B).
var seasonOfMonth = [13]int{0, 0, 0, 1, 3, 3, 2, 0, 2, 2, 3, 1, 0} // index month → 0 A, 1 MA, 2 M, 3 B

// Period returns the 3.0TD period 1..6 of the hour that starts at local
// (a time in the site's zone). Weekdays: 00–08 P6; 09–14 and 18–22 peak;
// 08–09, 14–18 and 22–24 flat. Weekends and holidays: P6 all day.
func (c Calendar) Period(local time.Time) int {
	if c.OffDay(local) || local.Hour() < 8 {
		return 6
	}
	s := seasonOfMonth[local.Month()]
	h := local.Hour()
	if (h >= 9 && h < 14) || (h >= 18 && h < 22) {
		return 1 + s // peak: A P1, MA P2, M P3, B P4
	}
	return 2 + s // flat: A P2, MA P3, M P4, B P5
}

// Indexed is the energy price formula of an indexed contract:
//
//	buy €/kWh = Tax × (K × (spot €/MWh + Adder) × (1 + Loss) / 1000 + ATR[period])
//
// K is the supplier's factor on the market cost, Adder its margin and
// market charges in €/MWh, Loss the loss coefficient, ATR the access tariff
// (peajes + cargos) per period in €/kWh and Tax the electricity tax factor.
type Indexed struct {
	K           float64
	AdderEurMWh float64
	Loss        float64
	Tax         float64
	ATR         [6]float64 // P1..P6, €/kWh
}

// Buy returns the price of one imported kWh at the given spot and period.
func (p Indexed) Buy(spotEurMWh float64, period int) float64 {
	atr := 0.0
	if period >= 1 && period <= 6 {
		atr = p.ATR[period-1]
	}
	return p.Tax * (p.K*(spotEurMWh+p.AdderEurMWh)*(1+p.Loss)/1000 + atr)
}
