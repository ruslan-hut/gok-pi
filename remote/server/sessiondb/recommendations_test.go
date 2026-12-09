package sessiondb

import (
	"database/sql"
	"encoding/json"
	"testing"
)

func TestRecommendationRoundTrip(t *testing.T) {
	store := historyStore(t)

	got, err := store.GetRecommendation("agent-1", "BAT-001", "2026-12-10")
	if err != nil || got != nil {
		t.Fatalf("empty store: %+v, %v", got, err)
	}

	rec := SiteRecommendation{
		AgentID: "agent-1", BatteryName: "BAT-001", Date: "2026-12-10", ComputedAt: "2026-12-09T19:00:00Z",
		Summary: "Ночью не заряжать из сети", HoldHours: 3, ExpectedEur: 12.5, SelfEur: 13,
		Payload: json.RawMessage(`{"a":1}`),
	}
	if err := store.UpsertRecommendation(rec); err != nil {
		t.Fatal(err)
	}
	rec.ComputedAt = "2026-12-09T20:00:00Z"
	rec.Payload = json.RawMessage(`{"a":2}`)
	if err := store.UpsertRecommendation(rec); err != nil {
		t.Fatal(err)
	}
	got, err = store.GetRecommendation("agent-1", "BAT-001", "2026-12-10")
	if err != nil || got == nil {
		t.Fatalf("get: %+v, %v", got, err)
	}
	if got.ComputedAt != rec.ComputedAt || string(got.Payload) != `{"a":2}` || got.HoldHours != 3 || got.Summary != rec.Summary {
		t.Errorf("got %+v", got)
	}
}

func TestEvaluationsList(t *testing.T) {
	store := historyStore(t)
	for _, d := range []string{"2026-12-01", "2026-12-02", "2026-12-03"} {
		e := SiteEvaluation{AgentID: "agent-1", BatteryName: "BAT-001", Date: d, ComputedAt: d + "T01:00:00Z",
			ActualEur: 10, SelfEur: 11, OptimalEur: 8, Coverage: 1, Payload: json.RawMessage(`{}`)}
		if d == "2026-12-02" {
			e.RecommendedEur = sql.NullFloat64{Float64: 9.5, Valid: true}
		}
		if err := store.UpsertEvaluation(e); err != nil {
			t.Fatal(err)
		}
	}
	list, err := store.ListEvaluations("agent-1", "BAT-001", "2026-12-02", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].Date != "2026-12-03" || list[1].Date != "2026-12-02" {
		t.Fatalf("list = %+v", list)
	}
	raw, _ := json.Marshal(list)
	var back []map[string]any
	_ = json.Unmarshal(raw, &back)
	if back[0]["recommended_eur"] != nil || back[1]["recommended_eur"] != 9.5 {
		t.Errorf("recommended_eur json: %s", raw)
	}
	if ok, _ := store.HasEvaluation("agent-1", "BAT-001", "2026-12-01"); !ok {
		t.Error("HasEvaluation false for a stored day")
	}
}
