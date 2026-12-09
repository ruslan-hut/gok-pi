package server

import (
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"gok-pi/remote/server/sessiondb"
)

// Service API (P-188): read-only data of the sites for evsys-back, under
// /api/svc/v1/. It has its own token (ServiceToken), presented like the evsys
// webhook's ("Authorization: Token …"); the webhook token is not accepted. With
// no token configured the API does not exist (404). See doc/service-api.md.

const svcPrefix = "/api/svc/v1/"

// registerServiceAPI adds the service API routes to mux.
func (s *Server) registerServiceAPI(mux *http.ServeMux) {
	mux.HandleFunc("GET "+svcPrefix+"sites", s.requireServiceToken(s.handleSvcSites))
	mux.HandleFunc("GET "+svcPrefix+"sites/{agent}", s.requireServiceToken(s.handleSvcSite))
	mux.HandleFunc("GET "+svcPrefix+"sites/{agent}/now", s.requireServiceToken(s.handleSvcNow))
	mux.HandleFunc("GET "+svcPrefix+"sites/{agent}/series", s.requireServiceToken(s.handleSvcSeries))
	mux.HandleFunc("GET "+svcPrefix+"sites/{agent}/energy", s.requireServiceToken(s.handleSvcEnergy))
	mux.HandleFunc("GET "+svcPrefix+"sites/{agent}/sessions", s.requireServiceToken(s.handleSvcSessions))
	mux.HandleFunc("GET "+svcPrefix+"sites/{agent}/alarms", s.requireServiceToken(s.handleSvcAlarms))
}

func (s *Server) requireServiceToken(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token := strings.TrimSpace(s.cfg.ServiceToken)
		if token == "" {
			http.NotFound(w, r)
			return
		}
		if !validChargerToken(r.Header.Get("Authorization"), token) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		next(w, r)
	}
}

// --- sites ---

type svcBattery struct {
	Name        string   `json:"name"`
	Driver      string   `json:"driver"`
	Enabled     bool     `json:"enabled"`
	CapacityKWh *float64 `json:"capacity_kwh"` // from the recommendation's battery model; null when not configured
}

type svcChargerLink struct {
	Name           string   `json:"name"`
	Enabled        bool     `json:"enabled"`
	LocationID     string   `json:"location_id"`
	ChargePointIDs []string `json:"charge_point_ids"`
	Battery        string   `json:"battery"`
}

type svcSite struct {
	AgentID          string           `json:"agent_id"`
	Name             string           `json:"name"`
	Timezone         string           `json:"timezone"`
	Online           bool             `json:"online"`
	TelemetryStalled bool             `json:"telemetry_stalled"`
	LastSeen         *time.Time       `json:"last_seen"`
	Batteries        []svcBattery     `json:"batteries"`
	EVSysLocationIDs []string         `json:"evsys_location_ids"`
	ChargerLinks     []svcChargerLink `json:"charger_links"`
}

func (s *Server) handleSvcSites(w http.ResponseWriter, r *http.Request) {
	ids := make(map[string]bool)
	for _, id := range s.configs.agentIDs() {
		ids[id] = true
	}
	s.agentsMu.RLock()
	for id := range s.agents {
		ids[id] = true
	}
	s.agentsMu.RUnlock()

	sites := make([]svcSite, 0, len(ids))
	for id := range ids {
		sites = append(sites, s.svcSite(id))
	}
	slices.SortFunc(sites, func(a, b svcSite) int { return strings.Compare(a.AgentID, b.AgentID) })
	writeJSON(w, s.log, struct {
		Sites []svcSite `json:"sites"`
	}{Sites: sites})
}

func (s *Server) handleSvcSite(w http.ResponseWriter, r *http.Request) {
	agentID, ok := s.svcAgent(w, r)
	if !ok {
		return
	}
	writeJSON(w, s.log, s.svcSite(agentID))
}

func (s *Server) svcSite(agentID string) svcSite {
	_, tz := s.agentLocation(agentID)
	site := svcSite{
		AgentID:          agentID,
		Timezone:         tz,
		Batteries:        []svcBattery{},
		EVSysLocationIDs: []string{},
		ChargerLinks:     []svcChargerLink{},
	}

	capacity := make(map[string]float64)
	for _, rc := range s.cfg.Recommendations {
		if rc.AgentID == agentID && rc.BatteryModel.CapacityKWh > 0 {
			capacity[rc.Battery] = rc.BatteryModel.CapacityKWh
		}
	}

	if cfg, ok := s.configs.Get(agentID); ok {
		site.Name = cfg.DeviceName
		for _, b := range cfg.Batteries {
			driver := b.Driver
			if driver == "" {
				driver = "sonnen"
			}
			sb := svcBattery{Name: b.Name, Driver: driver, Enabled: b.Enabled}
			if c, ok := capacity[b.Name]; ok {
				sb.CapacityKWh = &c
			}
			site.Batteries = append(site.Batteries, sb)
		}
	}

	s.agentsMu.RLock()
	agent, online := s.agents[agentID]
	s.agentsMu.RUnlock()
	if online {
		agent.mu.RLock()
		site.Online = true
		site.TelemetryStalled = agent.telemetryStalled
		if !agent.lastSeen.IsZero() {
			seen := agent.lastSeen
			site.LastSeen = &seen
		}
		agent.mu.RUnlock()
	}

	for _, l := range s.chargerLinks.List() {
		if l.AgentId != agentID {
			continue
		}
		cps := l.ChargePointIds
		if cps == nil {
			cps = []string{}
		}
		site.ChargerLinks = append(site.ChargerLinks, svcChargerLink{
			Name: l.Name, Enabled: l.Enabled, LocationID: l.LocationId,
			ChargePointIDs: cps, Battery: l.BatteryName,
		})
		if l.LocationId != "" && !slices.Contains(site.EVSysLocationIDs, l.LocationId) {
			site.EVSysLocationIDs = append(site.EVSysLocationIDs, l.LocationId)
		}
	}
	slices.Sort(site.EVSysLocationIDs)
	return site
}

// svcAgent reads {agent} and answers 404 for an agent the server does not know.
func (s *Server) svcAgent(w http.ResponseWriter, r *http.Request) (string, bool) {
	agentID := r.PathValue("agent")
	if _, ok := s.configs.Get(agentID); ok {
		return agentID, true
	}
	s.agentsMu.RLock()
	_, ok := s.agents[agentID]
	s.agentsMu.RUnlock()
	if ok || len(s.sitePower.Batteries(agentID)) > 0 {
		return agentID, true
	}
	http.Error(w, "site not found", http.StatusNotFound)
	return "", false
}

// siteBatteries is the agent's enabled batteries and any that sent a frame.
func (s *Server) siteBatteries(agentID string) []string {
	var out []string
	if cfg, ok := s.configs.Get(agentID); ok {
		for _, b := range cfg.Batteries {
			if b.Enabled {
				out = append(out, b.Name)
			}
		}
	}
	for _, b := range s.sitePower.Batteries(agentID) {
		if !slices.Contains(out, b) {
			out = append(out, b)
		}
	}
	slices.Sort(out)
	return out
}

// --- now ---

type svcBatteryNow struct {
	Battery          string     `json:"battery"`
	Soc              *float64   `json:"soc"`
	DischargeableKWh *float64   `json:"dischargeable_kwh"`
	BatteryW         *float64   `json:"battery_w"`     // + discharge, − charge
	PvW              *float64   `json:"pv_w"`          //
	GridImportW      *float64   `json:"grid_import_w"` // + import, − export
	LoadW            *float64   `json:"load_w"`
	Mode             string     `json:"mode,omitempty"`
	Status           string     `json:"status,omitempty"`
	MeasuredAt       *time.Time `json:"measured_at"`
	Fresh            bool       `json:"fresh"`
}

type svcSiteNow struct {
	Soc         *float64 `json:"soc"` // mean of the batteries
	BatteryW    *float64 `json:"battery_w"`
	PvW         *float64 `json:"pv_w"`
	GridImportW *float64 `json:"grid_import_w"`
	LoadW       *float64 `json:"load_w"`
	Fresh       bool     `json:"fresh"` // every battery fresh
}

func (s *Server) handleSvcNow(w http.ResponseWriter, r *http.Request) {
	agentID, ok := s.svcAgent(w, r)
	if !ok {
		return
	}
	now := time.Now()
	loc, tz := s.agentLocation(agentID)
	site := s.svcSite(agentID)

	batteries := make([]svcBatteryNow, 0)
	total := svcSiteNow{Fresh: true}
	var socSum float64
	var socN, counted int
	for _, name := range s.siteBatteries(agentID) {
		sp, ok := s.sitePowerResponse(agentID, name, now)
		if !ok {
			continue
		}
		b := svcBatteryNow{
			Battery: name, Soc: sp.Soc, BatteryW: sp.BatteryW, PvW: sp.PvW,
			GridImportW: sp.GridImportW, LoadW: sp.LoadW, Status: sp.Status, Fresh: sp.Fresh,
		}
		if sp.DischargeableWh != nil {
			b.DischargeableKWh = floatPtr(kwh(*sp.DischargeableWh))
		}
		if sp.MeasuredAt != nil {
			at := sp.MeasuredAt.In(loc)
			b.MeasuredAt = &at
		}
		if view, ok := s.sitePower.View(agentID, name, now); ok && view.hasLatest {
			b.Mode = normalizeOperatingMode(view.latest.OperatingMode)
		}
		batteries = append(batteries, b)
		if b.Status == batteryStatusDisabled {
			continue // shown, but not part of the site
		}
		counted++

		total.Fresh = total.Fresh && b.Fresh
		total.BatteryW = addPtr(total.BatteryW, b.BatteryW)
		total.PvW = addPtr(total.PvW, b.PvW)
		total.GridImportW = addPtr(total.GridImportW, b.GridImportW)
		total.LoadW = addPtr(total.LoadW, b.LoadW)
		if b.Soc != nil {
			socSum += *b.Soc
			socN++
		}
	}
	if socN > 0 {
		total.Soc = floatPtr(roundTo(socSum/float64(socN), 1))
	}
	if counted == 0 {
		total.Fresh = false
	}

	alarms, err := s.openAlarms(agentID, loc)
	if err != nil {
		s.log.Error("service api: open alarms", slog.Any("error", err))
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	writeJSON(w, s.log, struct {
		AgentID          string          `json:"agent_id"`
		Timezone         string          `json:"timezone"`
		Online           bool            `json:"online"`
		TelemetryStalled bool            `json:"telemetry_stalled"`
		ServerTime       time.Time       `json:"server_time"`
		Site             svcSiteNow      `json:"site"`
		Batteries        []svcBatteryNow `json:"batteries"`
		Alarms           []svcAlarm      `json:"alarms"`
	}{
		AgentID: agentID, Timezone: tz, Online: site.Online, TelemetryStalled: site.TelemetryStalled,
		ServerTime: now.In(loc), Site: total, Batteries: batteries, Alarms: alarms,
	})
}

func addPtr(sum, v *float64) *float64 {
	if v == nil {
		return sum
	}
	if sum == nil {
		return floatPtr(*v)
	}
	return floatPtr(*sum + *v)
}

// --- range parsing ---

// parseSvcRange reads from and to: RFC3339, or a local date of the site. A
// date in from is that day's start; a date in to includes the whole day. The
// default is the local day so far.
func parseSvcRange(r *http.Request, loc *time.Location, now time.Time) (timeRange, error) {
	_, today := localDay(now, loc)
	rng := timeRange{from: today.from, to: now}

	parse := func(key string, end bool) (time.Time, bool, error) {
		v := strings.TrimSpace(r.URL.Query().Get(key))
		if v == "" {
			return time.Time{}, false, nil
		}
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			return t, true, nil
		}
		d, err := time.ParseInLocation(time.DateOnly, v, loc)
		if err != nil {
			return time.Time{}, false, fmt.Errorf("%s: want RFC3339 or YYYY-MM-DD", key)
		}
		_, day := localDay(d, loc)
		if end {
			return day.to, true, nil
		}
		return day.from, true, nil
	}

	from, ok, err := parse("from", false)
	if err != nil {
		return timeRange{}, err
	}
	if ok {
		rng.from = from
		_, day := localDay(from, loc)
		rng.to = day.to // a bare from is one day
		if rng.to.After(now) {
			rng.to = now
		}
	}
	to, ok, err := parse("to", true)
	if err != nil {
		return timeRange{}, err
	}
	if ok {
		rng.to = to
	}
	if !rng.to.After(rng.from) {
		return timeRange{}, fmt.Errorf("to must be after from")
	}
	return rng, nil
}

// --- energy and series ---

// siteData is one agent's minutes and stored days over a range, per battery.
type siteData struct {
	batteries []string
	enabled   map[string]bool // enabled in the agent config
	points    map[string][]sessiondb.TelemetryPoint
	daily     map[string][]sessiondb.DailyTotal
	rule      dailyRule
}

// countsForCoverage reports whether a battery's coverage bounds the site's:
// one with data, or an enabled one that sent none.
func (d siteData) countsForCoverage(battery string, minutes int) bool {
	return minutes > 0 || d.enabled[battery]
}

// loadSiteData fetches what the buckets need. Each battery's minutes are read
// only from its first day that its stored totals cannot answer.
func (s *Server) loadSiteData(agentID string, buckets []timeRange, loc *time.Location, tz string, now time.Time) (siteData, error) {
	data := siteData{
		enabled: make(map[string]bool),
		points:  make(map[string][]sessiondb.TelemetryPoint),
		daily:   make(map[string][]sessiondb.DailyTotal),
		rule:    newDailyRule(now, loc, tz),
	}
	if cfg, ok := s.configs.Get(agentID); ok {
		for _, b := range cfg.Batteries {
			data.enabled[b.Name] = b.Enabled
		}
	}
	names := s.siteBatteries(agentID)
	add := func(b string) {
		if !slices.Contains(names, b) {
			names = append(names, b)
		}
	}
	if s.db == nil || len(buckets) == 0 {
		data.batteries = names
		return data, nil
	}
	from, to := buckets[0].from, buckets[len(buckets)-1].to

	fromDate, _ := localDay(from, loc)
	_, lastDay := localDay(to.Add(-time.Nanosecond), loc)
	rows, err := s.db.QueryDailyTotals(agentID, "", fromDate, lastDay.to.Format(time.DateOnly))
	if err != nil {
		return data, err
	}
	for _, d := range rows {
		data.daily[d.BatteryName] = append(data.daily[d.BatteryName], d)
		add(d.BatteryName)
	}
	withMinutes, err := s.db.HistoryBatteries(agentID, from, to)
	if err != nil {
		return data, err
	}
	for _, b := range withMinutes {
		add(b)
	}

	s.telemetry.Flush(now)
	for _, b := range names {
		usable := make(map[string]bool)
		for _, d := range data.daily[b] {
			start, err := time.ParseInLocation(time.DateOnly, d.Date, loc)
			if err != nil {
				continue
			}
			_, day := localDay(start, loc)
			usable[d.Date] = data.rule.use(d, day)
		}
		// Walk forward over the days the stored totals answer.
		minuteFrom := from
		for t := from; t.Before(to); {
			date, day := localDay(t, loc)
			i := bucketIndex(buckets, day.from)
			whole := !day.from.Before(from) && i >= 0 && !day.to.After(buckets[i].to)
			if !whole || !usable[date] {
				break
			}
			t = day.to
			minuteFrom = t
		}
		if !minuteFrom.Before(to) || !slices.Contains(withMinutes, b) {
			continue
		}
		points, err := s.db.QueryTelemetryHistory(sessiondb.HistoryQuery{AgentID: agentID, BatteryName: b, Since: minuteFrom, Until: to})
		if err != nil {
			return data, err
		}
		data.points[b] = points
	}
	slices.Sort(names)
	data.batteries = names
	return data, nil
}

type svcEnergy struct {
	PvKWh           float64  `json:"pv_kwh"`
	LoadKWh         float64  `json:"load_kwh"`
	ImportKWh       float64  `json:"import_kwh"`
	ExportKWh       float64  `json:"export_kwh"`
	ChargeKWh       float64  `json:"charge_kwh"`
	DischargeKWh    float64  `json:"discharge_kwh"`
	GridChargeKWh   float64  `json:"grid_charge_kwh"`
	SocMin          *float64 `json:"soc_min,omitempty"`
	SocMax          *float64 `json:"soc_max,omitempty"`
	SocEnd          *float64 `json:"soc_end,omitempty"`
	Minutes         int      `json:"minutes"`
	ExpectedMinutes int      `json:"expected_minutes"`
	Coverage        float64  `json:"coverage"`
	DailyDays       int      `json:"daily_days"` // days answered from daily_totals
}

type svcBatteryEnergy struct {
	Battery string `json:"battery"`
	svcEnergy
}

func energyOf(a energyAcc, expected int, withSoc bool) svcEnergy {
	e := svcEnergy{
		PvKWh: kwh(a.pvWh), LoadKWh: kwh(a.loadWh),
		ImportKWh: kwh(a.importWh), ExportKWh: kwh(a.exportWh),
		ChargeKWh: kwh(a.chargeWh), DischargeKWh: kwh(a.dischargeWh),
		GridChargeKWh: kwh(a.gridChargeWh),
		Minutes:       a.minutes, ExpectedMinutes: expected,
		Coverage: coverage(a.minutes, expected), DailyDays: a.dailyDays,
	}
	if withSoc && a.hasSoc {
		e.SocMin, e.SocMax, e.SocEnd = floatPtr(a.socMin), floatPtr(a.socMax), floatPtr(a.socEnd)
	}
	return e
}

func (s *Server) handleSvcEnergy(w http.ResponseWriter, r *http.Request) {
	agentID, ok := s.svcAgent(w, r)
	if !ok {
		return
	}
	now := time.Now()
	loc, tz := s.agentLocation(agentID)
	rng, err := parseSvcRange(r, loc, now)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	buckets := []timeRange{rng}
	data, err := s.loadSiteData(agentID, buckets, loc, tz, now)
	if err != nil {
		s.log.Error("service api: energy", slog.String("agent", agentID), slog.Any("error", err))
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	expected := expectedMinutes(rng, now)
	var site energyAcc
	siteCov := -1.0
	out := make([]svcBatteryEnergy, 0, len(data.batteries))
	for _, b := range data.batteries {
		acc := accumulateBuckets(data.points[b], data.daily[b], buckets, loc, data.rule.use)[0]
		e := energyOf(acc, expected, true)
		out = append(out, svcBatteryEnergy{Battery: b, svcEnergy: e})
		site.merge(acc)
		if data.countsForCoverage(b, acc.minutes) && (siteCov < 0 || e.Coverage < siteCov) {
			siteCov = e.Coverage
			site.minutes = acc.minutes
		}
		site.dailyDays = max(site.dailyDays, acc.dailyDays)
	}
	siteEnergy := energyOf(site, expected, false)
	if siteCov < 0 {
		siteEnergy.Coverage, siteEnergy.Minutes = 0, 0
	}

	writeJSON(w, s.log, struct {
		AgentID   string             `json:"agent_id"`
		Timezone  string             `json:"timezone"`
		From      time.Time          `json:"from"`
		To        time.Time          `json:"to"`
		Site      svcEnergy          `json:"site"`
		Batteries []svcBatteryEnergy `json:"batteries"`
	}{agentID, tz, rng.from.In(loc), rng.to.In(loc), siteEnergy, out})
}

type svcPoint struct {
	Start       time.Time `json:"start"`
	End         time.Time `json:"end"`
	PvW         *float64  `json:"pv_w"`
	LoadW       *float64  `json:"load_w"`
	BatteryW    *float64  `json:"battery_w"`     // + discharge
	GridImportW *float64  `json:"grid_import_w"` // + import
	SocEnd      *float64  `json:"soc_end"`
	Coverage    float64   `json:"coverage"`
}

type svcBatterySeries struct {
	Battery string     `json:"battery"`
	Points  []svcPoint `json:"points"`
}

// meanPowers sets the mean powers over the minutes with data.
func (p *svcPoint) meanPowers(a energyAcc) {
	if a.minutes == 0 {
		return
	}
	h := float64(a.minutes) / 60
	w := func(wh float64) *float64 { return floatPtr(roundTo(wh/h, 0)) }
	p.PvW = w(a.pvWh)
	p.LoadW = w(a.loadWh)
	p.BatteryW = w(a.dischargeWh - a.chargeWh)
	p.GridImportW = w(a.importWh - a.exportWh)
}

func (s *Server) handleSvcSeries(w http.ResponseWriter, r *http.Request) {
	agentID, ok := s.svcAgent(w, r)
	if !ok {
		return
	}
	now := time.Now()
	loc, tz := s.agentLocation(agentID)
	rng, err := parseSvcRange(r, loc, now)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	step := seriesStep(r.URL.Query().Get("bucket"))
	if step == "" {
		step = step1h
	}
	buckets, err := seriesBuckets(rng.from, rng.to, step, loc)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	data, err := s.loadSiteData(agentID, buckets, loc, tz, now)
	if err != nil {
		s.log.Error("service api: series", slog.String("agent", agentID), slog.Any("error", err))
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	site := make([]svcPoint, len(buckets))
	socSum := make([]float64, len(buckets))
	socN := make([]int, len(buckets))
	minCov := make([]float64, len(buckets))
	for i, b := range buckets {
		site[i] = svcPoint{Start: b.from.In(loc), End: b.to.In(loc)}
		minCov[i] = -1
	}

	out := make([]svcBatterySeries, 0, len(data.batteries))
	for _, name := range data.batteries {
		accs := accumulateBuckets(data.points[name], data.daily[name], buckets, loc, data.rule.use)
		points := make([]svcPoint, len(buckets))
		for i, a := range accs {
			p := svcPoint{Start: site[i].Start, End: site[i].End}
			p.Coverage = coverage(a.minutes, expectedMinutes(buckets[i], now))
			p.meanPowers(a)
			if a.hasSoc {
				p.SocEnd = floatPtr(a.socEnd)
				socSum[i] += a.socEnd
				socN[i]++
			}
			points[i] = p

			if a.minutes > 0 {
				sp := &site[i]
				sp.PvW = addPtr(sp.PvW, p.PvW)
				sp.LoadW = addPtr(sp.LoadW, p.LoadW)
				sp.BatteryW = addPtr(sp.BatteryW, p.BatteryW)
				sp.GridImportW = addPtr(sp.GridImportW, p.GridImportW)
			}
			if data.countsForCoverage(name, a.minutes) && (minCov[i] < 0 || p.Coverage < minCov[i]) {
				minCov[i] = p.Coverage
			}
		}
		out = append(out, svcBatterySeries{Battery: name, Points: points})
	}
	for i := range site {
		if minCov[i] > 0 {
			site[i].Coverage = minCov[i]
		}
		if socN[i] > 0 {
			site[i].SocEnd = floatPtr(roundTo(socSum[i]/float64(socN[i]), 1))
		}
	}

	writeJSON(w, s.log, struct {
		AgentID   string             `json:"agent_id"`
		Timezone  string             `json:"timezone"`
		Bucket    seriesStep         `json:"bucket"`
		From      time.Time          `json:"from"`
		To        time.Time          `json:"to"`
		Site      []svcPoint         `json:"site"`
		Batteries []svcBatterySeries `json:"batteries"`
	}{agentID, tz, step, rng.from.In(loc), rng.to.In(loc), site, out})
}

// --- sessions ---

func (s *Server) handleSvcSessions(w http.ResponseWriter, r *http.Request) {
	agentID, ok := s.svcAgent(w, r)
	if !ok {
		return
	}
	now := time.Now()
	loc, tz := s.agentLocation(agentID)
	rng, err := parseSvcRange(r, loc, now)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))

	summaries := []sessiondb.BatterySummary{}
	result := &sessiondb.SessionQueryResult{Records: []sessiondb.SessionRecord{}, Limit: limit, Offset: offset}
	if s.db != nil {
		sums, err := s.db.GetSummariesRange(agentID, rng.from.UTC(), rng.to.UTC())
		if err != nil {
			s.log.Error("service api: session summaries", slog.Any("error", err))
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		if sums != nil {
			summaries = sums
		}
		slices.SortFunc(summaries, func(a, b sessiondb.BatterySummary) int { return strings.Compare(a.BatteryName, b.BatteryName) })

		result, err = s.db.QuerySessions(sessiondb.SessionQuery{
			AgentID:  agentID,
			DateFrom: rng.from.UTC().Format(time.RFC3339),
			DateTo:   rng.to.UTC().Add(-time.Second).Format(time.RFC3339), // QuerySessions is inclusive
			Limit:    limit,
			Offset:   max(offset, 0),
		})
		if err != nil {
			s.log.Error("service api: sessions", slog.Any("error", err))
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
	}

	writeJSON(w, s.log, struct {
		AgentID   string                     `json:"agent_id"`
		Timezone  string                     `json:"timezone"`
		From      time.Time                  `json:"from"`
		To        time.Time                  `json:"to"`
		Summaries []sessiondb.BatterySummary `json:"summaries"`
		Sessions  []sessiondb.SessionRecord  `json:"sessions"`
		Total     int64                      `json:"total"`
		Limit     int                        `json:"limit"`
		Offset    int                        `json:"offset"`
	}{agentID, tz, rng.from.In(loc), rng.to.In(loc), summaries, result.Records, result.Total, result.Limit, result.Offset})
}

// --- alarms ---

type svcAlarm struct {
	Kind      string     `json:"kind"`
	Battery   string     `json:"battery,omitempty"`
	Detail    string     `json:"detail,omitempty"`
	Device    string     `json:"device,omitempty"` // vendor_alarm only
	Code      string     `json:"code,omitempty"`   // vendor_alarm only
	Level     string     `json:"level,omitempty"`  // vendor_alarm only; empty when the vendor gives none
	StartedAt time.Time  `json:"started_at"`
	EndedAt   *time.Time `json:"ended_at"`
	Active    bool       `json:"active"`
}

func toAlarms(events []sessiondb.SiteEvent, loc *time.Location) []svcAlarm {
	out := make([]svcAlarm, 0, len(events))
	for _, e := range events {
		a := svcAlarm{
			Kind: e.Kind, Battery: e.BatteryName, Detail: e.Detail,
			Device: e.Device, Code: e.Code, Level: e.Level,
			StartedAt: e.StartedAt.In(loc), Active: e.EndedAt == nil,
		}
		if e.EndedAt != nil {
			end := e.EndedAt.In(loc)
			a.EndedAt = &end
		}
		out = append(out, a)
	}
	return out
}

func (s *Server) openAlarms(agentID string, loc *time.Location) ([]svcAlarm, error) {
	if s.db == nil {
		return []svcAlarm{}, nil
	}
	events, err := s.db.OpenEvents(agentID)
	if err != nil {
		return nil, err
	}
	return toAlarms(events, loc), nil
}

func (s *Server) handleSvcAlarms(w http.ResponseWriter, r *http.Request) {
	agentID, ok := s.svcAgent(w, r)
	if !ok {
		return
	}
	now := time.Now()
	loc, tz := s.agentLocation(agentID)
	rng, err := parseSvcRange(r, loc, now)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	alarms := []svcAlarm{}
	if s.db != nil {
		events, err := s.db.QueryEvents(agentID, rng.from, rng.to)
		if err != nil {
			s.log.Error("service api: alarms", slog.Any("error", err))
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		alarms = toAlarms(events, loc)
	}
	writeJSON(w, s.log, struct {
		AgentID  string     `json:"agent_id"`
		Timezone string     `json:"timezone"`
		From     time.Time  `json:"from"`
		To       time.Time  `json:"to"`
		Alarms   []svcAlarm `json:"alarms"`
	}{agentID, tz, rng.from.In(loc), rng.to.In(loc), alarms})
}
