package recommend

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"sync"
	"time"

	"gok-pi/electricity/planner"
	"gok-pi/electricity/pvforecast"
	"gok-pi/electricity/redata"
	"gok-pi/remote/server/sessiondb"
)

var (
	// ErrNotConfigured: no enabled recommendation for the agent and battery.
	ErrNotConfigured = errors.New("recommendation not configured for this battery")
	// ErrPricesNotPublished: the day's spot prices are not out yet (~13:00 CET
	// the day before).
	ErrPricesNotPublished = errors.New("spot prices not published yet")
	// ErrDayNotOver: a day is evaluated only once it has ended.
	ErrDayNotOver = errors.New("day has not ended yet")
	// ErrNoTelemetry: too little history to evaluate the day.
	ErrNoTelemetry = errors.New("not enough telemetry for the day")
	// ErrBadDate: a date that is not YYYY-MM-DD.
	ErrBadDate = errors.New("date must be YYYY-MM-DD")
)

const (
	// retryEvery spaces scheduled attempts for the same day.
	retryEvery = 15 * time.Minute
	// evaluateBackfillDays is how far back a missing evaluation is filled in.
	evaluateBackfillDays = 7
	// minCoverage is the share of a day's minutes the evaluation needs.
	minCoverage = 0.5
	// socTolerance is how far from the wanted moment a SoC reading may be.
	socTolerance = 15 * time.Minute
)

// SpotSource gives the day-ahead spot price per hour (redata.Client).
type SpotSource interface {
	FetchSpotPrices(ctx context.Context, date time.Time) ([]redata.HourlyPrice, error)
}

// PVSource gives plane-of-array irradiance per UTC hour (pvforecast.Client).
type PVSource interface {
	GTI(ctx context.Context, plane pvforecast.Plane, from, to time.Time) (map[time.Time]float64, error)
}

// HistorySource gives minute telemetry buckets (sessiondb.Store).
type HistorySource interface {
	QueryTelemetryHistory(q sessiondb.HistoryQuery) ([]sessiondb.TelemetryPoint, error)
}

// Service computes, stores and schedules recommendations and evaluations.
type Service struct {
	log     *slog.Logger
	store   *sessiondb.Store
	history HistorySource
	spot    SpotSource
	pv      PVSource
	now     func() time.Time

	sites map[siteKey]*site
	order []siteKey

	mu       sync.Mutex // one computation at a time
	attempts map[string]time.Time
}

type siteKey struct{ agent, battery string }

// New validates the enabled configs. Disabled ones are ignored; an invalid
// enabled one is an error, so a typo does not silently switch it off.
func New(log *slog.Logger, configs []Config, store *sessiondb.Store, spot SpotSource, pv PVSource) (*Service, error) {
	s := &Service{
		log:      log.With(slog.String("component", "recommendation")),
		store:    store,
		history:  store,
		spot:     spot,
		pv:       pv,
		now:      time.Now,
		sites:    make(map[siteKey]*site),
		attempts: make(map[string]time.Time),
	}
	var errs []error
	for _, c := range configs {
		if !c.Enabled {
			continue
		}
		st, err := build(c)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		k := siteKey{c.AgentID, c.Battery}
		if _, dup := s.sites[k]; dup {
			errs = append(errs, fmt.Errorf("recommendation %s/%s configured twice", c.AgentID, c.Battery))
			continue
		}
		s.sites[k] = st
		s.order = append(s.order, k)
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	if store == nil && len(s.sites) > 0 {
		return nil, errors.New("recommendations need the session database")
	}
	return s, nil
}

// SiteInfo describes a configured site for the UI.
type SiteInfo struct {
	AgentID  string `json:"agent_id"`
	Battery  string `json:"battery"`
	Timezone string `json:"timezone"`
	Tomorrow string `json:"tomorrow"` // the default date of GET /api/recommendation
}

// Sites lists the enabled sites.
func (s *Service) Sites() []SiteInfo {
	if s == nil {
		return nil
	}
	out := make([]SiteInfo, 0, len(s.order))
	for _, k := range s.order {
		st := s.sites[k]
		out = append(out, SiteInfo{AgentID: k.agent, Battery: k.battery, Timezone: st.loc.String(), Tomorrow: s.Tomorrow(st)})
	}
	return out
}

func (s *Service) site(agent, battery string) (*site, error) {
	if s == nil {
		return nil, ErrNotConfigured
	}
	st, ok := s.sites[siteKey{agent, battery}]
	if !ok {
		return nil, ErrNotConfigured
	}
	return st, nil
}

// Tomorrow is the site's next local date.
func (s *Service) Tomorrow(st *site) string {
	return s.now().In(st.loc).AddDate(0, 0, 1).Format("2006-01-02")
}

// ResolveDate parses date (YYYY-MM-DD) or defaults to the site's tomorrow.
func (s *Service) ResolveDate(agent, battery, date string) (string, error) {
	st, err := s.site(agent, battery)
	if err != nil {
		return "", err
	}
	if date == "" {
		return s.Tomorrow(st), nil
	}
	if _, err := time.ParseInLocation("2006-01-02", date, st.loc); err != nil {
		return "", fmt.Errorf("%w: %q", ErrBadDate, date)
	}
	return date, nil
}

// dayBounds is the local day [start, end) and its UTC hour starts.
func (st *site) dayBounds(date string) (time.Time, time.Time, []time.Time, error) {
	d, err := time.ParseInLocation("2006-01-02", date, st.loc)
	if err != nil {
		return time.Time{}, time.Time{}, nil, fmt.Errorf("%w: %q", ErrBadDate, date)
	}
	start := d
	end := time.Date(d.Year(), d.Month(), d.Day()+1, 0, 0, 0, 0, st.loc)
	var hours []time.Time
	for t := start.UTC(); t.Before(end); t = t.Add(time.Hour) {
		hours = append(hours, t)
	}
	return start, end, hours, nil
}

// Get returns the stored recommendation for the day, or nil.
func (s *Service) Get(agent, battery, date string) (*sessiondb.SiteRecommendation, error) {
	if _, err := s.site(agent, battery); err != nil {
		return nil, err
	}
	return s.store.GetRecommendation(agent, battery, date)
}

// Evaluations lists stored evaluations, newest first.
func (s *Service) Evaluations(agent, battery, from, to string) ([]sessiondb.SiteEvaluation, error) {
	if _, err := s.site(agent, battery); err != nil {
		return nil, err
	}
	return s.store.ListEvaluations(agent, battery, from, to)
}

// HourRow is one hour of a recommendation as shown to the operator.
type HourRow struct {
	Start           time.Time `json:"start"`
	Local           string    `json:"local"` // local hour, "15"
	Period          int       `json:"period"`
	SpotEurMWh      float64   `json:"spot_eur_mwh"`
	BuyEurKWh       float64   `json:"buy_eur_kwh"`
	LoadKW          float64   `json:"load_kw"` // what the plan used
	LoadMeanKW      float64   `json:"load_mean_kw"`
	LoadQuantileKW  float64   `json:"load_quantile_kw"`
	PVKW            float64   `json:"pv_kw"`
	SocStartPct     float64   `json:"soc_start_pct"`
	BatteryKWh      float64   `json:"battery_kwh"`
	GridKWh         float64   `json:"grid_kwh"`
	GridChargeKWh   float64   `json:"grid_charge_kwh"`
	ThresholdEurKWh float64   `json:"threshold_eur_kwh"`
	Hold            bool      `json:"hold"`
	Charge          bool      `json:"charge"`
}

// Inputs summarises what a recommendation was computed from.
type Inputs struct {
	CapacityKWh    float64   `json:"capacity_kwh"`
	StartSocKWh    float64   `json:"start_soc_kwh"`
	StartSocPct    float64   `json:"start_soc_pct"`
	StartSocSource string    `json:"start_soc_source"` // measured | projected | assumed
	StartSocAt     time.Time `json:"start_soc_at,omitzero"`

	LoadPlanWith      string  `json:"load_plan_with"` // mean | quantile
	LoadQuantile      float64 `json:"load_quantile"`
	LoadHistoryDays   int     `json:"load_history_days"`
	LoadMeanKWh       float64 `json:"load_mean_kwh"`
	LoadQuantileKWh   float64 `json:"load_quantile_kwh"`
	HoursWithoutLoad  int     `json:"hours_without_load_history"`
	PVKWh             float64 `json:"pv_kwh"`
	PVSource          string  `json:"pv_source"` // open-meteo | none
	SpotAvgEurMWh     float64 `json:"spot_avg_eur_mwh"`
	BuyAvgEurKWh      float64 `json:"buy_avg_eur_kwh"`
	LookaheadHours    int     `json:"lookahead_hours"`
	LookaheadPrices   string  `json:"lookahead_prices"` // published | repeated
	NightWindow       string  `json:"night_window"`     // local, "00–07"
	MaxGridChargeKW   float64 `json:"max_grid_charge_kw"`
	WearEurKWh        float64 `json:"wear_eur_kwh"`
	GridChargeAuxKW   float64 `json:"grid_charge_aux_kw"`
	ExportEurKWh      float64 `json:"export_eur_kwh"`
	ImportCapKW       float64 `json:"import_cap_kw"`
	MaxDischargeKW    float64 `json:"max_discharge_kw"`
	EfficiencyRoundTr float64 `json:"round_trip_efficiency"`
}

// Recommendation is the stored JSON of one day's advice.
type Recommendation struct {
	AgentID    string    `json:"agent_id"`
	Battery    string    `json:"battery"`
	Date       string    `json:"date"`
	Timezone   string    `json:"timezone"`
	ComputedAt time.Time `json:"computed_at"`
	Summary    []string  `json:"summary"`
	Inputs     Inputs    `json:"inputs"`

	NightCharge    planner.NightCharge  `json:"night_charge"`
	Hold           []planner.HoldWindow `json:"hold"`
	Policy         planner.Policy       `json:"policy"`
	RefPriceEurKWh float64              `json:"ref_price_eur_kwh"`
	Self           planner.Scenario     `json:"self"`
	Recommended    planner.Scenario     `json:"recommended"`
	Plan           planner.Scenario     `json:"plan"`
	Hours          []HourRow            `json:"hours"`
}

// Compute builds the recommendation for a local date and stores it.
func (s *Service) Compute(ctx context.Context, agent, battery, date string) (*sessiondb.SiteRecommendation, error) {
	st, err := s.site(agent, battery)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.now().UTC()
	dayStart, dayEnd, dayHours, err := st.dayBounds(date)
	if err != nil {
		return nil, err
	}
	horizon := append([]time.Time(nil), dayHours...)
	for i := 0; i < st.lookahead; i++ {
		horizon = append(horizon, dayEnd.UTC().Add(time.Duration(i)*time.Hour))
	}

	// Prices: the day must be published; look-ahead hours use the next day if
	// it is out, otherwise repeat the day's same local hour.
	spot, err := s.fetchSpot(ctx, st, dayStart)
	if err != nil {
		return nil, err
	}
	for _, h := range dayHours {
		if _, ok := spot[h]; !ok {
			return nil, fmt.Errorf("%w: no spot price for %s", ErrPricesNotPublished, h.In(st.loc).Format("2006-01-02 15:04"))
		}
	}
	lookaheadPrices := "repeated"
	if st.lookahead > 0 && now.After(dayStart.Add(13*time.Hour+30*time.Minute)) {
		if next, err := s.fetchSpot(ctx, st, dayEnd); err == nil {
			for k, v := range next {
				spot[k] = v
			}
			lookaheadPrices = "published"
		}
	}
	byLocalHour := make(map[int]float64)
	for _, h := range dayHours {
		byLocalHour[h.In(st.loc).Hour()] = spot[h]
	}
	spotAt := func(h time.Time) float64 {
		if v, ok := spot[h]; ok {
			return v
		}
		if v, ok := byLocalHour[h.In(st.loc).Hour()]; ok {
			return v
		}
		return spot[dayHours[len(dayHours)-1]]
	}

	// History: load forecast and the current (or the day's starting) SoC.
	histUntil := dayStart.Add(socTolerance)
	if now.Before(histUntil) {
		histUntil = now
	}
	points, err := s.history.QueryTelemetryHistory(sessiondb.HistoryQuery{
		AgentID: agent, BatteryName: battery,
		Since: dayStart.AddDate(0, 0, -st.lookbackDays), Until: histUntil,
	})
	if err != nil {
		return nil, fmt.Errorf("read history: %w", err)
	}
	hist := aggregateHours(points)

	// Bridge from now to the start of the day when the day is ahead.
	var bridge []time.Time
	if now.Before(dayStart) {
		for t := now.Truncate(time.Hour); t.Before(dayStart); t = t.Add(time.Hour) {
			bridge = append(bridge, t)
		}
	}
	targets := append(append([]time.Time(nil), bridge...), horizon...)
	load := st.forecastLoad(hist, targets)

	// PV forecast for the bridge and the horizon.
	gti := map[time.Time]float64{}
	pvSource := "none"
	if st.hasPV {
		from := targets[0]
		to := targets[len(targets)-1]
		gti, err = s.pv.GTI(ctx, st.plane, from, to)
		if err != nil {
			return nil, fmt.Errorf("pv forecast: %w", err)
		}
		pvSource = "open-meteo"
	}

	planLoad := func(i int) float64 {
		if st.planWithQuantile {
			return load.quantile[i]
		}
		return load.mean[i]
	}

	// Starting SoC.
	in := Inputs{CapacityKWh: st.capacity}
	if len(bridge) == 0 {
		pct, at, ok := socAt(points, dayStart, socTolerance)
		if ok {
			in.StartSocKWh, in.StartSocSource, in.StartSocAt = pct*st.capacity/100, "measured", at
		}
	} else {
		pct, at, ok := socAt(points, now, 30*time.Minute)
		if ok {
			in.StartSocSource, in.StartSocAt = "projected", at
			bridgeHours := make([]planner.Hour, len(bridge))
			for i, t := range bridge {
				frac := 1.0
				if i == 0 {
					frac = 1 - float64(now.Sub(t))/float64(time.Hour)
				}
				bridgeHours[i] = planner.Hour{Start: t, LoadKW: load.mean[i] * frac, PVKW: st.pvKW(t, gti[t]) * frac}
			}
			tot, _ := st.model.SimulateSelf(bridgeHours, pct*st.capacity/100)
			in.StartSocKWh = tot.EndSocKWh
		}
	}
	if in.StartSocSource == "" {
		in.StartSocKWh, in.StartSocSource = (st.model.SocMinKWh+st.model.SocMaxKWh)/2, "assumed"
	}
	in.StartSocPct = in.StartSocKWh / st.capacity * 100

	hours := make([]planner.Hour, len(horizon))
	periods := make([]int, len(horizon))
	off := len(bridge)
	for i, t := range horizon {
		local := t.In(st.loc)
		periods[i] = st.calendar.Period(local)
		hours[i] = planner.Hour{
			Start:      t,
			BuyEurKWh:  st.price.Buy(spotAt(t), periods[i]),
			LoadKW:     planLoad(off + i),
			PVKW:       st.pvKW(t, gti[t]),
			GridCharge: st.model.MaxGridChargeKW > 0 && st.inNight(local),
		}
	}

	adv, err := planner.Recommend(planner.Request{
		Site: st.model, Location: st.loc, Hours: hours, DayHours: len(dayHours),
		StartSocKWh: in.StartSocKWh, CapacityKWh: st.capacity,
	})
	if err != nil {
		return nil, err
	}

	in.LoadPlanWith = "mean"
	if st.planWithQuantile {
		in.LoadPlanWith = "quantile"
	}
	in.LoadQuantile = st.quantile
	in.LoadHistoryDays = load.days
	var spotSum float64
	for i := range dayHours {
		in.LoadMeanKWh += load.mean[off+i]
		in.LoadQuantileKWh += load.quantile[off+i]
		if load.samples[off+i] == 0 {
			in.HoursWithoutLoad++
		}
		spotSum += spot[dayHours[i]]
	}
	in.PVKWh = adv.PVKWh
	in.PVSource = pvSource
	in.SpotAvgEurMWh = spotSum / float64(len(dayHours))
	in.BuyAvgEurKWh = adv.RefPriceEurKWh
	in.LookaheadHours = st.lookahead
	in.LookaheadPrices = lookaheadPrices
	in.NightWindow = fmt.Sprintf("%02d–%02d", st.nightStart, st.nightEnd)
	in.MaxGridChargeKW = st.model.MaxGridChargeKW
	in.WearEurKWh = st.model.WearEurKWh
	in.GridChargeAuxKW = st.model.GridChargeAuxKW
	in.ExportEurKWh = st.model.ExportEurKWh
	in.ImportCapKW = st.model.GridCapKW
	in.MaxDischargeKW = st.model.MaxDischargeKW
	in.EfficiencyRoundTr = st.model.EtaCharge * st.model.EtaDischarge

	rows := make([]HourRow, len(adv.Hours))
	for i, h := range adv.Hours {
		rows[i] = HourRow{
			Start:           h.Start,
			Local:           h.Start.In(st.loc).Format("15"),
			Period:          periods[i],
			SpotEurMWh:      spotAt(h.Start),
			BuyEurKWh:       h.BuyEurKWh,
			LoadKW:          h.LoadKW,
			LoadMeanKW:      load.mean[off+i],
			LoadQuantileKW:  load.quantile[off+i],
			PVKW:            h.PVKW,
			SocStartPct:     h.SocStartKWh / st.capacity * 100,
			BatteryKWh:      h.BatteryKWh,
			GridKWh:         h.GridKWh,
			GridChargeKWh:   h.GridChargeKWh,
			ThresholdEurKWh: h.ThresholdEurKWh,
			Hold:            h.Hold,
			Charge:          h.Charge,
		}
	}

	rec := Recommendation{
		AgentID: agent, Battery: battery, Date: date, Timezone: st.loc.String(),
		ComputedAt: now, Summary: adv.Summary, Inputs: in,
		NightCharge: adv.NightCharge, Hold: adv.Hold, Policy: adv.Policy,
		RefPriceEurKWh: adv.RefPriceEurKWh,
		Self:           adv.Self, Recommended: adv.Recommended, Plan: adv.Plan,
		Hours: rows,
	}
	payload, err := json.Marshal(rec)
	if err != nil {
		return nil, fmt.Errorf("encode recommendation: %w", err)
	}
	holdHours := 0
	for _, r := range rows {
		if r.Hold {
			holdHours++
		}
	}
	row := sessiondb.SiteRecommendation{
		AgentID: agent, BatteryName: battery, Date: date,
		ComputedAt:     now.Format(time.RFC3339),
		Summary:        strings.Join(adv.Summary, "\n"),
		NightChargeKWh: adv.NightCharge.GridKWh,
		TargetSocPct:   adv.NightCharge.TargetSocPct,
		HoldHours:      holdHours,
		ExpectedEur:    adv.Recommended.AdjustedEur,
		SelfEur:        adv.Self.AdjustedEur,
		Payload:        payload,
	}
	if err := s.store.UpsertRecommendation(row); err != nil {
		return nil, err
	}
	s.log.Info("recommendation computed",
		slog.String("agent_id", agent), slog.String("battery", battery), slog.String("date", date),
		slog.String("summary", strings.Join(adv.Summary, "; ")))
	return &row, nil
}

func (s *Service) fetchSpot(ctx context.Context, st *site, day time.Time) (map[time.Time]float64, error) {
	prices, err := s.spot.FetchSpotPrices(ctx, day.In(st.loc))
	if errors.Is(err, redata.ErrNoData) {
		return nil, fmt.Errorf("%w for %s", ErrPricesNotPublished, day.In(st.loc).Format("2006-01-02"))
	}
	if err != nil {
		return nil, fmt.Errorf("spot prices: %w", err)
	}
	out := make(map[time.Time]float64, len(prices))
	for _, p := range prices {
		out[p.DateTime.UTC()] = p.Price
	}
	return out, nil
}

// EvalHour is one hour of an evaluated day.
type EvalHour struct {
	Start     time.Time `json:"start"`
	Local     string    `json:"local"`
	BuyEurKWh float64   `json:"buy_eur_kwh"`
	LoadKW    float64   `json:"load_kw"`
	PVKW      float64   `json:"pv_kw"`
	ImportKWh float64   `json:"import_kwh"`
	Minutes   int       `json:"minutes"`
}

// EvaluationRecord is the stored JSON of one day's evaluation.
type EvaluationRecord struct {
	AgentID    string    `json:"agent_id"`
	Battery    string    `json:"battery"`
	Date       string    `json:"date"`
	ComputedAt time.Time `json:"computed_at"`
	Coverage   float64   `json:"coverage"`
	PricesFrom string    `json:"prices_from"` // recommendation | ree

	StartSocPct float64 `json:"start_soc_pct"`
	EndSocPct   float64 `json:"end_soc_pct"`

	// Actual is the metered day: import × price, wear on the measured
	// discharge, SoC change valued like the simulations.
	Actual planner.Scenario `json:"actual"`
	planner.Evaluation

	RecommendationSummary []string   `json:"recommendation_summary,omitempty"`
	Hours                 []EvalHour `json:"hours"`
}

// Evaluate computes the fact-vs-recommendation record of a past local date
// and stores it.
func (s *Service) Evaluate(ctx context.Context, agent, battery, date string) (*sessiondb.SiteEvaluation, error) {
	st, err := s.site(agent, battery)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.now().UTC()
	dayStart, dayEnd, dayHours, err := st.dayBounds(date)
	if err != nil {
		return nil, err
	}
	if now.Before(dayEnd.Add(5 * time.Minute)) {
		return nil, ErrDayNotOver
	}

	stored, err := s.store.GetRecommendation(agent, battery, date)
	if err != nil {
		return nil, err
	}
	var rec *Recommendation
	if stored != nil {
		var r Recommendation
		if err := json.Unmarshal(stored.Payload, &r); err != nil {
			s.log.Warn("stored recommendation unreadable; evaluating without it", slog.String("date", date), slog.Any("error", err))
		} else {
			rec = &r
		}
	}

	points, err := s.history.QueryTelemetryHistory(sessiondb.HistoryQuery{
		AgentID: agent, BatteryName: battery,
		Since: dayStart.Add(-socTolerance), Until: dayEnd.Add(socTolerance),
	})
	if err != nil {
		return nil, fmt.Errorf("read history: %w", err)
	}
	hist := aggregateHours(points)

	// Telemetry first: a day without it is retried, and must not cost a
	// price request every time.
	var minutes int
	for _, t := range dayHours {
		if a, ok := hist[t]; ok {
			minutes += a.minutes
		}
	}
	coverage := float64(minutes) / float64(len(dayHours)*60)
	if coverage < minCoverage {
		return nil, fmt.Errorf("%w: %.0f %% of the day's minutes", ErrNoTelemetry, coverage*100)
	}

	buy := make(map[time.Time]float64, len(dayHours))
	pricesFrom := "ree"
	if rec != nil && len(rec.Hours) == len(dayHours) {
		for _, h := range rec.Hours {
			buy[h.Start.UTC()] = h.BuyEurKWh
		}
		pricesFrom = "recommendation"
	} else {
		spot, err := s.fetchSpot(ctx, st, dayStart)
		if err != nil {
			return nil, err
		}
		for _, h := range dayHours {
			v, ok := spot[h]
			if !ok {
				return nil, fmt.Errorf("%w: no spot price for %s", ErrPricesNotPublished, h.Format(time.RFC3339))
			}
			buy[h] = st.price.Buy(v, st.calendar.Period(h.In(st.loc)))
		}
	}

	hours := make([]planner.Hour, len(dayHours))
	rows := make([]EvalHour, len(dayHours))
	actual := planner.Totals{}
	for i, t := range dayHours {
		h := planner.Hour{Start: t, BuyEurKWh: buy[t], GridCharge: st.model.MaxGridChargeKW > 0 && st.inNight(t.In(st.loc))}
		row := EvalHour{Start: t, Local: t.In(st.loc).Format("15"), BuyEurKWh: buy[t]}
		if a, ok := hist[t]; ok {
			h.LoadKW, h.PVKW = a.loadKW(), a.pvKW()
			imp, exp, dis := a.importWh*a.scale(), a.exportWh*a.scale(), a.dischargeWh*a.scale()
			actual.ImportKWh += imp
			actual.ExportKWh += exp
			actual.DischargeKWh += dis
			actual.OverCapKWh += math.Max(0, imp-st.model.GridCapKW)
			actual.EnergyEur += imp * buy[t]
			actual.WearEur += dis * st.model.WearEurKWh
			actual.ExportEur += exp * st.model.ExportEurKWh
			row.LoadKW, row.PVKW, row.ImportKWh, row.Minutes = h.LoadKW, h.PVKW, imp, a.minutes
		}
		hours[i] = h
		rows[i] = row
	}

	startPct, _, ok := socAt(points, dayStart, socTolerance)
	if !ok {
		startPct, _, _ = socAt(points, dayStart, 24*time.Hour)
	}
	endPct, _, ok := socAt(points, dayEnd, socTolerance)
	if !ok {
		endPct, _, _ = socAt(points, dayEnd, 24*time.Hour)
	}
	actual.StartSocKWh = startPct * st.capacity / 100
	actual.EndSocKWh = endPct * st.capacity / 100

	var policy *planner.Policy
	if rec != nil {
		p := rec.Policy
		policy = &p
	}
	ev, err := planner.Evaluate(planner.EvalRequest{Site: st.model, Hours: hours, StartSocKWh: actual.StartSocKWh, Policy: policy})
	if err != nil {
		return nil, err
	}
	actualSc := planner.Scenario{Totals: actual, TotalEur: actual.TotalEur(), AdjustedEur: actual.AdjustedEur(st.model.EtaDischarge, ev.RefPriceEurKWh)}

	record := EvaluationRecord{
		AgentID: agent, Battery: battery, Date: date, ComputedAt: now,
		Coverage: coverage, PricesFrom: pricesFrom,
		StartSocPct: startPct, EndSocPct: endPct,
		Actual: actualSc, Evaluation: ev, Hours: rows,
	}
	if rec != nil {
		record.RecommendationSummary = rec.Summary
	}
	payload, err := json.Marshal(record)
	if err != nil {
		return nil, fmt.Errorf("encode evaluation: %w", err)
	}
	row := sessiondb.SiteEvaluation{
		AgentID: agent, BatteryName: battery, Date: date,
		ComputedAt: now.Format(time.RFC3339),
		ActualEur:  actualSc.AdjustedEur,
		SelfEur:    ev.Self.AdjustedEur,
		OptimalEur: ev.Optimal.AdjustedEur,
		Coverage:   coverage,
		Payload:    payload,
	}
	if ev.Recommended != nil {
		row.RecommendedEur = sql.NullFloat64{Float64: ev.Recommended.AdjustedEur, Valid: true}
	}
	if err := s.store.UpsertEvaluation(row); err != nil {
		return nil, err
	}
	s.log.Info("recommendation evaluated",
		slog.String("agent_id", agent), slog.String("battery", battery), slog.String("date", date),
		slog.Float64("actual_eur", row.ActualEur), slog.Float64("self_eur", row.SelfEur), slog.Float64("optimal_eur", row.OptimalEur))
	return &row, nil
}

// Run computes tomorrow's recommendation from each site's compute hour, and
// evaluates finished days from its evaluate hour, checking every minute.
func (s *Service) Run(ctx context.Context) {
	if s == nil || len(s.sites) == 0 {
		return
	}
	s.log.Info("recommendation scheduler started", slog.Int("sites", len(s.sites)))
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		s.Tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Tick does whatever scheduled work is due now.
func (s *Service) Tick(ctx context.Context) {
	now := s.now()
	for _, k := range s.order {
		st := s.sites[k]
		local := now.In(st.loc)

		if local.Hour() >= st.computeHour {
			date := local.AddDate(0, 0, 1).Format("2006-01-02")
			if s.due("rec", k, date, now) {
				existing, err := s.store.GetRecommendation(k.agent, k.battery, date)
				if err == nil && existing == nil {
					if _, err := s.Compute(ctx, k.agent, k.battery, date); err != nil {
						s.logAttempt("recommendation", k, date, err)
					}
				}
			}
		}

		if local.Hour() >= st.evaluateHour {
			for back := 1; back <= evaluateBackfillDays; back++ {
				date := local.AddDate(0, 0, -back).Format("2006-01-02")
				if !s.due("eval", k, date, now) {
					continue
				}
				done, err := s.store.HasEvaluation(k.agent, k.battery, date)
				if err != nil || done {
					continue
				}
				// Older days only if there was a recommendation to compare.
				if back > 1 {
					if r, err := s.store.GetRecommendation(k.agent, k.battery, date); err != nil || r == nil {
						continue
					}
				}
				if _, err := s.Evaluate(ctx, k.agent, k.battery, date); err != nil {
					s.logAttempt("evaluation", k, date, err)
				}
			}
		}
	}
}

// due reports whether a scheduled attempt may run, and records it.
func (s *Service) due(kind string, k siteKey, date string, now time.Time) bool {
	key := kind + "|" + k.agent + "|" + k.battery + "|" + date
	s.mu.Lock()
	defer s.mu.Unlock()
	if last, ok := s.attempts[key]; ok && now.Sub(last) < retryEvery {
		return false
	}
	s.attempts[key] = now
	// Forget attempts for days long past.
	for key, t := range s.attempts {
		if now.Sub(t) > 10*24*time.Hour {
			delete(s.attempts, key)
		}
	}
	return true
}

func (s *Service) logAttempt(what string, k siteKey, date string, err error) {
	l := s.log.With(slog.String("agent_id", k.agent), slog.String("battery", k.battery), slog.String("date", date), slog.Any("error", err))
	if errors.Is(err, ErrPricesNotPublished) || errors.Is(err, ErrNoTelemetry) {
		l.Info(what + " postponed")
		return
	}
	l.Warn(what + " failed")
}
