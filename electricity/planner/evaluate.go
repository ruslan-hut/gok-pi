package planner

import (
	"errors"
	"math"
)

// EvalRequest is one past day on actual load, PV and prices.
type EvalRequest struct {
	Site Site
	// Hours carry the actuals; GridCharge marks the night window, which
	// bounds the optimum's grid charging as it bounds the recommendation.
	Hours       []Hour
	StartSocKWh float64 // actual SoC at the start of the day
	Policy      *Policy // the recommendation for the day, nil if there was none
}

// Evaluation compares what the day could have cost under each strategy, all
// simulated from the same start on the same actuals.
type Evaluation struct {
	RefPriceEurKWh float64   `json:"ref_price_eur_kwh"`
	LoadKWh        float64   `json:"load_kwh"`
	PVKWh          float64   `json:"pv_kwh"`
	Self           Scenario  `json:"self"`
	Recommended    *Scenario `json:"recommended,omitempty"`
	// Optimal is the perfect-foresight plan: the lower bound, not reachable.
	Optimal Scenario `json:"optimal"`
}

// Evaluate simulates plain self-consumption, the recommendation and the
// perfect-foresight optimum on the day's actuals. The optimum values the SoC
// left at the end at the day's mean price, the same correction AdjustedEur
// applies to every scenario, so their adjusted costs compare directly.
func Evaluate(req EvalRequest) (Evaluation, error) {
	s := req.Site
	if err := s.Validate(); err != nil {
		return Evaluation{}, err
	}
	if len(req.Hours) == 0 {
		return Evaluation{}, errors.New("no hours to evaluate")
	}
	start := math.Min(math.Max(req.StartSocKWh, s.SocMinKWh), s.SocMaxKWh)

	var ev Evaluation
	var buy float64
	for _, h := range req.Hours {
		buy += h.BuyEurKWh
		ev.LoadKWh += h.LoadKW
		ev.PVKWh += h.PVKW
	}
	ref := buy / float64(len(req.Hours))
	ev.RefPriceEurKWh = ref

	selfT, _ := s.SimulateSelf(req.Hours, start)
	ev.Self = newScenario(selfT, s, ref)
	if req.Policy != nil {
		recT, _ := s.SimulatePolicy(req.Hours, start, *req.Policy)
		sc := newScenario(recT, s, ref)
		ev.Recommended = &sc
	}
	plan := s.Solve(req.Hours, func(soc float64) float64 { return -(soc - start) * s.EtaDischarge * ref })
	optT, _ := plan.Run(req.Hours, start)
	ev.Optimal = newScenario(optT, s, ref)
	return ev, nil
}
