package server

import (
	"context"
	"log/slog"
	"time"

	"gok-pi/remote/server/sessiondb"
)

// Daily totals (P-188): per agent, battery and local day, computed from the
// minute history and kept for good after the minutes are deleted.
const (
	// dailyRecomputeDays is how many past days are recomputed every night.
	// An agent replays its offline spool when it reconnects, so a finished day
	// can still gain minutes; a week covers any outage worth having.
	dailyRecomputeDays = 7

	// dailyTick is how often the runner checks whether a new local day began.
	dailyTick = 10 * time.Minute

	// dailyGrace is how long after local midnight the previous day is computed,
	// so its last minute has been flushed.
	dailyGrace = 10 * time.Minute

	// dailyRetentionMargin keeps the backfill off the oldest day the minute
	// cleanup may already have trimmed.
	dailyRetentionMargin = time.Hour
)

// agentLocation is the agent's configured timezone, Europe/Madrid when unset or
// unknown.
func (s *Server) agentLocation(agentID string) (*time.Location, string) {
	tz := defaultSiteTimezone
	if cfg, ok := s.configs.Get(agentID); ok && cfg.Timezone != "" {
		tz = cfg.Timezone
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		tz = defaultSiteTimezone
		loc, err = time.LoadLocation(tz)
		if err != nil {
			return time.UTC, "UTC"
		}
	}
	return loc, tz
}

// dailyTrustBefore is the moment before which stored days are final: the
// start of the local day dailyRecomputeDays ago.
func dailyTrustBefore(now time.Time, loc *time.Location) time.Time {
	l := now.In(loc)
	return time.Date(l.Year(), l.Month(), l.Day()-dailyRecomputeDays, 0, 0, 0, 0, loc)
}

// dailyRule decides when a stored day stands in for its minutes.
type dailyRule struct {
	tz          string
	trustBefore time.Time // the day must have ended by then
	minutesFrom time.Time // the minute history starts here
}

func newDailyRule(now time.Time, loc *time.Location, tz string) dailyRule {
	return dailyRule{
		tz:          tz,
		trustBefore: dailyTrustBefore(now, loc),
		minutesFrom: now.Add(-historyRetention + dailyRetentionMargin),
	}
}

// use accepts a row whose minutes are gone, since it is all there is. Otherwise
// the row must be final and computed in the site's current timezone: a younger
// day can still gain replayed minutes, and a row in another zone covers
// different hours.
func (r dailyRule) use(d sessiondb.DailyTotal, day timeRange) bool {
	if day.from.Before(r.minutesFrom) {
		return true
	}
	return !day.to.After(r.trustBefore) && d.Timezone == r.tz && dailyFinal(d, day)
}

// dailyFinal reports whether the row was computed after the last nightly pass
// that covers its day. A row computed earlier (the server was down through
// those nights) may lack minutes replayed later.
func dailyFinal(d sessiondb.DailyTotal, day timeRange) bool {
	at, err := time.Parse(time.RFC3339, d.ComputedAt)
	if err != nil {
		return false
	}
	return !at.Before(day.to.AddDate(0, 0, dailyRecomputeDays-1))
}

// runDailyTotals backfills missing days at start, then recomputes the last
// dailyRecomputeDays days once per local day of each agent.
func (s *Server) runDailyTotals(ctx context.Context) {
	if s.db == nil {
		return
	}
	s.refreshDailyTotals(time.Now(), true)

	lastRun := make(map[string]string) // agent → local date of the last nightly run
	for _, st := range s.dailyStreams(time.Now()) {
		loc, _ := s.agentLocation(st.AgentID)
		lastRun[st.AgentID] = time.Now().In(loc).Format(time.DateOnly)
	}

	ticker := time.NewTicker(dailyTick)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			due := make(map[string]bool)
			for _, st := range s.dailyStreams(now) {
				loc, _ := s.agentLocation(st.AgentID)
				date, day := localDay(now, loc)
				if lastRun[st.AgentID] != date && now.Sub(day.from) >= dailyGrace {
					due[st.AgentID] = true
				}
			}
			if len(due) == 0 {
				continue
			}
			s.telemetry.Flush(now)
			for agentID := range due {
				s.refreshAgentDailyTotals(agentID, now, false)
				loc, _ := s.agentLocation(agentID)
				lastRun[agentID] = now.In(loc).Format(time.DateOnly)
			}
		}
	}
}

func (s *Server) dailyStreams(now time.Time) []sessiondb.HistoryStream {
	since := now.Add(-historyRetention).UTC().Format(time.RFC3339)
	streams, err := s.db.HistoryStreams(since)
	if err != nil {
		s.log.Warn("daily totals: list streams", slog.Any("error", err))
		return nil
	}
	return streams
}

// refreshDailyTotals recomputes recent days for every agent with history; with
// backfill it also computes every missing day still covered by the minutes.
func (s *Server) refreshDailyTotals(now time.Time, backfill bool) {
	agents := make(map[string]bool)
	for _, st := range s.dailyStreams(now) {
		agents[st.AgentID] = true
	}
	for agentID := range agents {
		s.refreshAgentDailyTotals(agentID, now, backfill)
	}
}

func (s *Server) refreshAgentDailyTotals(agentID string, now time.Time, backfill bool) {
	loc, tz := s.agentLocation(agentID)
	log := s.log.With(slog.String("agent", agentID))

	_, today := localDay(now, loc)
	recentFrom := dailyTrustBefore(now, loc)
	from := recentFrom
	if backfill {
		// The first local midnight the minute history still fully covers.
		_, d := localDay(now.Add(-historyRetention+dailyRetentionMargin), loc)
		from = d.to
	}
	if !from.Before(today.from) {
		return
	}

	streams := s.dailyStreams(now)
	written := 0
	for _, st := range streams {
		if st.AgentID != agentID {
			continue
		}
		final := make(map[string]bool)
		if backfill {
			existing, err := s.db.QueryDailyTotals(agentID, st.BatteryName,
				from.Format(time.DateOnly), recentFrom.Format(time.DateOnly))
			if err != nil {
				log.Warn("daily totals: stored rows", slog.Any("error", err))
				continue
			}
			for _, d := range existing {
				start, err := time.ParseInLocation(time.DateOnly, d.Date, loc)
				if err != nil {
					continue
				}
				_, day := localDay(start, loc)
				final[d.Date] = d.Timezone == tz && dailyFinal(d, day)
			}
		}

		var rows []sessiondb.DailyTotal
		for t := from; t.Before(today.from); {
			date, day := localDay(t, loc)
			t = day.to
			if day.from.Before(recentFrom) && final[date] {
				continue
			}
			row, ok, err := s.computeDailyTotal(agentID, st.BatteryName, tz, loc, date, day, now)
			if err != nil {
				log.Warn("daily totals: compute", slog.String("date", date), slog.Any("error", err))
				continue
			}
			if ok {
				rows = append(rows, row)
			}
		}
		if err := s.db.UpsertDailyTotals(rows); err != nil {
			log.Warn("daily totals: store", slog.Any("error", err))
			continue
		}
		written += len(rows)
	}
	if written > 0 {
		log.Info("daily totals updated", slog.Int("rows", written), slog.Bool("backfill", backfill))
	}
}

// computeDailyTotal sums one battery's minutes of a local day. A day with no
// minutes at all is not stored.
func (s *Server) computeDailyTotal(agentID, battery, tz string, loc *time.Location, date string, day timeRange, now time.Time) (sessiondb.DailyTotal, bool, error) {
	points, err := s.db.QueryTelemetryHistory(sessiondb.HistoryQuery{
		AgentID: agentID, BatteryName: battery, Since: day.from, Until: day.to,
	})
	if err != nil {
		return sessiondb.DailyTotal{}, false, err
	}
	acc := accumulateBuckets(points, nil, []timeRange{day}, loc, nil)[0]
	if acc.minutes == 0 {
		return sessiondb.DailyTotal{}, false, nil
	}
	return dailyTotal(agentID, battery, date, tz, day, acc, now), true, nil
}
