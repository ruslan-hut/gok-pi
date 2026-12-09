package planner

import "math"

// gridChargeEps is the smallest grid charge that counts as charging from the
// grid (and so brings the aux load with it).
const gridChargeEps = 1e-6

// Plan is the backward pass of the dynamic program: the cost-to-go V[t] on
// the SoC nodes for t = 0..T. Between nodes V is interpolated linearly.
type Plan struct {
	site  Site
	nodes []float64
	v     [][]float64
}

// nodes are SocMin + i × Step for i = 0..round((SocMax − SocMin) / Step). As in
// the reference model the last node may sit up to half a step above SocMax; it
// is never reached, it only closes the interpolation.
func (s Site) nodes() []float64 {
	n := int(math.Round((s.SocMaxKWh-s.SocMinKWh)/s.StepKWh)) + 1
	out := make([]float64, n)
	for i := range out {
		out[i] = s.SocMinKWh + float64(i)*s.StepKWh
	}
	return out
}

func (s Site) interp(v []float64, soc float64) float64 {
	x := (soc - s.SocMinKWh) / s.StepKWh
	i := min(max(int(x), 0), len(v)-2) // int truncates towards zero, as Python's int()
	f := min(max(x-float64(i), 0), 1)
	return v[i]*(1-f) + v[i+1]*f
}

func (s Site) nextSoc(soc, b float64) float64 {
	if b > 0 {
		return soc - b/s.EtaDischarge
	}
	return soc - b*s.EtaCharge
}

// limits returns the strongest charge (lo, negative) and discharge (hi) the
// battery can do in the hour from soc. Charging beyond the PV surplus comes
// from the grid, which only hours with GridCharge allow.
func (s Site) limits(h Hour, soc float64) (lo, hi float64) {
	lo = math.Max(-s.MaxChargeKW, -(s.SocMaxKWh-soc)/s.EtaCharge)
	surplus := math.Max(0, -h.net())
	gridCharge := 0.0
	if h.GridCharge {
		gridCharge = s.MaxGridChargeKW
	}
	lo = math.Max(lo, -(surplus + gridCharge))
	hi = math.Min(s.MaxDischargeKW, (soc-s.SocMinKWh)*s.EtaDischarge)
	return lo, hi
}

// candidates are the exchanges tried from soc: none, exactly covering the
// deficit or absorbing the surplus (within limits), and every move onto a SoC
// node within limits. Order matters only for ties, which go to the first.
func (s Site) candidates(h Hour, soc float64, nodes []float64, buf []float64) []float64 {
	lo, hi := s.limits(h, soc)
	out := append(buf[:0], 0, math.Max(lo, math.Min(hi, h.net())))
	for _, n := range nodes {
		d := soc - n
		var b float64
		if d > 0 {
			b = d * s.EtaDischarge
		} else {
			b = d / s.EtaCharge
		}
		if b >= lo-1e-9 && b <= hi+1e-9 {
			out = append(out, b)
		}
	}
	return out
}

// hourCost is the cost of one hour with exchange b, including the over-cap
// penalty the plan uses to stay under the grid cap.
func (s Site) hourCost(h Hour, b float64) float64 {
	net := h.net()
	grid := net - b
	gch := math.Max(0, -b-math.Max(0, -net))
	imp := math.Max(grid, 0)
	if gch > gridChargeEps {
		imp += s.GridChargeAuxKW
	}
	over := math.Max(imp-s.GridCapKW, 0)
	return imp*h.BuyEurKWh + math.Max(b, 0)*s.WearEurKWh + over*s.OverCapPenaltyEurKWh - math.Max(-grid, 0)*s.ExportEurKWh
}

func (s Site) bestAction(h Hour, soc float64, vNext []float64, nodes []float64, buf []float64) (float64, float64) {
	best, bestB := math.Inf(1), 0.0
	for _, b := range s.candidates(h, soc, nodes, buf) {
		c := s.hourCost(h, b) + s.interp(vNext, s.nextSoc(soc, b))
		if c < best {
			best, bestB = c, b
		}
	}
	return best, bestB
}

// Solve runs the backward pass over hours. terminal values the SoC left at the
// end (nil = worthless, as in the reference model).
func (s Site) Solve(hours []Hour, terminal func(socKWh float64) float64) *Plan {
	nodes := s.nodes()
	T := len(hours)
	v := make([][]float64, T+1)
	v[T] = make([]float64, len(nodes))
	if terminal != nil {
		for i, n := range nodes {
			v[T][i] = terminal(n)
		}
	}
	buf := make([]float64, 0, len(nodes)+2)
	for t := T - 1; t >= 0; t-- {
		v[t] = make([]float64, len(nodes))
		for i, n := range nodes {
			v[t][i], _ = s.bestAction(hours[t], n, v[t+1], nodes, buf)
		}
	}
	return &Plan{site: s, nodes: nodes, v: v}
}

// Hours is the plan's horizon.
func (p *Plan) Hours() int { return len(p.v) - 1 }

// CostToGo is V[t] at soc.
func (p *Plan) CostToGo(t int, soc float64) float64 { return p.site.interp(p.v[t], soc) }

// StoredValue is what one more kWh in the battery is worth at the start of
// hour t, in € per kWh stored: the slope of the cost-to-go around soc.
func (p *Plan) StoredValue(t int, soc float64) float64 {
	s := p.site
	lo := math.Max(s.SocMinKWh, soc-s.StepKWh/2)
	hi := math.Min(s.SocMaxKWh, soc+s.StepKWh/2)
	if hi-lo < 1e-9 {
		return 0
	}
	return (s.interp(p.v[t], lo) - s.interp(p.v[t], hi)) / (hi - lo)
}

// Run executes the plan hour by hour on hours (the plan's own inputs, or the
// actuals when the plan was made on a forecast): each hour takes the best
// action against V[t+1] given what actually happens in it. hours may be
// shorter than the plan's horizon.
func (p *Plan) Run(hours []Hour, startSoc float64) (Totals, []Step) {
	s := p.site
	t := Totals{StartSocKWh: startSoc}
	steps := make([]Step, 0, len(hours))
	soc := startSoc
	buf := make([]float64, 0, len(p.nodes)+2)
	for i, h := range hours {
		if i >= p.Hours() {
			break
		}
		_, b := s.bestAction(h, soc, p.v[i+1], p.nodes, buf)
		net := h.net()
		gch := math.Max(0, -b-math.Max(0, -net))
		if gch <= gridChargeEps {
			gch = 0
		}
		cost := s.account(&t, h, net-b, math.Max(b, 0), gch)
		steps = append(steps, Step{Start: h.Start, SocStartKWh: soc, BatteryKWh: b, GridKWh: net - b, GridChargeKWh: gch, CostEur: cost})
		soc = s.nextSoc(soc, b)
	}
	t.EndSocKWh = soc
	return t, steps
}
