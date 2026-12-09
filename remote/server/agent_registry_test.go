package server

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"gok-pi/remote/server/sessiondb"
)

// connectFakeAgent puts a connection in the registry as if the agent had
// said hello.
func connectFakeAgent(srv *Server, id string, lastSeen time.Time) *agentConnection {
	ac := &agentConnection{id: id, s: srv, lastSeen: lastSeen,
		info: AgentDescriptor{ID: id, Env: "prod", Hostname: "pi-" + id, Version: "v1.2.3"}}
	srv.agentsMu.Lock()
	srv.agents[id] = ac
	srv.agentsMu.Unlock()
	return ac
}

func listAgents(t *testing.T, mux http.Handler, token string) map[string]AgentSummary {
	t.Helper()
	rec := call(mux, http.MethodGet, "/api/agents", token)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/agents: %d", rec.Code)
	}
	out := map[string]AgentSummary{}
	for _, a := range decode[[]AgentSummary](t, rec) {
		out[a.Agent.ID] = a
	}
	return out
}

func TestAgentListKeepsDisconnected(t *testing.T) {
	srv, mux, operator, _ := accessServer(t)
	seen := time.Date(2026, 12, 9, 10, 30, 15, 0, time.UTC)
	ac := connectFakeAgent(srv, "agent-2", seen)

	got := listAgents(t, mux, operator)
	if a := got["agent-1"]; a.Connected || a.Telemetry == nil {
		t.Errorf("agent-1 (stored config, never connected): %+v, want connected=false with a telemetry map", a)
	}
	if !got["agent-2"].Connected {
		t.Errorf("agent-2 should be connected: %+v", got["agent-2"])
	}

	srv.unregisterAgent(ac)
	check := func(when string, got map[string]AgentSummary) {
		t.Helper()
		a, ok := got["agent-2"]
		if !ok {
			t.Fatalf("%s: agent-2 missing from the list", when)
		}
		if a.Connected || !a.LastSeen.Equal(seen) || a.Agent.Hostname != "pi-agent-2" || a.Agent.Version != "v1.2.3" {
			t.Errorf("%s: agent-2 = %+v, want offline, last seen %v, hostname and version kept", when, a, seen)
		}
	}
	check("after disconnect", listAgents(t, mux, operator))

	// A restart reads the presence back from sessions.db.
	restarted := New(srv.cfg, testLogger())
	restarted.auth = srv.auth
	check("after restart", listAgents(t, restarted.apiRoutes(), operator))
}

func TestAgentPresenceFallsBackToHistory(t *testing.T) {
	srv, _ := newServiceTestServer(t, testServiceToken)
	seedSite(t, srv, "agent-1")
	if err := srv.db.UpsertTelemetryPoints([]sessiondb.TelemetryPoint{{AgentID: "agent-1", BatteryName: "ess", Bucket: "2026-12-01T08:41:00Z"}}); err != nil {
		t.Fatal(err)
	}
	restarted := New(srv.cfg, testLogger())
	a := restarted.offlineSummary("agent-1")
	if want := time.Date(2026, 12, 1, 8, 41, 0, 0, time.UTC); !a.LastSeen.Equal(want) {
		t.Errorf("last seen %v, want the latest history minute %v", a.LastSeen, want)
	}
	if slices.Contains(restarted.presence.recorded(), "agent-1") {
		t.Error("a history-only presence must not list an agent by itself")
	}
}

func TestDisconnectedAgentReads(t *testing.T) {
	_, mux, operator, admin := accessServer(t)
	for _, path := range []string{
		"/api/agents/agent-1/config",
		"/api/agents/agent-1/events",
		"/api/history?agent_id=agent-1&battery=ess&hours=24",
		"/api/history/coverage?agent_id=agent-1&battery=ess",
		"/api/sessions?agent_id=agent-1",
		"/api/charger-links",
		"/api/price-limits",
	} {
		if rec := call(mux, http.MethodGet, path, operator); rec.Code != http.StatusOK {
			t.Errorf("GET %s for a disconnected agent: %d (%s)", path, rec.Code, strings.TrimSpace(rec.Body.String()))
		}
	}
	// Commands still need the agent.
	if rec := call(mux, http.MethodPost, "/api/agents/agent-1/restart", admin); rec.Code < 400 {
		t.Errorf("restart of a disconnected agent: %d, want an error", rec.Code)
	}
}

func TestDeleteAgent(t *testing.T) {
	srv, mux, operator, admin := accessServer(t)
	svc := http.NewServeMux()
	srv.registerServiceAPI(svc)
	connectFakeAgent(srv, "agent-2", time.Now())

	if rec := call(mux, http.MethodDelete, "/api/agents/agent-1", operator); rec.Code != http.StatusForbidden {
		t.Errorf("operator: %d, want 403", rec.Code)
	}
	if rec := call(mux, http.MethodDelete, "/api/agents/agent-2", admin); rec.Code != http.StatusConflict {
		t.Errorf("connected agent: %d, want 409", rec.Code)
	}
	if rec := call(mux, http.MethodDelete, "/api/agents/nobody", admin); rec.Code != http.StatusNotFound {
		t.Errorf("unknown agent: %d, want 404", rec.Code)
	}

	rec := call(mux, http.MethodDelete, "/api/agents/agent-1", admin)
	if rec.Code != http.StatusOK {
		t.Fatalf("disconnected agent: %d (%s)", rec.Code, rec.Body.String())
	}
	if res := decode[AgentDeleted](t, rec); !res.Config || res.ChargerLinks != 1 {
		t.Errorf("result %+v, want config and one charger link removed", res)
	}

	if _, ok := listAgents(t, mux, operator)["agent-1"]; ok {
		t.Error("deleted agent still in /api/agents")
	}
	sites := svcGet(svc, svcPrefix+"sites", "Bearer "+testServiceToken)
	if strings.Contains(sites.Body.String(), "agent-1") {
		t.Errorf("deleted agent still in the service API sites: %s", sites.Body.String())
	}
	if _, ok := srv.configs.Get("agent-1"); ok {
		t.Error("config kept")
	}
	if links := srv.chargerLinks.List(); len(links) != 0 {
		t.Errorf("charger links kept: %+v", links)
	}

	events, err := srv.db.QueryEvents("agent-1", time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].Kind != eventAgentDeleted || events[0].Detail != "u" || events[0].EndedAt == nil {
		t.Errorf("events %+v, want one closed agent_deleted by u", events)
	}
}

func TestUIGetsOfflineUpdateOnDisconnect(t *testing.T) {
	srv, mux, operator, _ := accessServer(t)
	ac := connectFakeAgent(srv, "agent-2", time.Now())
	ts := httptest.NewServer(mux)
	defer ts.Close()
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(ts.URL, "http")+"/api/ui?token="+url.QueryEscape(operator), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	var first struct{ Type string }
	if err := conn.ReadJSON(&first); err != nil || first.Type != "agents.snapshot" {
		t.Fatalf("first message %q, %v", first.Type, err)
	}

	srv.unregisterAgent(ac)
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	var msg struct {
		Type  string       `json:"type"`
		Agent AgentSummary `json:"agent"`
	}
	if err := conn.ReadJSON(&msg); err != nil {
		t.Fatal(err)
	}
	if msg.Type != "agent.summary" || msg.Agent.Agent.ID != "agent-2" || msg.Agent.Connected {
		t.Errorf("got %s %+v, want agent.summary for agent-2 with connected=false", msg.Type, msg.Agent)
	}
}
