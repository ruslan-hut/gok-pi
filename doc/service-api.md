# Service API for evsys-back

Read-only data of the gok sites for evsys-back (P-188, part of the single
monitoring centre, P-187). evsys-back is the staff's entry point (MCP and
console); the battery and PV data stay in gok-cs and evsys-back reads them here.
Nothing in this API changes a battery.

## Access

| | |
|---|---|
| Prefix | `/api/svc/v1/` |
| Method | `GET` only (anything else: 405) |
| Header | `Authorization: Token <service_token>` (a bare token also works) |
| Token | `service_token` in the controlserver config, env `GOK_SERVICE_TOKEN`, CI secret `GOK_SERVICE_TOKEN` |
| Not configured | every path answers 404 |
| Wrong or missing token | 401; the evsys webhook token (`charger_token`) is **not** accepted |
| `service_token` = `charger_token` | the server logs an error and keeps the API disabled (404) |
| Unknown site | 404 |

Responses carry `Cache-Control: no-store`.

## Conventions

- **Site** = one agent (`agent_id`). A site has one or more batteries.
- **Times** in responses are RFC 3339 in the site's timezone (`timezone`, the
  agent config's, Europe/Madrid when unset).
- **`from` / `to`** take RFC 3339 or a local date `YYYY-MM-DD` of the site. A date
  in `from` is that day's 00:00; a date in `to` includes the whole day. Only
  `from=D` means the one day D. No parameters: today so far.
  Yesterday: `?from=2026-12-08&to=2026-12-08`.
- **Signs**, as in `/api/site-power`: `battery_w` + discharge / − charge;
  `grid_import_w` + import / − export.
- **Units**: power W, energy kWh, SoC %.
- **Coverage** is the share of minutes in the range (up to now) that have
  telemetry, 0..1. Energy is **not** extrapolated over gaps: with coverage 0.9 the
  figures are the 90 % that was measured.
- **Site totals** add the batteries up. Each battery reports its own meter
  readings (PV, grid, load), so this is right when every battery sees its own
  part of the site. ELP has one "battery" that is the whole plant (SmartLogger).
  A site whose batteries share a meter would be counted twice: use the per-battery
  figures there.

## Endpoints

### `GET sites`

Every agent the server knows (config store or connected).

```json
{"sites": [{
  "agent_id": "…", "name": "Electrolinera Pedernoso", "timezone": "Europe/Madrid",
  "online": true, "telemetry_stalled": false, "last_seen": "…",
  "batteries": [{"name": "ess", "driver": "huawei", "enabled": true, "capacity_kwh": 430}],
  "evsys_location_ids": ["…"],
  "charger_links": [{"name": "elp", "enabled": true, "location_id": "…", "charge_point_ids": [], "battery": "ess"}]
}]}
```

`evsys_location_ids` (from the charger links) is how evsys-back maps its
locations to sites. `capacity_kwh` comes from the site's recommendation config
(`battery_model.capacity_kwh`), null when there is none. Battery URLs and tokens
are never returned. `GET sites/{agent}` returns one site.

### `GET sites/{agent}/now`

The latest frame per battery, from the same tracker as `/api/site-power`.

```json
{
  "agent_id": "…", "timezone": "Europe/Madrid", "online": true, "telemetry_stalled": false,
  "server_time": "…",
  "site": {"soc": 55, "battery_w": 5000, "pv_w": 8000, "grid_import_w": 2000, "load_w": 15000, "fresh": true},
  "batteries": [{"battery": "ess", "soc": 55, "dischargeable_kwh": 120, "battery_w": 5000, "pv_w": 8000,
                 "grid_import_w": 2000, "load_w": 15000, "mode": "auto", "status": "Connected",
                 "measured_at": "…", "fresh": true}],
  "alarms": [ /* active alarms, see below */ ]
}
```

`fresh` is false when the agent is offline, its telemetry stalled, the battery
unreachable or the frame older than 60 s. Measurements are null until the server
has a frame. Site `soc` is the plain mean of the batteries; site `fresh` needs
every battery fresh. A battery disabled in the agent config (status `Disabled`)
is listed but left out of the site figures.

### `GET sites/{agent}/series?from&to&bucket=15m|1h|1d`

Mean powers per interval (`bucket` defaults to `1h`).

```json
{"agent_id": "…", "timezone": "…", "bucket": "1h", "from": "…", "to": "…",
 "site": [{"start": "…", "end": "…", "pv_w": 0, "load_w": 2000, "battery_w": -3000,
           "grid_import_w": 4000, "soc_end": 40, "coverage": 1}],
 "batteries": [{"battery": "ess", "points": [ /* same shape */ ]}]}
```

- 15m and 1h intervals sit on the clock; a DST day has 92/100 quarters and 23/25
  hours. 1d intervals run from local midnight to local midnight (23 or 25 h).
- The first interval starts at `from` rounded down; the last ends at its natural
  end, after `to` if `to` is not on the grid.
- Powers are means over the minutes with data; null when an interval has none.
  `soc_end` is the SoC of the interval's last minute with data.
- At most 5000 intervals per request (400 otherwise).
- 15m and 1h need the minute history (90 days). 1d works over any range: old
  days come from the daily totals.

### `GET sites/{agent}/energy?from&to`

```json
{"agent_id": "…", "timezone": "…", "from": "…", "to": "…",
 "site": {"pv_kwh": 210.4, "load_kwh": 512.9, "import_kwh": 340.2, "export_kwh": 0,
          "charge_kwh": 180.0, "discharge_kwh": 171.3, "grid_charge_kwh": 120.5,
          "minutes": 1440, "expected_minutes": 1440, "coverage": 1, "daily_days": 0},
 "batteries": [{"battery": "ess", "...": "same fields", "soc_min": 12, "soc_max": 98, "soc_end": 40}]}
```

| Field | Meaning |
|---|---|
| `pv_kwh` | PV production |
| `load_kwh` | site load (the agent's consumption figure) |
| `import_kwh` / `export_kwh` | grid, split minute by minute (an hour that both imported and exported shows both) |
| `charge_kwh` / `discharge_kwh` | battery |
| `grid_charge_kwh` | part of the charge taken while the site imported: per minute, min(charge, import) |
| `minutes`, `expected_minutes`, `coverage` | minutes with data, minutes in the range up to now, their ratio; for the site, the lowest coverage among the batteries that have data or are enabled in the config (an enabled battery that sent nothing makes it 0) |
| `daily_days` | days answered from the daily totals instead of minutes |

Each minute bucket contributes its mean power / 60 Wh.

### `GET sites/{agent}/sessions?from&to&limit&offset`

Battery charge/discharge sessions that started in the range, with price and
cost, as in `/api/sessions`. `cost_eur` is signed: a discharge is positive
(income), a charge negative (expense). `summaries` sums them per battery.
Page with `limit` (default 100, max 500) and `offset`; `total` is the full count.
Sessions are kept one year.

### `GET sites/{agent}/alarms?from&to`

Alarms that overlap the range (started before `to`, not ended before `from`).

```json
{"alarms": [{"kind": "battery_unreachable", "battery": "ess", "detail": "Disconnected",
             "started_at": "…", "ended_at": null, "active": true},
            {"kind": "vendor_alarm", "battery": "ess", "detail": "24V Power Failure",
             "device": "SmartLogger", "code": "1115-1", "level": "major",
             "started_at": "…", "ended_at": "…", "active": false}]}
```

| Kind | Opened | Closed |
|---|---|---|
| `agent_offline` | the agent has been disconnected for 10 min (same moment as the email alert); `started_at` is the disconnect | the agent reconnects |
| `telemetry_stalled` | connected, but no telemetry for 90 s | telemetry resumes, or the agent disconnects |
| `battery_unreachable` | the battery's reads have failed for 2 min (frame status other than `Connected` or `Disabled`); `detail` is the status | a good read, the battery is disabled, or the agent disconnects |
| `vendor_alarm` | the battery's own equipment reports the alarm (Huawei only, see below); one event per `device` + `code`; `detail` is the vendor's name | a frame that carries the alarm list without it; a disconnect ends nothing |

Every 30 s the server also closes `agent_offline` for connected agents and
`telemetry_stalled` for agents that are not stalled, which repairs an open that
raced with a reconnect.

They are stored in `site_events` (SQLite, no expiry).

### Vendor alarms (P-192)

The Huawei driver reads the alarm words every minute, read-only: SmartLogger
50000–50007 at unit 0 (table SL 2-2) and the 52 alarm words of every LUNA2000B
cabinet (table 3-2). The cabinets' units come from the logger's device list
(`0x2B`, unit 0), re-read hourly. Reserved bits are dropped.

The frame carries them as `alarms`: `[]` means none are active; `null` means
they were not read (Sonnen, an agent older than P-192, a failed alarm read, a
battery that could not be read), and changes nothing on the server.

| Field | Values |
|---|---|
| `device` | `SmartLogger`, `ESS <unit>` |
| `code` | vendor alarm ID, with the sub-ID for the logger: `3116`, `1100-5` |
| `level` | `major`, `minor`, `warning` from table SL 2-2; DI custom alarms (Adaptable) are `warning`; empty for the cabinet, whose table has no severity |

The start of a `major` alarm, or of one without a level (every cabinet alarm,
owner's decision 2026-12-09), is mailed to the agent's recipients subscribed
to `alerts`: one email per frame, listing what started; the same alarm is not
mailed again within an hour.

## Daily totals

Table `daily_totals` in the session database, one row per agent, battery and
local date of the site: the energies of the `energy` endpoint plus SoC min / max
/ end, minutes with data and the day's length (1380, 1440 or 1500). Rows are
kept for good; the minute history behind them is deleted after 90 days.

- **Start of the server**: every day still fully covered by the minute history
  that has no row is computed, and the last 7 days are recomputed.
- **Every night**, 10 minutes after local midnight of the site, the last 7 days
  are recomputed: an agent that was offline replays its spool on reconnect, so a
  finished day can still gain minutes.
- A day with no minutes at all gets no row.
- `energy` and `series?bucket=1d` take a whole day from a battery's row when the
  day is older than those 7 days, the row was computed at or after its last
  nightly pass, and in the site's current timezone. Otherwise (younger day,
  partial day, no row, a row computed early because the server was down, a
  changed timezone) the day is summed from that battery's minutes, and the
  start-up backfill recomputes such rows. Once the minutes are gone (90 days)
  any row is used, since it is all there is.

## Verification on production

```bash
T=…   # service token
curl -s -H "Authorization: Token $T" https://<gok-cs>/api/svc/v1/sites | jq
curl -s -H "Authorization: Token $T" \
  "https://<gok-cs>/api/svc/v1/sites/<elp-agent>/energy?from=2026-12-08&to=2026-12-08" | jq
```

Compare `pv_kwh`, `load_kwh`, `import_kwh`, `export_kwh`, `charge_kwh` and
`discharge_kwh` with the FusionSolar daily report for the same day. Our figures
are integrated from ~10 s readings; a difference over 5 % with coverage near 1
is worth a note here.

## Code

| File | |
|---|---|
| `remote/server/service_api.go` | routes, token check, handlers |
| `remote/server/site_energy.go` | energy from minute buckets and daily rows, interval grid, local days |
| `remote/server/daily_totals.go` | backfill at start and nightly recompute |
| `remote/server/site_events.go` | turning state transitions into alarms |
| `remote/server/vendor_alarms.go` | vendor alarms from telemetry: start, end, email |
| `battery/driver/huawei/alarm_reader.go` | reading the alarm words and the cabinets |
| `remote/server/sessiondb/daily.go`, `events.go` | `daily_totals`, `site_events` |
