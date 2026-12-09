package server

import (
	"context"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"gok-pi/battery/entity"
	"gok-pi/remote/server/email"
)

// eventVendorAlarm is an alarm the battery's own equipment reports (P-192):
// the Huawei SmartLogger and LUNA2000B cabinets. Each alarm is its own event,
// told apart by device and code.
const eventVendorAlarm = "vendor_alarm"

// vendorAlarmRenotifyAfter keeps an alarm that flaps from mailing on every
// restart: a start within this long of the last email for the same alarm is
// recorded but not mailed again.
const vendorAlarmRenotifyAfter = time.Hour

// vendorAlarmMailMaxAge is how old a frame may be and still mail an alarm it
// starts. Frames replayed from the agent's spool after an outage are recorded
// with their own times, but an email about a start hours ago, possibly already
// over, would only mislead.
const vendorAlarmMailMaxAge = 10 * time.Minute

// vendorAlarmState is one battery's alarms as of its last frame that carried
// them.
type vendorAlarmState struct {
	active map[string]entity.VendorAlarm
	at     time.Time
}

// vendorAlarmLog turns the alarm lists in telemetry into started and ended
// events, and mails the starts that matter.
type vendorAlarmLog struct {
	s *Server

	mu       sync.Mutex // held across a whole frame, so frames of one battery apply in order
	state    map[streamKey]*vendorAlarmState
	notified map[string]time.Time // battery stream + alarm key → last email

	// notify mails alarms that started; a field so tests can watch it.
	notify func(agentID, battery string, alarms []entity.VendorAlarm, at time.Time)
}

func newVendorAlarmLog(s *Server) *vendorAlarmLog {
	return &vendorAlarmLog{
		s: s, state: map[streamKey]*vendorAlarmState{}, notified: map[string]time.Time{},
		notify: s.sendVendorAlarmAlert,
	}
}

// observe compares a frame's alarms with the battery's previous ones. A frame
// without an alarm list (an older agent, Sonnen, a failed alarm read) or from
// a battery that could not be read says nothing, and changes nothing.
func (v *vendorAlarmLog) observe(agentID string, snap TelemetrySnapshot, now time.Time) {
	if v == nil || v.s.db == nil || agentID == "" || snap.Name == "" {
		return
	}
	if snap.Alarms == nil || !isFreshReading(snap) {
		return
	}
	at := snap.UpdatedAt
	if at.IsZero() {
		at = now
	}
	key := streamKey{agentID: agentID, battery: snap.Name}

	v.mu.Lock()
	defer v.mu.Unlock()

	st, ok := v.state[key]
	if !ok {
		// First frame since start or reconnect: what is open in the store is
		// the previous state, so a restart neither repeats nor loses an alarm.
		open, err := v.s.db.OpenBatteryEvents(agentID, snap.Name, eventVendorAlarm)
		if err != nil {
			v.s.log.Warn("vendor alarms: load open", slog.String("agent", agentID), slog.Any("error", err))
			return
		}
		st = &vendorAlarmState{active: make(map[string]entity.VendorAlarm, len(open))}
		for _, e := range open {
			a := entity.VendorAlarm{Device: e.Device, Code: e.Code, Level: e.Level, Name: e.Detail}
			st.active[a.Key()] = a
			// A replayed frame older than an open alarm's start cannot end it.
			if e.StartedAt.After(st.at) {
				st.at = e.StartedAt
			}
		}
		v.state[key] = st
	}
	if at.Before(st.at) {
		return
	}

	current := make(map[string]entity.VendorAlarm, len(snap.Alarms))
	for _, a := range snap.Alarms {
		current[a.Key()] = a
	}

	var started []entity.VendorAlarm
	for k, a := range current {
		if _, was := st.active[k]; was {
			continue
		}
		inserted, err := v.s.db.OpenVendorEvent(agentID, snap.Name, eventVendorAlarm, a.Device, a.Code, a.Level, a.Name, at)
		if err != nil {
			v.s.log.Warn("vendor alarms: open", slog.String("agent", agentID), slog.String("code", a.Code), slog.Any("error", err))
			delete(current, k) // not recorded: try again on the next frame
			continue
		}
		if !inserted {
			continue // already open in the store
		}
		v.s.log.Info("vendor alarm started",
			slog.String("agent", agentID), slog.String("battery", snap.Name),
			slog.String("device", a.Device), slog.String("code", a.Code), slog.String("level", a.Level),
			slog.String("name", a.Name))
		if a.Notifiable() && now.Sub(at) <= vendorAlarmMailMaxAge {
			nk := agentID + "/" + snap.Name + "/" + k
			if last, ok := v.notified[nk]; !ok || at.Sub(last) >= vendorAlarmRenotifyAfter {
				v.notified[nk] = at
				started = append(started, a)
			}
		}
	}
	for k, a := range st.active {
		if _, still := current[k]; still {
			continue
		}
		if err := v.s.db.CloseVendorEvent(agentID, snap.Name, eventVendorAlarm, a.Device, a.Code, at); err != nil {
			v.s.log.Warn("vendor alarms: close", slog.String("agent", agentID), slog.String("code", a.Code), slog.Any("error", err))
			current[k] = a // try again on the next frame
			continue
		}
		v.s.log.Info("vendor alarm ended",
			slog.String("agent", agentID), slog.String("battery", snap.Name),
			slog.String("device", a.Device), slog.String("code", a.Code))
	}
	st.active, st.at = current, at

	if len(started) > 0 {
		sort.Slice(started, func(i, j int) bool { return started[i].Key() < started[j].Key() })
		v.notify(agentID, snap.Name, started, at)
	}
}

// agentGone forgets an agent's alarm state: the alarms stay open in the store,
// since a lost uplink ends nothing, and the next frame reloads them from there.
func (v *vendorAlarmLog) agentGone(agentID string) {
	if v == nil {
		return
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	for key := range v.state {
		if key.agentID == agentID {
			delete(v.state, key)
		}
	}
}

// forget drops everything kept for a deleted agent, the re-notify guard included.
func (v *vendorAlarmLog) forget(agentID string) {
	v.agentGone(agentID)
	v.mu.Lock()
	defer v.mu.Unlock()
	for k := range v.notified {
		if strings.HasPrefix(k, agentID+"/") {
			delete(v.notified, k)
		}
	}
}

// sendVendorAlarmAlert mails the alarms that just started to the recipients
// subscribed to alerts for this agent, in the background like the
// connectivity alerts.
func (s *Server) sendVendorAlarmAlert(agentID, battery string, alarms []entity.VendorAlarm, at time.Time) {
	if s.emailBrevo == nil {
		return
	}
	cfg, ok := s.configs.Get(agentID)
	if !ok || cfg.EmailReports == nil || !cfg.EmailReports.Enabled {
		return
	}
	recipients := cfg.EmailReports.RecipientsFor(entity.EmailKindAlerts)
	if len(recipients) == 0 {
		return
	}

	lines := make([]email.VendorAlarmLine, len(alarms))
	for i, a := range alarms {
		lines[i] = email.VendorAlarmLine{Device: a.Device, Code: a.Code, Level: a.Level, Name: a.Name}
	}
	subject, html, err := email.RenderVendorAlarm(email.VendorAlarmAlert{
		AgentID: agentID, DeviceName: cfg.DeviceName, Battery: battery,
		Timezone: cfg.Timezone, At: at, Alarms: lines,
	})
	if err != nil {
		s.log.With(slog.String("agent", agentID), slog.Any("error", err)).Error("render vendor alarm")
		return
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), agentAlertSendTimeout)
		defer cancel()
		if err := s.emailBrevo.Send(ctx, recipients, subject, html); err != nil {
			s.log.With(slog.String("agent", agentID), slog.Any("error", err)).Error("send vendor alarm")
			return
		}
		s.log.With(slog.String("agent", agentID), slog.Int("alarms", len(alarms)),
			slog.Int("recipients", len(recipients))).Info("vendor alarm sent")
	}()
}
