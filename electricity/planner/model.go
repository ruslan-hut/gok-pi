// Package planner is the hourly battery model behind the site recommendation:
// simulations of plain self-consumption and of a recommendation, and a
// dynamic-programming plan over state of charge. It is pure: no I/O, no clock.
//
// The model is hourly. Every hour is one step; power in kW over an hour is
// energy in kWh, so the two are used interchangeably. Battery exchange b is
// measured at the AC terminals: b > 0 discharges, b < 0 charges. Storing
// −b kWh adds −b × EtaCharge to the state of charge; delivering b kWh takes
// b / EtaDischarge from it. 15-minute peaks are not visible at this
// resolution; they are kept by the evsys dynamic limit, not here.
package planner

import (
	"errors"
	"fmt"
	"math"
	"time"
)

// Site holds the battery and grid parameters of the model.
type Site struct {
	SocMinKWh      float64 // lowest state of charge the battery is run to
	SocMaxKWh      float64 // highest state of charge
	MaxChargeKW    float64
	MaxDischargeKW float64
	EtaCharge      float64 // AC → stored
	EtaDischarge   float64 // stored → AC

	GridCapKW float64 // import cap; energy above it is penalised in the plan
	// OverCapPenaltyEurKWh makes the plan avoid hours above GridCapKW. It is a
	// modelling device, not a price, and is left out of reported costs.
	OverCapPenaltyEurKWh float64

	// MaxGridChargeKW is the grid charging power in hours that allow it.
	MaxGridChargeKW float64
	// GridChargeAuxKW is extra site load observed for every hour in which the
	// battery charges from the grid (a site quirk, 0 if not seen).
	GridChargeAuxKW float64

	WearEurKWh   float64 // battery wear per kWh discharged
	ExportEurKWh float64 // value of exported energy (0 when compensation is capped)

	StepKWh float64 // spacing of the SoC nodes in the plan
}

// Validate rejects parameters the model cannot work with.
func (s Site) Validate() error {
	var errs []error
	if s.SocMinKWh < 0 || s.SocMaxKWh <= s.SocMinKWh {
		errs = append(errs, fmt.Errorf("soc range %.1f–%.1f kWh is empty", s.SocMinKWh, s.SocMaxKWh))
	}
	if s.MaxChargeKW <= 0 || s.MaxDischargeKW <= 0 {
		errs = append(errs, errors.New("max charge and discharge power must be positive"))
	}
	if s.EtaCharge <= 0 || s.EtaCharge > 1 || s.EtaDischarge <= 0 || s.EtaDischarge > 1 {
		errs = append(errs, errors.New("efficiencies must be in (0, 1]"))
	}
	if s.GridCapKW <= 0 {
		errs = append(errs, errors.New("grid cap must be positive"))
	}
	if s.MaxGridChargeKW < 0 || s.GridChargeAuxKW < 0 || s.WearEurKWh < 0 || s.ExportEurKWh < 0 || s.OverCapPenaltyEurKWh < 0 {
		errs = append(errs, errors.New("grid charge power, aux load, wear, export value and penalty must not be negative"))
	}
	if s.StepKWh <= 0 || s.StepKWh > s.SocMaxKWh-s.SocMinKWh {
		errs = append(errs, errors.New("soc step must be positive and within the soc range"))
	}
	return errors.Join(errs...)
}

// Hour is one step of the model.
type Hour struct {
	Start      time.Time `json:"start"` // UTC
	BuyEurKWh  float64   `json:"buy_eur_kwh"`
	LoadKW     float64   `json:"load_kw"`
	PVKW       float64   `json:"pv_kw"`
	GridCharge bool      `json:"grid_charge,omitempty"` // grid charging allowed in this hour (plan only)
}

func (h Hour) net() float64 { return h.LoadKW - h.PVKW }

// Totals accumulates the outcome of a run over a set of hours.
type Totals struct {
	ImportKWh     float64 `json:"import_kwh"` // including the aux load while grid charging
	ExportKWh     float64 `json:"export_kwh"`
	DischargeKWh  float64 `json:"discharge_kwh"`   // battery → AC
	GridChargeKWh float64 `json:"grid_charge_kwh"` // grid → battery, AC side
	OverCapKWh    float64 `json:"over_cap_kwh"`    // import above the grid cap

	EnergyEur float64 `json:"energy_eur"` // imports × buy price
	WearEur   float64 `json:"wear_eur"`
	ExportEur float64 `json:"export_eur"` // credit for exports

	StartSocKWh float64 `json:"start_soc_kwh"`
	EndSocKWh   float64 `json:"end_soc_kwh"`
}

// TotalEur is energy plus wear minus export credit.
func (t Totals) TotalEur() float64 { return t.EnergyEur + t.WearEur - t.ExportEur }

// AdjustedEur makes runs that end at different states of charge comparable:
// the stored energy gained (or spent) over the run is credited (or charged)
// at refEurKWh per kWh it can deliver.
func (t Totals) AdjustedEur(etaDischarge, refEurKWh float64) float64 {
	return t.TotalEur() - (t.EndSocKWh-t.StartSocKWh)*etaDischarge*refEurKWh
}

// Step is one hour of a run, for display and for the plan's derived advice.
type Step struct {
	Start         time.Time `json:"start"`
	SocStartKWh   float64   `json:"soc_start_kwh"`
	BatteryKWh    float64   `json:"battery_kwh"`     // + discharge, − charge
	GridKWh       float64   `json:"grid_kwh"`        // + import, − export (without aux)
	GridChargeKWh float64   `json:"grid_charge_kwh"` // part of the charge that came from the grid
	CostEur       float64   `json:"cost_eur"`        // energy + wear − export credit
}

func (s Site) account(t *Totals, h Hour, grid, dis, gch float64) float64 {
	imp := math.Max(grid, 0)
	if gch > 0 {
		imp += s.GridChargeAuxKW
	}
	exp := math.Max(-grid, 0)
	t.ImportKWh += imp
	t.ExportKWh += exp
	t.DischargeKWh += dis
	t.GridChargeKWh += gch
	t.OverCapKWh += math.Max(imp-s.GridCapKW, 0)
	energy := imp * h.BuyEurKWh
	wear := dis * s.WearEurKWh
	credit := exp * s.ExportEurKWh
	t.EnergyEur += energy
	t.WearEur += wear
	t.ExportEur += credit
	return energy + wear - credit
}

// stepBasic is one hour of the logger's self-consumption: PV surplus into the
// battery, discharge on any deficit if allowed, then forced grid charging of
// up to gridCharge kWh. Returns the new SoC, grid (+ import, − export), the
// discharge and the grid charge.
func (s Site) stepBasic(h Hour, soc float64, allowDischarge bool, gridCharge float64) (float64, float64, float64, float64) {
	net := h.net()
	var dis, gch, ch float64
	if net < 0 {
		ch = math.Max(0, math.Min(math.Min(-net, s.MaxChargeKW), (s.SocMaxKWh-soc)/s.EtaCharge))
		soc += ch * s.EtaCharge
		net += ch
	} else if allowDischarge {
		dis = math.Max(0, math.Min(math.Min(net, s.MaxDischargeKW), (soc-s.SocMinKWh)*s.EtaDischarge))
		soc -= dis / s.EtaDischarge
		net -= dis
	}
	if gridCharge > 0 {
		gch = math.Max(0, math.Min(math.Min(gridCharge, (s.SocMaxKWh-soc)/s.EtaCharge), s.MaxChargeKW-ch))
		soc += gch * s.EtaCharge
		net += gch
	}
	return soc, net, dis, gch
}

// SimulateSelf runs plain self-consumption: no grid charging, discharge on
// any deficit.
func (s Site) SimulateSelf(hours []Hour, startSoc float64) (Totals, []Step) {
	return s.SimulatePolicy(hours, startSoc, Policy{})
}

// Policy is a recommendation in the form an operator can set on the logger:
// charge from the grid in [ChargeFrom, ChargeUntil) at ChargePowerKW until
// TargetSocKWh, and do not discharge in the Hold hours except to keep the
// import under the grid cap. Every other hour is self-consumption.
type Policy struct {
	ChargeFrom    time.Time   `json:"charge_from,omitzero"`
	ChargeUntil   time.Time   `json:"charge_until,omitzero"`
	TargetSocKWh  float64     `json:"target_soc_kwh,omitempty"`
	ChargePowerKW float64     `json:"charge_power_kw,omitempty"`
	Hold          []time.Time `json:"hold,omitempty"` // hour starts
}

func (p Policy) holds(t time.Time) bool {
	for _, h := range p.Hold {
		if h.Equal(t) {
			return true
		}
	}
	return false
}

func (p Policy) charging(t time.Time) bool {
	return p.TargetSocKWh > 0 && p.ChargePowerKW > 0 && !t.Before(p.ChargeFrom) && t.Before(p.ChargeUntil)
}

// SimulatePolicy runs a policy hour by hour on the given loads and PV.
func (s Site) SimulatePolicy(hours []Hour, startSoc float64, p Policy) (Totals, []Step) {
	t := Totals{StartSocKWh: startSoc}
	steps := make([]Step, 0, len(hours))
	soc := startSoc
	for _, h := range hours {
		start := soc
		var want float64
		if p.charging(h.Start) {
			want = math.Max(0, math.Min(p.ChargePowerKW, (p.TargetSocKWh-soc)/s.EtaCharge))
		}
		hold := p.holds(h.Start)
		var grid, dis, gch float64
		soc, grid, dis, gch = s.stepBasic(h, soc, !(want > 0) && !hold, want)
		if hold && want == 0 && grid > s.GridCapKW {
			// Held, but the battery still keeps the import under the cap.
			extra := math.Max(0, math.Min(math.Min(grid-s.GridCapKW, s.MaxDischargeKW), (soc-s.SocMinKWh)*s.EtaDischarge))
			soc -= extra / s.EtaDischarge
			grid -= extra
			dis += extra
		}
		cost := s.account(&t, h, grid, dis, gch)
		ch := 0.0
		if soc > start {
			ch = (soc - start) / s.EtaCharge
		}
		steps = append(steps, Step{Start: h.Start, SocStartKWh: start, BatteryKWh: dis - ch, GridKWh: grid, GridChargeKWh: gch, CostEur: cost})
	}
	t.EndSocKWh = soc
	return t, steps
}
