# Site recommendation (P-179)

A daily recommendation for one battery: whether to charge it from the grid
tonight and how far, and in which hours of tomorrow not to discharge it. The
day after, the control server records what the day actually cost next to what
plain self-consumption, the recommendation and a perfect-foresight plan would
have cost on the same data. Most of the value of a battery like this comes
from choosing *when* to spend the stored energy. Charging from the grid every
night to 100 % costs more than plain self-consumption on most days.

**Advice only.** Nothing is written to a battery, logger or meter. The control
server reads REE prices, an Open-Meteo forecast and its own telemetry history.
An operator applies the advice by hand, or not at all, while the record shows
whether automating it would pay.

## Data flow

```
REE apidatos (spot, series 600) ─┐
Open-Meteo forecast (GTI)       ─┼─▶ recommend.Service ──▶ session DB
telemetry_history (minutes)     ─┘        │                  site_recommendations
                                          │                  site_evaluations
                                          ▼
                    GET/POST /api/recommendation, /evaluations ──▶ UI card
```

| Step | When (site time) | What |
|---|---|---|
| Recommendation | From `compute_hour` (default 20:00), retried every 15 min until stored | Tomorrow, from prices, PV forecast, load forecast and the SoC projected to midnight |
| On demand | `POST /api/recommendation` | Any date whose prices are out: tomorrow from ~13:00 CET today |
| Evaluation | From `evaluate_hour` (default 01:00) | Yesterday, and any of the last 7 days that has a recommendation but no evaluation |

## Model

Hourly. Energy in an hour equals mean power, so kW and kWh are interchangeable.
The 15-minute import peaks the meter bills are invisible at this resolution:
the evsys dynamic limit keeps them (`GET /api/site-power`, see
[evsys-integration.md](evsys-integration.md)). The model treats the import cap
only as an hourly limit and penalises the plan above it.

Battery exchange `b` is measured on the AC side, `+` discharge, `−` charge.

| Quantity | Formula |
|---|---|
| SoC after charging `−b` | `soc + (−b) × η_charge` |
| SoC after discharging `b` | `soc − b / η_discharge` |
| Grid | `load − PV − b` (+ import, − export) |
| Grid charge | `max(0, −b − PV surplus)`; allowed only in the night window, up to `grid.max_charge_kw` |
| Hour cost | `import × buy + discharge × wear − export × export_value`; `import` includes `charge_aux_kw` in any hour with grid charge |
| Plan only | `+ max(0, import − import_cap) × over_cap_penalty` |

**Buy price** (indexed contract, 3.0TD access tariff):

```
buy €/kWh = tax × (k × (spot €/MWh + adder) × (1 + loss) / 1000 + atr[period])
```

Spot is the OMIE day-ahead price for the peninsula from REE
(`precios-mercados-tiempo-real`, series 600, quarter-hours averaged to hours).
Periods follow Circular CNMC 3/2020: weekdays 00–08 are P6; 09–14 and 18–22
peak; 08–09, 14–18 and 22–24 flat. Peak and flat map to P1/P2 (Jan, Feb, Jul,
Dec), P2/P3 (Mar, Nov), P3/P4 (Jun, Aug, Sep), P4/P5 (Apr, May, Oct).
Weekends and configured holidays are P6 all day (`electricity/tariff`).

**PV**: Open-Meteo forecast, hourly `global_tilted_irradiance` for the
configured tilt and azimuth, in UTC. Open-Meteo stamps radiation with the end
of the hour it averages, so the value at 13:00 is used for 12:00–13:00.
`PV kW = kw_per_kwm2[month] × GTI / 1000`, capped at `ac_cap_kw`. The monthly
coefficient absorbs module area, efficiency, temperature and shading.
Calibrate it from measured production. Day-to-day error is large: local cloud
is not in the forecast.

**Load**: from the server's own minute history (`consumption_avg_w`, 90-day
retention). For each local hour of the day, take that hour on each of the last
`lookback_days` days of the same day type (workday, or weekend/holiday) and
compute the mean and the `quantile`. An hour needs ≥ 30 minutes of data to
count; an hour with no same-type data falls back to all days. The plan uses
the mean (`plan_with: mean`) or the quantile. Both daily totals are reported.
Individual EV sessions are random, so only the daily volume is really
predictable.

**Starting SoC**: for a future day, the latest SoC (≤ 30 min old) carried to
midnight by simulating self-consumption on the load and PV forecasts. For a
day already started, the SoC measured at its midnight. With no telemetry, the
middle of the SoC range (`start_soc_source: assumed`).

### The plan

A dynamic program over SoC, a port of `solve` / `best_action` of the P-179
reference model (`model.py`, kept with the analysis outside this repository):

- SoC nodes every `step_kwh` from SoC min; the cost-to-go is linear between nodes;
- actions from each node: none, exactly covering the deficit (or absorbing the
  PV surplus), and every move onto a node within the power and grid-charge limits;
- horizon: the day plus `lookahead_hours` (default 12) so it does not empty the
  battery at midnight. Look-ahead prices repeat the day's same local hour unless
  the next day is already published. Terminal value 0.

On the same hourly inputs the Go port reproduces the reference model's
self-consumption run, optimal run and cost-to-go
(`electricity/planner/parity_test.go`; fixture generated with `model.py`).

### From plan to advice

| Advice | Rule |
|---|---|
| Night grid charge | The plan's grid charge in the day's night window, if ≥ 5 kWh. The target SoC is the plan's SoC after the last charging hour, never above `SoC min + day deficit / η_discharge`. The effective night price is `night buy × (1 + aux / power) / (η_c × η_d) + wear`. Charge only if it is below the mean price of the hours the battery covers afterwards. Window: from the plan's first charging hour, at `grid.max_charge_kw`, for `grid kWh / power` |
| Hold hours | Hours with a forecast deficit in which the battery has energy, yet the plan imports instead of discharging (beyond what the import cap forces) |
| Threshold | Per hour: the plan's value of one stored kWh `/ η_discharge + wear`. Spending the battery pays above it |

The advice as a policy: charge in the window until the target, don't discharge
in hold hours (except to keep the import under the cap), self-consumption
otherwise. Its cost is simulated on the forecasts next to plain self-consumption.

### Comparing costs

A run that ends the day with more energy in the battery has not "saved" that
energy for free. Every cost compared (recommendation, self-consumption, plan,
actual, optimum) is therefore **adjusted**:

```
adjusted = energy + wear − export credit − (SoC_end − SoC_start) × η_discharge × mean day buy price
```

The perfect-foresight optimum uses the same value as its terminal condition,
so its adjusted cost is the lower bound of the others.

### Evaluation

For a finished day, from the minute history (≥ 50 % of the day's minutes):

| Column | Meaning |
|---|---|
| `actual_eur` | Metered import (minute by minute, so an hour's export does not net its import) × the day's buy prices, plus wear on measured discharge, adjusted with the measured SoC at both midnights |
| `self_eur` | Plain self-consumption simulated on actual load and PV from the measured starting SoC |
| `recommended_eur` | Following the stored recommendation's policy on the same actuals; null without one |
| `optimal_eur` | The plan on actuals (perfect foresight), grid charge only in the night window |
| `coverage` | Share of the day's minutes with telemetry; missing hours count as zero load and PV |

Prices come from the stored recommendation, otherwise from REE. Load is the
telemetry `ConsumptionW`. On the Huawei site it is derived from PV, battery
and meter, see [huawei-integration.md](huawei-integration.md).

## Configuration

Control server config (`/etc/gok-cs/config.yml`), list `recommendations`. One
entry per agent and battery, disabled by default. An enabled entry is
validated at startup: any error disables all recommendations and is logged.
Real values (location, contract) go into the server's config only, never into
the repository. Example with placeholders: `deploy/gok-cs.config.example`.
The deploy workflow rewrites that file on every push: put the whole
`recommendations:` block into the repository secret `GOK_RECOMMENDATIONS`, and
the workflow appends it to the generated config.

| Key | Default | Meaning |
|---|---|---|
| `enabled` | false | |
| `agent_id`, `battery` | required | Agent id and battery name as in the agent config |
| `timezone` | Europe/Madrid | Site time: dates, hours, periods |
| `compute_hour` | 20 | Local hour from which tomorrow is computed |
| `evaluate_hour` | 1 | Local hour from which the past day is evaluated |
| `lookahead_hours` | 12 | 0–24 |
| `battery_model.capacity_kwh` | required | Energy at 100 % |
| `battery_model.soc_min_pct`, `soc_max_pct` | 5, 100 | Operating range |
| `battery_model.max_charge_kw`, `max_discharge_kw` | required | AC power limits |
| `battery_model.eta_charge`, `eta_discharge` | 0.95, 0.95 | One-way efficiencies |
| `battery_model.wear_eur_kwh` | 0 | Wear per kWh discharged |
| `grid.import_cap_kw` | required | Hourly import cap of the plan |
| `grid.max_charge_kw` | 0 | Grid charging power; 0 = never charge from the grid |
| `grid.night_start_hour`, `night_end_hour` | 0, 7 | Night window, local `[start, end)` |
| `grid.charge_aux_kw` | 0 | Extra site load in any hour with grid charging (observed quirk) |
| `grid.export_eur_kwh` | 0 | Value of exported energy |
| `pv.latitude`, `longitude` | required with PV | |
| `pv.tilt`, `azimuth` | 0, 0 | Degrees; azimuth 0 south, −90 east, 90 west |
| `pv.ac_cap_kw` | required with PV | Inverter AC limit |
| `pv.kw_per_kwm2` | empty = no PV | 12 values, January–December |
| `price.k`, `adder_eur_mwh`, `loss`, `tax` | 1, 0, 0, 1 | Formula above |
| `price.atr_eur_kwh` | required | 6 values, P1..P6 |
| `price.holidays` | none | `MM-DD` every year or `YYYY-MM-DD` once (movable feasts); P6 and weekend load pattern |
| `load.lookback_days` | 28 | 1–90 |
| `load.quantile` | 0.8 | (0, 1] |
| `load.plan_with` | mean | `mean` or `quantile` |
| `step_kwh` | 10 | SoC node spacing of the plan |
| `over_cap_penalty_eur_kwh` | 1 | Plan penalty above the import cap, not a price |

## API

All require login (`X-Auth-Token`): the payload carries the site's costs.

| Request | Answer |
|---|---|
| `GET /api/recommendation?agent_id=&battery=&date=` | `{"date", "recommendation": null \| {...}}`; date defaults to tomorrow (site time) |
| `POST /api/recommendation?agent_id=&battery=&date=` | Computes now and stores. `409` while the day's prices are not published |
| `GET /api/recommendation/evaluations?agent_id=&battery=&from=&to=` | `{"evaluations": [...]}`, newest first, local dates inclusive, default the last 30 days |
| `GET /api/recommendation/sites` | `{"sites": [{agent_id, battery, timezone, tomorrow}]}` |

`404` for a battery without an enabled recommendation, `400` for a bad date.
`recommendation.payload` holds the summary, inputs, night charge, hold windows,
policy, the three scenarios and one row per hour (spot, buy, period, load mean
and quantile, PV, planned SoC, battery and grid energy, threshold, hold, charge).

## Code map

| Package | Role |
|---|---|
| `electricity/redata` | `FetchSpotPrices`: series 600 averaged to hours; `ErrNoData` before publication |
| `electricity/tariff` | 3.0TD calendar and the indexed price formula |
| `electricity/pvforecast` | Open-Meteo client (20 s timeout, 3 attempts on 5xx/429) and `PowerKW` |
| `electricity/planner` | Pure model: self-consumption and policy simulations, the dynamic program, `Recommend`, `Evaluate` |
| `remote/server/recommend` | Config and validation, load forecast, compute, evaluate, scheduler |
| `remote/server/sessiondb/recommendations.go` | `site_recommendations`, `site_evaluations` |
| `remote/server/recommendation.go` | HTTP handlers |
| `web/ui/src/app/features/device/monitor/recommendation.ts` | Card on the Monitor tab |

## Limits and open points

- Hourly model; intra-hour shape of EV sessions and 15-minute peaks are not modelled.
- The price formula and the ATR values are the owner's estimate until checked
  against an invoice. Wear per kWh is unknown; the default is 0.
- Hold advice assumes the battery can be told to stand still in those hours.
  On the Huawei logger that means TOU periods or option B of
  [huawei-integration.md](huawei-integration.md#handing-over-control); whether
  empty TOU hours idle the battery is still open.
- The starting SoC assumes self-consumption until midnight; a TOU schedule on
  the logger is not known to the model.
- Not done: email delivery of the recommendation (the email reports could add
  it), writes of any kind.
