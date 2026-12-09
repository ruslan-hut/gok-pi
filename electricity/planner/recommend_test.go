package planner

import (
	"strings"
	"testing"
	"time"
)

var madrid, _ = time.LoadLocation("Europe/Madrid")

func testSite() Site {
	return Site{
		SocMinKWh: 20, SocMaxKWh: 400,
		MaxChargeKW: 250, MaxDischargeKW: 250,
		EtaCharge: 0.95, EtaDischarge: 0.95,
		GridCapKW: 100, OverCapPenaltyEurKWh: 1,
		MaxGridChargeKW: 60, WearEurKWh: 0.01, StepKWh: 10,
	}
}

// day builds the local day's hours from per-local-hour functions, plus extra
// look-ahead hours that repeat the day.
func day(date time.Time, extra int, buy, load, pv func(h int) float64) ([]Hour, int) {
	start := time.Date(date.Year(), date.Month(), date.Day(), 0, 0, 0, 0, madrid)
	end := start.AddDate(0, 0, 1)
	var hours []Hour
	n := 0
	for t := start; t.Before(end.Add(time.Duration(extra) * time.Hour)); t = t.Add(time.Hour) {
		h := t.In(madrid).Hour()
		hours = append(hours, Hour{Start: t.UTC(), BuyEurKWh: buy(h), LoadKW: load(h), PVKW: pv(h), GridCharge: h < 7})
		if t.Before(end) {
			n++
		}
	}
	return hours, n
}

func TestRecommendSummerHoldsMidday(t *testing.T) {
	// August-like: grid nearly free at midday, dear in the evening and morning,
	// the night dear too. PV is short of the midday load (an EV charging), and
	// the battery can cover the rest of the day but not the midday as well.
	hours, n := day(time.Date(2026, 8, 10, 0, 0, 0, 0, madrid), 12,
		func(h int) float64 {
			switch {
			case h >= 11 && h < 17:
				return 0.05
			case h < 7:
				return 0.24
			default:
				return 0.26
			}
		},
		func(h int) float64 {
			switch {
			case h >= 11 && h < 17:
				return 40
			case h >= 8 && h < 22:
				return 25
			}
			return 5
		},
		func(h int) float64 {
			if h >= 9 && h < 18 {
				return 25
			}
			return 0
		})

	adv, err := Recommend(Request{Site: testSite(), Location: madrid, Hours: hours, DayHours: n, StartSocKWh: 250, CapacityKWh: 400})
	if err != nil {
		t.Fatal(err)
	}
	if adv.NightCharge.Charge {
		t.Errorf("night charge recommended at a dear night: %+v", adv.NightCharge)
	}
	if len(adv.Hold) != 1 {
		t.Fatalf("hold windows = %+v, want one", adv.Hold)
	}
	from, until := adv.Hold[0].From.In(madrid).Hour(), adv.Hold[0].Until.In(madrid).Hour()
	if from != 11 || until != 17 {
		t.Errorf("hold %d–%d, want 11–17", from, until)
	}
	if adv.Recommended.AdjustedEur >= adv.Self.AdjustedEur {
		t.Errorf("recommendation %.2f € not cheaper than self %.2f €", adv.Recommended.AdjustedEur, adv.Self.AdjustedEur)
	}
	if got := adv.Summary[1]; got != "Не разряжать 11–17 (сеть 0,05 €/кВт·ч)" {
		t.Errorf("summary hold = %q", got)
	}
	if got := adv.Summary[0]; got != "Ночью не заряжать из сети" {
		t.Errorf("summary night = %q", got)
	}
	if len(adv.Hours) != 24 {
		t.Errorf("%d advice hours", len(adv.Hours))
	}
}

func TestRecommendWinterChargesToDeficit(t *testing.T) {
	// December-like: cheap night, dear day; little PV and a 200 kWh day deficit
	// in 08–20. The battery starts empty.
	hours, n := day(time.Date(2026, 12, 10, 0, 0, 0, 0, madrid), 12,
		func(h int) float64 {
			if h < 7 {
				return 0.08
			}
			return 0.20
		},
		func(h int) float64 {
			if h >= 8 && h < 18 {
				return 22
			}
			return 1
		},
		func(h int) float64 {
			if h >= 10 && h < 15 {
				return 5
			}
			return 0
		})

	adv, err := Recommend(Request{Site: testSite(), Location: madrid, Hours: hours, DayHours: n, StartSocKWh: 20, CapacityKWh: 400})
	if err != nil {
		t.Fatal(err)
	}
	nc := adv.NightCharge
	if !nc.Charge {
		t.Fatalf("no night charge: %+v", nc)
	}
	// Day deficit 08–24 is ~200 kWh plus 1 kW at night; the charge must cover
	// it, not fill the battery.
	if nc.TargetSocPct >= 99 || nc.TargetSocKWh < 20+150 {
		t.Errorf("target %.0f kWh (%.0f %%), deficit %.0f kWh", nc.TargetSocKWh, nc.TargetSocPct, nc.DeficitKWh)
	}
	if nc.TargetSocKWh > 20+nc.DeficitKWh/0.95+0.01 {
		t.Errorf("target %.1f kWh beyond the deficit %.1f kWh", nc.TargetSocKWh, nc.DeficitKWh)
	}
	if nc.EffectivePriceEurKWh >= nc.CoveredPriceEurKWh {
		t.Errorf("effective %.3f ≥ covered %.3f", nc.EffectivePriceEurKWh, nc.CoveredPriceEurKWh)
	}
	if nc.From.In(madrid).Hour() >= 7 || nc.Until.After(time.Date(2026, 12, 10, 7, 0, 0, 0, madrid)) {
		t.Errorf("charge %v–%v outside the night window", nc.From, nc.Until)
	}
	if !strings.HasPrefix(adv.Summary[0], "Зарядить из сети до ") || !strings.Contains(adv.Summary[0], "60 кВт") {
		t.Errorf("summary night = %q", adv.Summary[0])
	}
	if adv.Recommended.AdjustedEur >= adv.Self.AdjustedEur {
		t.Errorf("recommendation %.2f € not cheaper than self %.2f €", adv.Recommended.AdjustedEur, adv.Self.AdjustedEur)
	}
	t.Logf("summary: %s", strings.Join(adv.Summary, " | "))
}

func TestRecommendNoChargeWhenNightNotCheaper(t *testing.T) {
	hours, n := day(time.Date(2026, 12, 10, 0, 0, 0, 0, madrid), 12,
		func(h int) float64 { return 0.15 },
		func(h int) float64 { return 20 },
		func(h int) float64 { return 0 })
	adv, err := Recommend(Request{Site: testSite(), Location: madrid, Hours: hours, DayHours: n, StartSocKWh: 20, CapacityKWh: 400})
	if err != nil {
		t.Fatal(err)
	}
	if adv.NightCharge.Charge {
		t.Errorf("charge at a flat price: %+v", adv.NightCharge)
	}
	if len(adv.Hold) != 0 {
		t.Errorf("hold at an empty battery: %+v", adv.Hold)
	}
}

func TestRecommendDSTDay(t *testing.T) {
	hours, n := day(time.Date(2026, 10, 25, 0, 0, 0, 0, madrid), 12,
		func(h int) float64 { return 0.1 }, func(h int) float64 { return 5 }, func(h int) float64 { return 0 })
	if n != 25 {
		t.Fatalf("day has %d hours, want 25", n)
	}
	adv, err := Recommend(Request{Site: testSite(), Location: madrid, Hours: hours, DayHours: n, StartSocKWh: 200, CapacityKWh: 400})
	if err != nil {
		t.Fatal(err)
	}
	if len(adv.Hours) != 25 {
		t.Errorf("%d advice hours", len(adv.Hours))
	}
}

func TestEvaluateOrdersScenarios(t *testing.T) {
	hours, n := day(time.Date(2026, 8, 10, 0, 0, 0, 0, madrid), 0,
		func(h int) float64 {
			if h >= 11 && h < 17 {
				return 0.05
			}
			return 0.25
		},
		func(h int) float64 { return 20 },
		func(h int) float64 {
			if h >= 9 && h < 18 {
				return 10
			}
			return 0
		})
	// The battery runs out late in the evening; holding it at 12–14 local
	// moves 20 kWh from 0.05 €/kWh hours to 0.25 €/kWh ones.
	p := Policy{Hold: []time.Time{hours[12].Start, hours[13].Start}}
	ev, err := Evaluate(EvalRequest{Site: testSite(), Hours: hours[:n], StartSocKWh: 400, Policy: &p})
	if err != nil {
		t.Fatal(err)
	}
	if ev.Recommended == nil {
		t.Fatal("no recommended scenario")
	}
	if ev.Optimal.AdjustedEur > ev.Self.AdjustedEur+1e-6 || ev.Optimal.AdjustedEur > ev.Recommended.AdjustedEur+1e-6 {
		t.Errorf("optimal %.3f above self %.3f or recommended %.3f", ev.Optimal.AdjustedEur, ev.Self.AdjustedEur, ev.Recommended.AdjustedEur)
	}
	if ev.Recommended.AdjustedEur >= ev.Self.AdjustedEur {
		t.Errorf("holding at 0.05 €/kWh did not pay: %.3f vs %.3f", ev.Recommended.AdjustedEur, ev.Self.AdjustedEur)
	}
}

func TestPolicyHoldKeepsGridCap(t *testing.T) {
	s := testSite()
	h := []Hour{{Start: time.Date(2026, 8, 10, 10, 0, 0, 0, time.UTC), BuyEurKWh: 0.05, LoadKW: 150}}
	tot, steps := s.SimulatePolicy(h, 200, Policy{Hold: []time.Time{h[0].Start}})
	if steps[0].GridKWh != 100 || tot.DischargeKWh != 50 {
		t.Errorf("held hour: grid %v, discharge %v; want 100 and 50", steps[0].GridKWh, tot.DischargeKWh)
	}
}

func TestNum(t *testing.T) {
	for _, c := range []struct {
		v    float64
		d    int
		want string
	}{{0.054, 2, "0,05"}, {-0.001, 2, "0,00"}, {61.6, 0, "62"}, {-1.5, 2, "-1,50"}} {
		if got := num(c.v, c.d); got != c.want {
			t.Errorf("num(%v, %d) = %q, want %q", c.v, c.d, got, c.want)
		}
	}
}
