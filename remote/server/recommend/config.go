// Package recommend produces the daily battery recommendation for a site and
// the next day's fact-vs-recommendation evaluation (P-179). It only reads:
// prices from REE, a PV forecast from Open-Meteo and the server's own
// telemetry history. Nothing is written to any battery or logger; the
// recommendation is advice for the operator.
package recommend

import (
	"errors"
	"fmt"
	"time"

	"gok-pi/electricity/planner"
	"gok-pi/electricity/pvforecast"
	"gok-pi/electricity/tariff"
)

// Config is one site (an agent's battery) in the control server's config,
// under `recommendations:`. Zero values of optional keys take the defaults
// listed in doc/site-recommendation.md.
type Config struct {
	Enabled  bool   `yaml:"enabled"`
	AgentID  string `yaml:"agent_id"`
	Battery  string `yaml:"battery"`
	Timezone string `yaml:"timezone"` // default Europe/Madrid

	// ComputeHour is the local hour from which tomorrow's recommendation is
	// computed (retried every 15 minutes until the prices are out).
	ComputeHour *int `yaml:"compute_hour"` // default 20
	// EvaluateHour is the local hour from which the previous day is evaluated.
	EvaluateHour *int `yaml:"evaluate_hour"` // default 1
	// LookaheadHours extend the plan past midnight so it does not empty the
	// battery at the end of the day. Their prices repeat the day's.
	LookaheadHours *int `yaml:"lookahead_hours"` // default 12

	BatteryModel BatteryConfig `yaml:"battery_model"`
	Grid         GridConfig    `yaml:"grid"`
	PV           PVConfig      `yaml:"pv"`
	Price        PriceConfig   `yaml:"price"`
	Load         LoadConfig    `yaml:"load"`

	// Plan tuning; rarely changed.
	StepKWh              float64  `yaml:"step_kwh"`                 // default 10
	OverCapPenaltyEurKWh *float64 `yaml:"over_cap_penalty_eur_kwh"` // default 1
}

type BatteryConfig struct {
	CapacityKWh    float64  `yaml:"capacity_kwh"`
	SocMinPct      *float64 `yaml:"soc_min_pct"` // default 5
	SocMaxPct      float64  `yaml:"soc_max_pct"` // default 100
	MaxChargeKW    float64  `yaml:"max_charge_kw"`
	MaxDischargeKW float64  `yaml:"max_discharge_kw"`
	EtaCharge      float64  `yaml:"eta_charge"`    // default 0.95
	EtaDischarge   float64  `yaml:"eta_discharge"` // default 0.95
	WearEurKWh     float64  `yaml:"wear_eur_kwh"`  // per kWh discharged
}

type GridConfig struct {
	ImportCapKW    float64 `yaml:"import_cap_kw"`
	MaxChargeKW    float64 `yaml:"max_charge_kw"`    // grid → battery; 0 = never charge from the grid
	NightStartHour *int    `yaml:"night_start_hour"` // local, default 0
	NightEndHour   *int    `yaml:"night_end_hour"`   // local, exclusive, default 7
	ChargeAuxKW    float64 `yaml:"charge_aux_kw"`    // extra load while grid charging
	ExportEurKWh   float64 `yaml:"export_eur_kwh"`
}

type PVConfig struct {
	Latitude  float64 `yaml:"latitude"`
	Longitude float64 `yaml:"longitude"`
	Tilt      float64 `yaml:"tilt"`
	Azimuth   float64 `yaml:"azimuth"` // Open-Meteo: 0 south, −90 east, 90 west
	ACCapKW   float64 `yaml:"ac_cap_kw"`
	// KWPerKWm2 is kW of AC output per kW/m² of plane-of-array irradiance,
	// January to December. All zero = no PV.
	KWPerKWm2 []float64 `yaml:"kw_per_kwm2"`
}

type PriceConfig struct {
	K           float64   `yaml:"k"` // default 1
	AdderEurMWh float64   `yaml:"adder_eur_mwh"`
	Loss        float64   `yaml:"loss"`
	Tax         float64   `yaml:"tax"`         // default 1
	ATREurKWh   []float64 `yaml:"atr_eur_kwh"` // P1..P6
	Holidays    []string  `yaml:"holidays"`    // MM-DD or YYYY-MM-DD, billed as P6
}

type LoadConfig struct {
	LookbackDays int     `yaml:"lookback_days"` // default 28, at most 90 (history retention)
	Quantile     float64 `yaml:"quantile"`      // default 0.8
	PlanWith     string  `yaml:"plan_with"`     // "mean" (default) or "quantile"
}

func intOr(p *int, def int) int {
	if p == nil {
		return def
	}
	return *p
}

func floatOr(p *float64, def float64) float64 {
	if p == nil {
		return def
	}
	return *p
}

func orDefault(v, def float64) float64 {
	if v == 0 {
		return def
	}
	return v
}

// site is a validated config with its derived model.
type site struct {
	cfg      Config
	loc      *time.Location
	model    planner.Site
	capacity float64
	calendar tariff.Calendar
	price    tariff.Indexed
	plane    pvforecast.Plane
	pvCoef   [12]float64
	hasPV    bool

	computeHour, evaluateHour, lookahead int
	nightStart, nightEnd                 int
	lookbackDays                         int
	quantile                             float64
	planWithQuantile                     bool
}

const maxLookbackDays = 90

// build validates c and derives the model. Every problem is reported.
func build(c Config) (*site, error) {
	var errs []error
	bad := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	if c.AgentID == "" || c.Battery == "" {
		bad("agent_id and battery are required")
	}
	tz := c.Timezone
	if tz == "" {
		tz = "Europe/Madrid"
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		bad("timezone %q: %v", tz, err)
	}

	s := &site{
		cfg:          c,
		loc:          loc,
		capacity:     c.BatteryModel.CapacityKWh,
		computeHour:  intOr(c.ComputeHour, 20),
		evaluateHour: intOr(c.EvaluateHour, 1),
		lookahead:    intOr(c.LookaheadHours, 12),
		nightStart:   intOr(c.Grid.NightStartHour, 0),
		nightEnd:     intOr(c.Grid.NightEndHour, 7),
		lookbackDays: c.Load.LookbackDays,
		quantile:     orDefault(c.Load.Quantile, 0.8),
	}
	if s.lookbackDays == 0 {
		s.lookbackDays = 28
	}
	for name, h := range map[string]int{"compute_hour": s.computeHour, "evaluate_hour": s.evaluateHour} {
		if h < 0 || h > 23 {
			bad("%s %d: want 0–23", name, h)
		}
	}
	if s.lookahead < 0 || s.lookahead > 24 {
		bad("lookahead_hours %d: want 0–24", s.lookahead)
	}
	if s.nightStart < 0 || s.nightStart > 23 || s.nightEnd < 1 || s.nightEnd > 24 || s.nightEnd <= s.nightStart {
		bad("night window %d–%d: want 0 ≤ start < end ≤ 24", s.nightStart, s.nightEnd)
	}
	if s.lookbackDays < 1 || s.lookbackDays > maxLookbackDays {
		bad("load.lookback_days %d: want 1–%d", s.lookbackDays, maxLookbackDays)
	}
	if s.quantile <= 0 || s.quantile > 1 {
		bad("load.quantile %v: want (0, 1]", s.quantile)
	}
	switch c.Load.PlanWith {
	case "", "mean":
	case "quantile":
		s.planWithQuantile = true
	default:
		bad("load.plan_with %q: want mean or quantile", c.Load.PlanWith)
	}

	b := c.BatteryModel
	if b.CapacityKWh <= 0 {
		bad("battery_model.capacity_kwh is required")
	}
	socMin, socMax := floatOr(b.SocMinPct, 5), orDefault(b.SocMaxPct, 100)
	if socMin < 0 || socMax > 100 || socMin >= socMax {
		bad("battery_model soc %v–%v %%: want 0 ≤ min < max ≤ 100", socMin, socMax)
	}
	s.model = planner.Site{
		SocMinKWh:            b.CapacityKWh * socMin / 100,
		SocMaxKWh:            b.CapacityKWh * socMax / 100,
		MaxChargeKW:          b.MaxChargeKW,
		MaxDischargeKW:       b.MaxDischargeKW,
		EtaCharge:            orDefault(b.EtaCharge, 0.95),
		EtaDischarge:         orDefault(b.EtaDischarge, 0.95),
		GridCapKW:            c.Grid.ImportCapKW,
		OverCapPenaltyEurKWh: floatOr(c.OverCapPenaltyEurKWh, 1),
		MaxGridChargeKW:      c.Grid.MaxChargeKW,
		GridChargeAuxKW:      c.Grid.ChargeAuxKW,
		WearEurKWh:           b.WearEurKWh,
		ExportEurKWh:         c.Grid.ExportEurKWh,
		StepKWh:              orDefault(c.StepKWh, 10),
	}
	if b.CapacityKWh > 0 {
		if err := s.model.Validate(); err != nil {
			bad("battery/grid: %v", err)
		}
	}

	if len(c.PV.KWPerKWm2) != 0 && len(c.PV.KWPerKWm2) != 12 {
		bad("pv.kw_per_kwm2 has %d values, want 12 (January–December)", len(c.PV.KWPerKWm2))
	}
	for i, v := range c.PV.KWPerKWm2 {
		if i < 12 {
			s.pvCoef[i] = v
		}
		if v < 0 {
			bad("pv.kw_per_kwm2[%d] is negative", i)
		}
		if v > 0 {
			s.hasPV = true
		}
	}
	if s.hasPV {
		if c.PV.Latitude < -90 || c.PV.Latitude > 90 || c.PV.Longitude < -180 || c.PV.Longitude > 180 ||
			(c.PV.Latitude == 0 && c.PV.Longitude == 0) {
			bad("pv latitude/longitude are required and must be valid")
		}
		if c.PV.Tilt < 0 || c.PV.Tilt > 90 || c.PV.Azimuth < -180 || c.PV.Azimuth > 180 {
			bad("pv tilt 0–90 and azimuth −180–180 degrees")
		}
		if c.PV.ACCapKW <= 0 {
			bad("pv.ac_cap_kw is required with PV")
		}
	}
	s.plane = pvforecast.Plane{Latitude: c.PV.Latitude, Longitude: c.PV.Longitude, Tilt: c.PV.Tilt, Azimuth: c.PV.Azimuth}

	p := c.Price
	if len(p.ATREurKWh) != 6 {
		bad("price.atr_eur_kwh has %d values, want 6 (P1..P6)", len(p.ATREurKWh))
	}
	s.price = tariff.Indexed{K: orDefault(p.K, 1), AdderEurMWh: p.AdderEurMWh, Loss: p.Loss, Tax: orDefault(p.Tax, 1)}
	copy(s.price.ATR[:], p.ATREurKWh)
	for _, v := range s.price.ATR {
		if v < 0 {
			bad("price.atr_eur_kwh must not be negative")
			break
		}
	}
	if s.price.K <= 0 || s.price.Tax <= 0 || s.price.Loss < 0 || s.price.Loss >= 1 {
		bad("price: k and tax must be positive, loss in [0, 1)")
	}
	cal, err := tariff.NewCalendar(p.Holidays)
	if err != nil {
		bad("price.holidays: %v", err)
	}
	s.calendar = cal

	if len(errs) > 0 {
		return nil, fmt.Errorf("recommendation %s/%s: %w", c.AgentID, c.Battery, errors.Join(errs...))
	}
	return s, nil
}

// inNight reports whether the local hour is in the grid charge window.
func (s *site) inNight(local time.Time) bool {
	h := local.Hour()
	return h >= s.nightStart && h < s.nightEnd
}

// pvKW is the PV power from irradiance at the hour starting at utc.
func (s *site) pvKW(utc time.Time, gti float64) float64 {
	return pvforecast.PowerKW(gti, s.pvCoef[utc.In(s.loc).Month()-1], s.cfg.PV.ACCapKW)
}
