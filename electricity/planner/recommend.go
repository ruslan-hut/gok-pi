package planner

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
)

const (
	// minGridChargeKWh is the smallest night charge worth recommending.
	minGridChargeKWh = 5.0
	// holdEpsKWh is the slack in deciding that the plan holds the battery.
	holdEpsKWh = 0.5
)

// Request is everything the recommendation is computed from.
type Request struct {
	Site     Site
	Location *time.Location // the site's zone, for hour labels

	// Hours is the plan horizon on forecasts: the recommendation day first
	// (DayHours of them, 23–25 local hours), then any look-ahead hours that
	// keep the plan from emptying the battery at the end of the day. Hours
	// with GridCharge set form the night window.
	Hours    []Hour
	DayHours int

	StartSocKWh float64 // expected SoC at the start of the day
	CapacityKWh float64 // for percentages
}

// NightCharge is the grid charge advice for the night window.
type NightCharge struct {
	Charge       bool      `json:"charge"`
	TargetSocKWh float64   `json:"target_soc_kwh,omitempty"`
	TargetSocPct float64   `json:"target_soc_pct,omitempty"`
	GridKWh      float64   `json:"grid_kwh,omitempty"` // into the battery, AC side
	PowerKW      float64   `json:"power_kw,omitempty"`
	From         time.Time `json:"from,omitzero"`
	Until        time.Time `json:"until,omitzero"` // From + GridKWh / PowerKW

	// EffectivePriceEurKWh is what a delivered kWh of night energy costs:
	// night price × (1 + aux / power) / (ηc × ηd) + wear. CoveredPriceEurKWh
	// is the mean price of the hours the battery covers that day.
	EffectivePriceEurKWh float64 `json:"effective_price_eur_kwh,omitempty"`
	CoveredPriceEurKWh   float64 `json:"covered_price_eur_kwh,omitempty"`

	DeficitKWh float64 `json:"deficit_kwh"` // forecast Σ max(0, load − PV) over the day
	Reason     string  `json:"reason,omitempty"`
}

// HoldWindow is a run of hours in which the battery should not discharge.
type HoldWindow struct {
	From         time.Time `json:"from"`
	Until        time.Time `json:"until"`
	AvgBuyEurKWh float64   `json:"avg_buy_eur_kwh"`
}

// AdviceHour is one hour of the day as planned on the forecasts.
type AdviceHour struct {
	Hour
	SocStartKWh   float64 `json:"soc_start_kwh"`
	BatteryKWh    float64 `json:"battery_kwh"`
	GridKWh       float64 `json:"grid_kwh"`
	GridChargeKWh float64 `json:"grid_charge_kwh"`
	// ThresholdEurKWh is the price above which spending stored energy pays in
	// this hour: the plan's value of a stored kWh / ηd + wear.
	ThresholdEurKWh float64 `json:"threshold_eur_kwh"`
	Hold            bool    `json:"hold,omitempty"`
	Charge          bool    `json:"charge,omitempty"`
}

// Scenario is a run over the recommendation day.
type Scenario struct {
	Totals
	TotalEur    float64 `json:"total_eur"`
	AdjustedEur float64 `json:"adjusted_eur"` // TotalEur corrected for the SoC left at the end
}

func newScenario(t Totals, s Site, ref float64) Scenario {
	return Scenario{Totals: t, TotalEur: t.TotalEur(), AdjustedEur: t.AdjustedEur(s.EtaDischarge, ref)}
}

// Advice is the recommendation for one day.
type Advice struct {
	NightCharge NightCharge  `json:"night_charge"`
	Hold        []HoldWindow `json:"hold"`
	Policy      Policy       `json:"policy"`
	Hours       []AdviceHour `json:"hours"`

	LoadKWh float64 `json:"load_kwh"`
	PVKWh   float64 `json:"pv_kwh"`

	// RefPriceEurKWh is the day's mean buy price; AdjustedEur values the SoC
	// change over the day at it.
	RefPriceEurKWh float64  `json:"ref_price_eur_kwh"`
	Self           Scenario `json:"self"`        // plain self-consumption
	Recommended    Scenario `json:"recommended"` // following Policy
	Plan           Scenario `json:"plan"`        // the plan itself (lower bound on the forecast)

	Summary []string `json:"summary"`
}

// Recommend plans the day on forecasts and turns the plan into advice an
// operator can follow: whether and how far to charge from the grid at night,
// and in which hours not to discharge.
func Recommend(req Request) (Advice, error) {
	s := req.Site
	if err := s.Validate(); err != nil {
		return Advice{}, err
	}
	if req.DayHours <= 0 || req.DayHours > len(req.Hours) {
		return Advice{}, fmt.Errorf("day has %d hours, horizon %d", req.DayHours, len(req.Hours))
	}
	if req.Location == nil {
		return Advice{}, errors.New("location is required")
	}
	start := math.Min(math.Max(req.StartSocKWh, s.SocMinKWh), s.SocMaxKWh)

	plan := s.Solve(req.Hours, nil)
	_, steps := plan.Run(req.Hours, start)
	day := req.Hours[:req.DayHours]
	daySteps := steps[:req.DayHours]

	adv := Advice{Hold: []HoldWindow{}}
	var buySum float64
	for _, h := range day {
		adv.LoadKWh += h.LoadKW
		adv.PVKWh += h.PVKW
		buySum += h.BuyEurKWh
		adv.NightCharge.DeficitKWh += math.Max(0, h.net())
	}
	adv.RefPriceEurKWh = buySum / float64(len(day))

	adv.NightCharge, adv.Policy = nightCharge(req, s, day, steps, adv.NightCharge.DeficitKWh)

	// Hours and hold advice.
	adv.Hours = make([]AdviceHour, len(day))
	for i, h := range day {
		st := daySteps[i]
		next := steps[i].SocStartKWh
		if i+1 < len(steps) {
			next = steps[i+1].SocStartKWh
		}
		ah := AdviceHour{
			Hour:            h,
			SocStartKWh:     st.SocStartKWh,
			BatteryKWh:      st.BatteryKWh,
			GridKWh:         st.GridKWh,
			GridChargeKWh:   st.GridChargeKWh,
			ThresholdEurKWh: plan.StoredValue(i+1, next)/s.EtaDischarge + s.WearEurKWh,
			Charge:          adv.NightCharge.Charge && h.GridCharge && st.GridChargeKWh > 0,
		}
		capShare := math.Max(0, h.net()-s.GridCapKW)
		ah.Hold = !ah.Charge &&
			h.net()-capShare > holdEpsKWh &&
			st.SocStartKWh > s.SocMinKWh+holdEpsKWh &&
			st.BatteryKWh <= capShare+holdEpsKWh
		if ah.Hold {
			adv.Policy.Hold = append(adv.Policy.Hold, h.Start)
		}
		adv.Hours[i] = ah
	}
	adv.Hold = holdWindows(adv.Hours)

	selfT, _ := s.SimulateSelf(day, start)
	recT, _ := s.SimulatePolicy(day, start, adv.Policy)
	planT, _ := plan.Run(day, start)
	adv.Self = newScenario(selfT, s, adv.RefPriceEurKWh)
	adv.Recommended = newScenario(recT, s, adv.RefPriceEurKWh)
	adv.Plan = newScenario(planT, s, adv.RefPriceEurKWh)

	adv.Summary = summary(adv, req.Location)
	return adv, nil
}

// nightCharge reads the plan's grid charging in the day's night window and
// checks it against the day's deficit and prices.
func nightCharge(req Request, s Site, day []Hour, steps []Step, deficit float64) (NightCharge, Policy) {
	nc := NightCharge{DeficitKWh: deficit}
	first, last := -1, -1
	var gridKWh, priceSum float64
	for i, h := range day {
		if !h.GridCharge || steps[i].GridChargeKWh <= 0 {
			continue
		}
		if first < 0 {
			first = i
		}
		last = i
		gridKWh += steps[i].GridChargeKWh
		priceSum += steps[i].GridChargeKWh * h.BuyEurKWh
	}
	if first < 0 || gridKWh < minGridChargeKWh || s.MaxGridChargeKW <= 0 {
		nc.Reason = "plan does not charge from the grid"
		return nc, Policy{}
	}

	socBefore := steps[first].SocStartKWh
	target := s.SocMaxKWh
	if last+1 < len(steps) {
		target = steps[last+1].SocStartKWh
	}
	// Never beyond what the day's deficit can use.
	if limit := s.SocMinKWh + deficit/s.EtaDischarge; target > limit {
		target = limit
	}
	gridKWh = math.Max(0, (target-socBefore)/s.EtaCharge)
	if gridKWh < minGridChargeKWh {
		nc.Reason = "day deficit is covered without grid charging"
		return nc, Policy{}
	}

	nightPrice := priceSum / math.Max(1e-9, sumGrid(steps[first:last+1]))
	nc.EffectivePriceEurKWh = nightPrice*(1+s.GridChargeAuxKW/s.MaxGridChargeKW)/(s.EtaCharge*s.EtaDischarge) + s.WearEurKWh
	var covered, coveredKWh float64
	for i := last + 1; i < len(day); i++ {
		if b := steps[i].BatteryKWh; b > 0 {
			covered += b * day[i].BuyEurKWh
			coveredKWh += b
		}
	}
	if coveredKWh > 0 {
		nc.CoveredPriceEurKWh = covered / coveredKWh
	}
	if nc.CoveredPriceEurKWh <= nc.EffectivePriceEurKWh {
		nc.Reason = "night energy with losses is not cheaper than the hours it would cover"
		return nc, Policy{}
	}

	// The window runs from the first planned charging hour to the end of the
	// night window that hour belongs to.
	until := day[first].Start.Add(time.Hour)
	for i := first + 1; i < len(day) && day[i].GridCharge && day[i].Start.Equal(until); i++ {
		until = day[i].Start.Add(time.Hour)
	}

	nc.Charge = true
	nc.TargetSocKWh = target
	if req.CapacityKWh > 0 {
		nc.TargetSocPct = target / req.CapacityKWh * 100
	}
	nc.GridKWh = gridKWh
	nc.PowerKW = s.MaxGridChargeKW
	nc.From = day[first].Start
	dur := time.Duration(gridKWh / s.MaxGridChargeKW * float64(time.Hour))
	nc.Until = nc.From.Add(dur).Add(5*time.Minute - 1).Truncate(5 * time.Minute)
	if nc.Until.After(until) {
		nc.Until = until
	}
	return nc, Policy{ChargeFrom: nc.From, ChargeUntil: until, TargetSocKWh: target, ChargePowerKW: s.MaxGridChargeKW}
}

func sumGrid(steps []Step) float64 {
	var s float64
	for _, st := range steps {
		s += st.GridChargeKWh
	}
	return s
}

func holdWindows(hours []AdviceHour) []HoldWindow {
	out := []HoldWindow{}
	var cur *HoldWindow
	var n int
	for _, h := range hours {
		if !h.Hold {
			cur = nil
			continue
		}
		if cur != nil && cur.Until.Equal(h.Start) {
			cur.Until = h.Start.Add(time.Hour)
			cur.AvgBuyEurKWh = (cur.AvgBuyEurKWh*float64(n) + h.BuyEurKWh) / float64(n+1)
			n++
			continue
		}
		out = append(out, HoldWindow{From: h.Start, Until: h.Start.Add(time.Hour), AvgBuyEurKWh: h.BuyEurKWh})
		cur, n = &out[len(out)-1], 1
	}
	return out
}

// summary is the advice in Russian, the operator's language.
func summary(a Advice, loc *time.Location) []string {
	var out []string
	nc := a.NightCharge
	if nc.Charge {
		out = append(out, fmt.Sprintf("Зарядить из сети до %s %% (≈%s кВт·ч, %s кВт %s–%s)",
			num(nc.TargetSocPct, 0), num(nc.GridKWh, 0), num(nc.PowerKW, 0),
			nc.From.In(loc).Format("15:04"), nc.Until.In(loc).Format("15:04")))
	} else {
		out = append(out, "Ночью не заряжать из сети")
	}

	if len(a.Hold) == 0 {
		out = append(out, "Разряжать на любую нагрузку весь день")
	} else {
		parts := make([]string, len(a.Hold))
		for i, w := range a.Hold {
			parts[i] = fmt.Sprintf("%s–%s (сеть %s €/кВт·ч)", hourLabel(w.From, loc), hourLabel(w.Until, loc), num(w.AvgBuyEurKWh, 2))
		}
		out = append(out, "Не разряжать "+strings.Join(parts, ", "))
	}

	diff := a.Self.AdjustedEur - a.Recommended.AdjustedEur
	verdict := "без разницы"
	switch {
	case diff >= 0.005:
		verdict = "экономия " + num(diff, 2) + " €"
	case diff <= -0.005:
		verdict = "дороже на " + num(-diff, 2) + " €"
	}
	out = append(out, fmt.Sprintf("Прогноз: нагрузка %s кВт·ч, PV %s кВт·ч; %s € против %s € при self-consumption (%s)",
		num(a.LoadKWh, 0), num(a.PVKWh, 0), num(a.Recommended.AdjustedEur, 2), num(a.Self.AdjustedEur, 2), verdict))
	return out
}

func hourLabel(t time.Time, loc *time.Location) string {
	l := t.In(loc)
	if l.Hour() == 0 && l.Minute() == 0 {
		// The end of the day reads better as 24 than as 00.
		if prev := t.Add(-time.Hour).In(loc); prev.Hour() == 23 {
			return "24"
		}
	}
	return l.Format("15")
}

// num formats with a decimal comma.
func num(v float64, decimals int) string {
	if math.Abs(v) < 0.5*math.Pow(10, -float64(decimals)) {
		v = 0 // no "-0,00"
	}
	return strings.Replace(fmt.Sprintf("%.*f", decimals, v), ".", ",", 1)
}
