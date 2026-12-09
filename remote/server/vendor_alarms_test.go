package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"gok-pi/battery/entity"
	"gok-pi/remote/server/sessiondb"
)

var (
	alarmLogger24V = entity.VendorAlarm{Device: "SmartLogger", Code: "1115-1", Level: "major", Name: "24V Power Failure"}
	alarmPackHot   = entity.VendorAlarm{Device: "ESS 5", Code: "3105", Name: "Battery Pack Overtemperature"}
	alarmMinor     = entity.VendorAlarm{Device: "SmartLogger", Code: "1166-1", Level: "minor", Name: "SOC Equalization Failed"}
)

type notifyRecorder struct{ calls [][]string }

func (r *notifyRecorder) record(_, _ string, alarms []entity.VendorAlarm, _ time.Time) {
	keys := make([]string, len(alarms))
	for i, a := range alarms {
		keys[i] = a.Key()
	}
	r.calls = append(r.calls, keys)
}

func openVendorKeys(t *testing.T, srv *Server, agentID string) []string {
	t.Helper()
	events, err := srv.db.OpenBatteryEvents(agentID, "ess", eventVendorAlarm)
	if err != nil {
		t.Fatal(err)
	}
	keys := []string{}
	for _, e := range events {
		keys = append(keys, e.Device+"/"+e.Code+" "+e.Level)
	}
	sort.Strings(keys)
	return keys
}

func TestVendorAlarmTransitions(t *testing.T) {
	t0 := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	type step struct {
		name       string
		status     string
		alarms     []entity.VendorAlarm
		at         time.Duration
		wantOpen   []string
		wantNotify []string // nil: no email this frame
	}
	steps := []step{
		{name: "older agent, no list", status: "Connected", alarms: nil, wantOpen: []string{}},
		{name: "no alarms", status: "Connected", alarms: []entity.VendorAlarm{}, at: time.Minute, wantOpen: []string{}},
		{
			name: "three start", status: "Connected", at: 2 * time.Minute,
			alarms:     []entity.VendorAlarm{alarmLogger24V, alarmPackHot, alarmMinor},
			wantOpen:   []string{"ESS 5/3105 ", "SmartLogger/1115-1 major", "SmartLogger/1166-1 minor"},
			wantNotify: []string{"ESS 5/3105", "SmartLogger/1115-1"},
		},
		{
			name: "two end", status: "Connected", at: 3 * time.Minute,
			alarms:   []entity.VendorAlarm{alarmLogger24V},
			wantOpen: []string{"SmartLogger/1115-1 major"},
		},
		{
			name: "unreadable battery says nothing", status: "Disconnected", at: 4 * time.Minute,
			alarms:   []entity.VendorAlarm{},
			wantOpen: []string{"SmartLogger/1115-1 major"},
		},
		{
			name: "failed alarm read says nothing", status: "Connected", at: 5 * time.Minute,
			alarms:   nil,
			wantOpen: []string{"SmartLogger/1115-1 major"},
		},
		{name: "last one ends", status: "Connected", alarms: []entity.VendorAlarm{}, at: 6 * time.Minute, wantOpen: []string{}},
		{
			name: "back within the hour: recorded, not mailed", status: "Connected", at: 30 * time.Minute,
			alarms:   []entity.VendorAlarm{alarmPackHot},
			wantOpen: []string{"ESS 5/3105 "},
		},
		{name: "ends again", status: "Connected", alarms: []entity.VendorAlarm{}, at: 40 * time.Minute, wantOpen: []string{}},
		{
			name: "back after the hour: mailed", status: "Connected", at: 3 * time.Hour,
			alarms:     []entity.VendorAlarm{alarmPackHot},
			wantOpen:   []string{"ESS 5/3105 "},
			wantNotify: []string{"ESS 5/3105"},
		},
		{
			name: "older frame ignored", status: "Connected", at: 2 * time.Hour,
			alarms:   []entity.VendorAlarm{},
			wantOpen: []string{"ESS 5/3105 "},
		},
	}

	srv, _ := newServiceTestServer(t, testServiceToken)
	rec := &notifyRecorder{}
	srv.vendorAlarms.notify = rec.record

	for _, st := range steps {
		before := len(rec.calls)
		srv.vendorAlarms.observe("agent-1", TelemetrySnapshot{
			Name: "ess", Status: st.status, Alarms: st.alarms, UpdatedAt: t0.Add(st.at),
		}, t0.Add(st.at))

		if got := openVendorKeys(t, srv, "agent-1"); !reflect.DeepEqual(got, st.wantOpen) {
			t.Fatalf("%s: open %v, want %v", st.name, got, st.wantOpen)
		}
		var got []string
		if len(rec.calls) > before {
			got = rec.calls[len(rec.calls)-1]
		}
		if !reflect.DeepEqual(got, st.wantNotify) {
			t.Fatalf("%s: notified %v, want %v", st.name, got, st.wantNotify)
		}
	}

	events, err := srv.db.QueryEvents("agent-1", t0, t0.Add(4*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 5 {
		t.Errorf("history has %d events, want 5", len(events))
	}
	for _, e := range events {
		if e.Kind != eventVendorAlarm || e.Detail == "" {
			t.Errorf("event %+v: want kind %s with the alarm's name", e, eventVendorAlarm)
		}
	}
}

func TestVendorAlarmsSurviveRestart(t *testing.T) {
	t0 := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	srv, _ := newServiceTestServer(t, testServiceToken)
	rec := &notifyRecorder{}
	srv.vendorAlarms.notify = rec.record

	frame := func(at time.Duration, alarms ...entity.VendorAlarm) TelemetrySnapshot {
		if alarms == nil {
			alarms = []entity.VendorAlarm{}
		}
		return TelemetrySnapshot{Name: "ess", Status: "Connected", Alarms: alarms, UpdatedAt: t0.Add(at)}
	}
	srv.vendorAlarms.observe("agent-1", frame(0, alarmPackHot), t0)

	// A restarted server, or a reconnected agent, starts from the store.
	for _, reset := range []func(){
		func() { srv.vendorAlarms = newVendorAlarmLog(srv); srv.vendorAlarms.notify = rec.record },
		func() { srv.vendorAlarms.agentGone("agent-1") },
	} {
		reset()
		srv.vendorAlarms.observe("agent-1", frame(time.Minute, alarmPackHot), t0.Add(time.Minute))
		if got := openVendorKeys(t, srv, "agent-1"); !reflect.DeepEqual(got, []string{"ESS 5/3105 "}) {
			t.Fatalf("after reset: open %v", got)
		}
	}
	if len(rec.calls) != 1 {
		t.Errorf("mailed %d times, want once", len(rec.calls))
	}

	srv.vendorAlarms.agentGone("agent-1")
	srv.vendorAlarms.observe("agent-1", frame(2*time.Minute), t0.Add(2*time.Minute))
	if got := openVendorKeys(t, srv, "agent-1"); len(got) != 0 {
		t.Errorf("after the alarm cleared: open %v", got)
	}
}

func TestVendorAlarmsInServiceAPI(t *testing.T) {
	srv, mux := newServiceTestServer(t, testServiceToken)
	seedSite(t, srv, "agent-1")
	srv.vendorAlarms.notify = func(string, string, []entity.VendorAlarm, time.Time) {}
	now := time.Now().UTC().Truncate(time.Second)
	srv.vendorAlarms.observe("agent-1", TelemetrySnapshot{
		Name: "ess", Status: "Connected", Alarms: []entity.VendorAlarm{alarmLogger24V}, UpdatedAt: now,
	}, now)

	from := now.Add(-time.Hour).Format(time.RFC3339)
	to := now.Add(time.Hour).Format(time.RFC3339)
	rec := svcGet(mux, "/api/svc/v1/sites/agent-1/alarms?from="+from+"&to="+to, "Token "+testServiceToken)
	if rec.Code != 200 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	body := rec.Body.String()
	for _, want := range []string{`"kind":"vendor_alarm"`, `"device":"SmartLogger"`, `"code":"1115-1"`, `"level":"major"`, `"detail":"24V Power Failure"`, `"active":true`} {
		if !strings.Contains(body, want) {
			t.Errorf("alarms lack %s: %s", want, body)
		}
	}
}

// TestTelemetryAlarmsCompatibility pins the protocol between agents and
// servers on either side of P-192.
func TestTelemetryAlarmsCompatibility(t *testing.T) {
	t.Run("old agent, new server: no list", func(t *testing.T) {
		var msg AgentTelemetry
		old := `{"type":"agent.telemetry","agent":{"id":"a"},"snapshot":{"name":"ess","usoc":50,"status":"Connected"}}`
		if err := json.Unmarshal([]byte(old), &msg); err != nil {
			t.Fatal(err)
		}
		if msg.Snapshot.Alarms != nil {
			t.Errorf("Alarms = %v, want nil", msg.Snapshot.Alarms)
		}
	})

	t.Run("new agent: empty list survives the wire", func(t *testing.T) {
		b, err := json.Marshal(AgentTelemetry{Type: "agent.telemetry", Snapshot: TelemetrySnapshot{Name: "ess", Alarms: []entity.VendorAlarm{}}})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), `"alarms":[]`) {
			t.Fatalf("frame %s lacks an empty alarms list", b)
		}
		var msg AgentTelemetry
		if err := json.Unmarshal(b, &msg); err != nil {
			t.Fatal(err)
		}
		if msg.Snapshot.Alarms == nil || len(msg.Snapshot.Alarms) != 0 {
			t.Errorf("Alarms = %#v, want an empty list", msg.Snapshot.Alarms)
		}
	})

	t.Run("new agent, old server: unknown field ignored", func(t *testing.T) {
		type oldSnapshot struct {
			Name string  `json:"name"`
			USOC float64 `json:"usoc"`
		}
		var old struct {
			Snapshot oldSnapshot `json:"snapshot"`
		}
		b, _ := json.Marshal(AgentTelemetry{Snapshot: TelemetrySnapshot{Name: "ess", USOC: 42, Alarms: []entity.VendorAlarm{alarmPackHot}}})
		if err := json.Unmarshal(b, &old); err != nil {
			t.Fatal(err)
		}
		if old.Snapshot.Name != "ess" || old.Snapshot.USOC != 42 {
			t.Errorf("old decode %+v", old.Snapshot)
		}
	})
}

func TestAgentEventsEndpoint(t *testing.T) {
	srv, _ := newServiceTestServer(t, testServiceToken)
	srv.vendorAlarms.notify = func(string, string, []entity.VendorAlarm, time.Time) {}
	now := time.Now().UTC().Truncate(time.Second)
	srv.vendorAlarms.observe("agent-1", TelemetrySnapshot{
		Name: "ess", Status: "Connected", Alarms: []entity.VendorAlarm{alarmPackHot}, UpdatedAt: now.Add(-2 * time.Hour),
	}, now)
	srv.vendorAlarms.observe("agent-1", TelemetrySnapshot{
		Name: "ess", Status: "Connected", Alarms: []entity.VendorAlarm{alarmLogger24V}, UpdatedAt: now.Add(-time.Hour),
	}, now)

	tests := []struct {
		name     string
		query    string
		wantCode int
		wantLen  int
	}{
		{name: "default range, newest first", query: "", wantCode: 200, wantLen: 2},
		{name: "range before both", query: "?from=2020-01-01T00:00:00Z&to=2020-01-02T00:00:00Z", wantCode: 200, wantLen: 0},
		{name: "bad from", query: "?from=yesterday", wantCode: 400},
		{name: "inverted", query: "?from=2026-12-02T00:00:00Z&to=2026-12-01T00:00:00Z", wantCode: 400},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/agents/agent-1/events"+tt.query, nil)
			rec := httptest.NewRecorder()
			srv.handleAgentRoutes(rec, req)
			if rec.Code != tt.wantCode {
				t.Fatalf("status %d, want %d: %s", rec.Code, tt.wantCode, rec.Body)
			}
			if tt.wantCode != 200 {
				return
			}
			var body struct {
				Events []sessiondb.SiteEvent `json:"events"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if len(body.Events) != tt.wantLen {
				t.Fatalf("%d events, want %d", len(body.Events), tt.wantLen)
			}
			if tt.wantLen == 2 && body.Events[0].Code != "1115-1" {
				t.Errorf("first event %s, want the newest (1115-1)", body.Events[0].Code)
			}
		})
	}
}

func TestVendorAlarmsReplayedFrames(t *testing.T) {
	t0 := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	srv, _ := newServiceTestServer(t, testServiceToken)
	rec := &notifyRecorder{}
	srv.vendorAlarms.notify = rec.record
	frame := func(at time.Time, alarms ...entity.VendorAlarm) TelemetrySnapshot {
		if alarms == nil {
			alarms = []entity.VendorAlarm{}
		}
		return TelemetrySnapshot{Name: "ess", Status: "Connected", Alarms: alarms, UpdatedAt: at}
	}

	// Replayed three hours late: recorded with its own time, not mailed.
	now := t0.Add(3 * time.Hour)
	srv.vendorAlarms.observe("agent-1", frame(t0, alarmPackHot), now)
	if got := openVendorKeys(t, srv, "agent-1"); !reflect.DeepEqual(got, []string{"ESS 5/3105 "}) {
		t.Fatalf("open %v", got)
	}
	if len(rec.calls) != 0 {
		t.Errorf("a stale frame mailed %v", rec.calls)
	}

	// After a reconnect, a resent frame older than the alarm's start cannot end it.
	srv.vendorAlarms.agentGone("agent-1")
	srv.vendorAlarms.observe("agent-1", frame(t0.Add(-time.Minute)), now)
	if got := openVendorKeys(t, srv, "agent-1"); !reflect.DeepEqual(got, []string{"ESS 5/3105 "}) {
		t.Errorf("older frame ended the alarm: open %v", got)
	}

	// A fresh frame without it does, at its own time.
	srv.vendorAlarms.observe("agent-1", frame(now), now)
	events, err := srv.db.QueryEvents("agent-1", t0.Add(-time.Hour), now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].EndedAt == nil || !events[0].EndedAt.Equal(now) {
		t.Errorf("events %+v, want one ended at %v", events, now)
	}
}
