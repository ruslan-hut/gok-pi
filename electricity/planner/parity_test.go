package planner

import (
	"encoding/csv"
	"encoding/json"
	"math"
	"os"
	"strconv"
	"testing"
	"time"

	"gok-pi/electricity/pvforecast"
	"gok-pi/electricity/tariff"
)

// The fixture is synthetic (testdata/hourly.csv: 3 December and 2 August days)
// and testdata/expected.json is what the Python reference model (model.py,
// P-179) computes on it: run_self, run_optimal and V[0] of solve. The model's
// constants were replaced with the neutral parameters below before running it;
// they describe no real site or contract.

// refSite holds the parameters the reference was run with.
func refSite(wear, aux float64) Site {
	return Site{
		SocMinKWh: 0.05 * 400, SocMaxKWh: 400,
		MaxChargeKW: 250, MaxDischargeKW: 250,
		EtaCharge: 0.95, EtaDischarge: 0.95,
		GridCapKW: 100, OverCapPenaltyEurKWh: 1,
		MaxGridChargeKW: 250, GridChargeAuxKW: aux,
		WearEurKWh: wear, StepKWh: 10,
	}
}

var refKPV = [13]float64{0, 30, 33, 36, 40, 40, 40, 40, 41, 40, 38, 32, 30}

type refTotals struct {
	Cost, Imp, Exp, Dis, Gch, Deg, Over float64
}

type refExpected struct {
	StartSoc float64 `json:"start_soc"`
	Buy      []float64
	PV       []float64
	Cases    []struct {
		CDeg    float64            `json:"c_deg"`
		Aux     float64            `json:"aux"`
		Self    refTotals          `json:"self"`
		Optimal refTotals          `json:"optimal"`
		V0      map[string]float64 `json:"v0"`
	}
}

func loadFixture(t *testing.T) ([]Hour, refExpected) {
	t.Helper()
	f, err := os.Open("testdata/hourly.csv")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	recs, err := csv.NewReader(f).ReadAll()
	if err != nil {
		t.Fatal(err)
	}

	madrid, _ := time.LoadLocation("Europe/Madrid")
	cal, err := tariff.NewCalendar([]string{"01-01", "01-06", "05-01", "08-15", "10-12", "11-01", "12-06", "12-08", "12-25"})
	if err != nil {
		t.Fatal(err)
	}
	price := tariff.Indexed{K: 1.02, AdderEurMWh: 12, Loss: 0.1, Tax: 1.05,
		ATR: [6]float64{0.03, 0.02, 0.012, 0.008, 0.004, 0.002}}

	var hours []Hour
	for _, r := range recs[1:] {
		start, err := time.Parse(time.RFC3339, r[0])
		if err != nil {
			t.Fatal(err)
		}
		load, _ := strconv.ParseFloat(r[1], 64)
		gti, _ := strconv.ParseFloat(r[2], 64)
		spot, _ := strconv.ParseFloat(r[3], 64)
		local := start.In(madrid)
		hours = append(hours, Hour{
			Start:      start.UTC(),
			BuyEurKWh:  price.Buy(spot, cal.Period(local)),
			LoadKW:     load,
			PVKW:       pvforecast.PowerKW(gti, refKPV[local.Month()], 40),
			GridCharge: true,
		})
	}

	raw, err := os.ReadFile("testdata/expected.json")
	if err != nil {
		t.Fatal(err)
	}
	var exp refExpected
	if err := json.Unmarshal(raw, &exp); err != nil {
		t.Fatal(err)
	}
	return hours, exp
}

func near(a, b, tol float64) bool { return math.Abs(a-b) <= tol*math.Max(1, math.Abs(b)) }

func TestParityInputs(t *testing.T) {
	hours, exp := loadFixture(t)
	if len(hours) != len(exp.Buy) {
		t.Fatalf("%d hours, reference has %d", len(hours), len(exp.Buy))
	}
	for i, h := range hours {
		if !near(h.BuyEurKWh, exp.Buy[i], 1e-12) || !near(h.PVKW, exp.PV[i], 1e-12) {
			t.Fatalf("hour %d (%v): buy %v pv %v, reference %v %v", i, h.Start, h.BuyEurKWh, h.PVKW, exp.Buy[i], exp.PV[i])
		}
	}
}

func TestParitySelfAndOptimal(t *testing.T) {
	hours, exp := loadFixture(t)
	if len(exp.Cases) != 4 {
		t.Fatalf("%d reference cases, want 4", len(exp.Cases))
	}
	for _, c := range exp.Cases {
		if len(c.V0) == 0 {
			t.Fatal("reference has no V0 values")
		}
		site := refSite(c.CDeg, c.Aux)

		self, _ := site.SimulateSelf(hours, exp.StartSoc)
		checkTotals(t, "self", c.CDeg, c.Aux, self, c.Self, 1e-9)

		plan := site.Solve(hours, nil)
		for k, want := range c.V0 {
			soc, _ := strconv.ParseFloat(k, 64)
			if got := plan.CostToGo(0, soc); !near(got, want, 1e-9) {
				t.Errorf("wear %v aux %v: V0(%v) = %v, reference %v", c.CDeg, c.Aux, soc, got, want)
			}
		}
		opt, _ := plan.Run(hours, exp.StartSoc)
		// Ties between equally good actions may break differently than in
		// Python's set order; the cost of the optimum cannot.
		if got, want := opt.EnergyEur+opt.WearEur, c.Optimal.Cost+c.Optimal.Deg; !near(got, want, 1e-6) {
			t.Errorf("wear %v aux %v: optimal %v €, reference %v €", c.CDeg, c.Aux, got, want)
		}
		checkTotals(t, "optimal", c.CDeg, c.Aux, opt, c.Optimal, 1e-3)
	}
}

func checkTotals(t *testing.T, name string, wear, aux float64, got Totals, want refTotals, tol float64) {
	t.Helper()
	pairs := []struct {
		field     string
		got, want float64
	}{
		{"energy €", got.EnergyEur, want.Cost},
		{"import", got.ImportKWh, want.Imp},
		{"export", got.ExportKWh, want.Exp},
		{"discharge", got.DischargeKWh, want.Dis},
		{"grid charge", got.GridChargeKWh, want.Gch},
		{"wear €", got.WearEur, want.Deg},
		{"over cap", got.OverCapKWh, want.Over},
	}
	for _, p := range pairs {
		if !near(p.got, p.want, tol) {
			t.Errorf("%s wear %v aux %v: %s = %v, reference %v", name, wear, aux, p.field, p.got, p.want)
		}
	}
}
