# EV Charger Integration (evsys)

Two independent parts: the webhook below drives a battery from charging
sessions; [site power](#site-power-for-the-evsys-load-balancer) lets the evsys
load balancer read the site's power and the current 15-minute grid import.
Both use the same `charger_token`.

When a customer starts a charging session on an EV charger managed by
[evsys](https://github.com/ruslan-hut/evsys), the linked battery switches to
discharge so the car draws stored energy instead of grid power. When the session
ends, the battery is released back to its normal schedule.

```
evsys transaction.start ──POST /api/webhooks/evsys──▶ control server
                                                          │
                                        agent.command start_discharge
                                                          ▼
                                                   agent ──▶ battery
```

No evsys code changes are required — it already emits the events we need.

## 1. Enable webhooks in evsys

In the evsys `config.yml` (requires `mongo.enabled: true`, since subscribers live
in the database):

```yaml
webhooks:
  enabled: true
```

Then register this control server as a subscriber:

```js
db.webhook_subscribers.insertOne({
  name: "gok-pi",
  url: "https://<control-server>/api/webhooks/evsys",
  token: "<the same value as GOK_CHARGER_TOKEN below>",
  events: ["transaction.start", "transaction.stop"],
  is_enabled: true,
  updated_at: new Date()
})
```

evsys delivers through a Mongo-backed outbox: ordered per subscriber, retried
with backoff (30s, 1m, 5m, 15m, 1h, then hourly) and abandoned after 24h. It
sends the secret as `Authorization: Token <token>`.

## 2. Configure the control server

```yaml
charger_token: "<shared secret>"           # env: GOK_CHARGER_TOKEN
charger_links: data/charger-links.json     # optional, this is the default
charger_sessions: data/charger-sessions.json
```

**An empty `charger_token` disables the webhook endpoint entirely** (it returns
404). Unlike the agent shared secret and the UI login, it does not fail open:
the endpoint drives the battery and is reachable from the public internet.

The token is not editable from the web UI, by design. Changing it requires
updating the evsys subscriber in the same breath — a UI-only change would just
start bouncing deliveries with 401s — and the UI is fail-open when
`ui_username`/`ui_password` are unset, which would make the secret world-readable.

### Deployment

`.github/workflows/deploy.yml` regenerates `/etc/gok-cs/config.yml` on every push
to `master`, so the token must live in a **GitHub Actions repository secret**
named `GOK_CHARGER_TOKEN` (Settings → Secrets and variables → Actions). Anything
set by hand in `/etc/gok-cs/config.yml` is overwritten by the next deploy.

The secret is optional: if it is not set, the generated config gets
`charger_token: ""` and the integration stays off — the deploy does not fail.

`charger_links` and `charger_sessions` are written to `/var/lib/gok-cs/`
alongside the agent configs and session database, so links and in-flight
sessions survive a redeploy.

To rotate the token: update the `GOK_CHARGER_TOKEN` secret, update the evsys
subscriber document, then redeploy. Between the two updates evsys deliveries
fail with 401 and are retried, so nothing is lost as long as the gap is well
under the 24h outbox give-up window.

## 3. Link chargers to batteries

Edit the links in the web UI (Config → Charger links), or `PUT` them to
`/api/charger-links`. Reading needs an operator session, writing an admin one
([access.md](access.md)); evsys-back reads the links through the service API
([service-api.md](service-api.md)):

```json
[
  {
    "name": "site-a",
    "enabled": true,
    "location_id": "loc-01",
    "charge_point_ids": ["Wallbox3", "Wallbox4"],
    "agent_id": "a1b2c3d4e5f6a7b8",
    "battery_name": "battery1",
    "power_limit": 3000,
    "soc_limit": 40,
    "max_duration_min": 240
  }
]
```

| Field | Meaning |
|---|---|
| `location_id` | evsys location; the primary match key |
| `charge_point_ids` | fallback match keys — **required for OCPP 2.0.1 chargers**, whose events carry no location |
| `agent_id` | the agent's `device_id` from its `config.yml` |
| `battery_name` | which battery to discharge |
| `power_limit` | discharge rate in W |
| `soc_limit` | SoC floor in %; the battery never discharges below it |
| `max_duration_min` | safety cap; 0 disables it |

`agent_id` and `battery_name` must match a real agent and battery — nothing
validates that they exist, and a typo simply produces commands that go nowhere.

## Behaviour

- **A charging session wins over schedules.** The discharge runs as an override
  that bypasses the time windows, and the normal schedule resumes when the
  session ends.
- **It survives config pushes.** The server pushes config whenever auto-schedules
  change; an operator's manual override is cancelled by that, but a
  charger-driven one is not — only the session that started it ends it.
- **Duplicates are harmless.** evsys delivers at-least-once. A repeated
  `transaction.start` is ignored, and a `transaction.stop` for a session we never
  saw is ignored.
- **Concurrent sessions share the battery.** Discharge starts when the first car
  arrives and stops when the last one leaves, at the highest configured power and
  the most conservative SoC floor among the active sessions.
- **Offline agents are not forgotten.** The session stays recorded and the
  discharge is re-asserted when the agent reconnects — which also covers an agent
  that restarted and lost its in-memory override.
- **A lost stop cannot strand the battery.** `max_duration_min` bounds how long a
  session may hold it; a sweeper releases it and logs a warning.
- **The SoC floor is honoured.** A session that would discharge below it is
  refused and logged; the car falls back to grid power.

## Observability

- `GET /api/charger-sessions` lists the active sessions; the UI also receives a
  `charger.sessions` broadcast on every change.
- Telemetry carries `override_source` (`"charger"` or `"manual"`) per battery, so
  the UI shows why a battery is discharging.
- Delivery state is visible on the evsys side in `db.webhook_outbox`.

## Site power for the evsys load balancer

`GET /api/site-power?agent_id=<id>&battery=<name>` gives evsys the site's power
picture so it can budget its chargers against the grid contract. It is
read-only, changes nothing on the agent and is independent of the webhook and of
charger links.

**Auth** is the webhook's: `Authorization: Token <charger_token>` (a bare
secret is accepted too). With `charger_token` empty the endpoint does not exist
(404), like the webhook. The open `/api/agents` is not a substitute: it has no
auth and lists every site.

| Status | When |
|---|---|
| 200 | Agent and battery known. Also when the agent is disconnected: last values, `fresh: false` |
| 400 | `agent_id` or `battery` missing |
| 401 | Token missing or wrong |
| 404 | Token not configured; agent or battery unknown (not connected now, not seen since the server started, not in the agent's stored config) |
| 405 | Not `GET` |

```json
{
  "agent_id": "0ccc42b67c3cd0a4",
  "battery": "ess",
  "soc": 55.5,
  "dischargeable_wh": 210000,
  "battery_w": -8000,
  "pv_w": 12000,
  "grid_import_w": 45000,
  "load_w": 49000,
  "status": "Connected",
  "measured_at": "2026-12-04T10:07:55Z",
  "fresh": true,
  "agent_connected": true,
  "telemetry_stalled": false,
  "quarter_start": "2026-12-04T10:00:00Z",
  "grid_import_quarter_wh": 6012.5,
  "quarter_coverage": 1,
  "server_time": "2026-12-04T10:08:01.512Z"
}
```

| Field | Meaning |
|---|---|
| `soc` | `usoc` of the frame, %: the usable SoC the agent's controller works with (Sonnen reports `rsoc` separately; the Huawei driver puts one value in both). No fallback to `rsoc` |
| `dischargeable_wh` | `remaining_capacity_wh` (Huawei 40470): energy the battery can still give |
| `battery_w` | `pac_total_w`: **+ discharging**, − charging |
| `pv_w` | `production_w` |
| `grid_import_w` | `−grid_feed_in_w`: **+ import**, − export |
| `load_w` | `consumption_w` |
| `status` | Battery status from the agent; anything but `Connected` means the values are a repeat of the last good reading |
| `measured_at` | Time of the frame on the Pi, not of the request |
| `fresh` | Agent connected, telemetry not stalled, `status` `Connected` (or empty from old agents), frame younger than 60 s |
| `quarter_start` | Start of the current 15-minute window of the UTC clock (:00/:15/:30/:45), as the grid meter averages |
| `grid_import_quarter_wh` | Import energy since `quarter_start`, export not netted off |
| `quarter_coverage` | Share of the window elapsed so far that frames cover, 0…1 |
| `server_time` | When the answer was built; the window ends at `quarter_start` + 15 min |

The six measurements and `measured_at` are `null` when the server has no frame
for the battery yet (agent in the config store but not seen since the server
started). State is in memory: after a gok-cs restart the current window starts
empty and `quarter_coverage` shows it.

**How the window is integrated.** Every frame the agent sends (about every 10 s)
holds its import power until the next frame, but for at most 30 s. Energy is the
sum of power × held time inside the window, up to the request; the part of the
window that no frame holds is a gap, and `quarter_coverage` = held time / time
elapsed since `quarter_start`. So at 10 s frames coverage is 1; one missing
frame does not lower it; a 2-minute silence in a 5-minute-old window gives
~0.7. A frame whose battery status is not `Connected` ends the hold of the
previous one. Frames are placed by their own timestamp, so telemetry the agent
replays from its spool after a reconnect fills the gap it left; frames older
than one already seen are ignored.

To project the window, evsys can use
`grid_import_quarter_wh + grid_import_w × (quarter_start + 15 min − server_time)`
against the contract (99 kW × 0.25 h). With `quarter_coverage` well below 1 the
real figure is higher than reported.

```bash
curl -H "Authorization: Token <GOK_CHARGER_TOKEN>" \
  "http://localhost:8080/api/site-power?agent_id=<id>&battery=<name>"
```

## Testing without evsys

The receiver is plain HTTP:

```bash
curl -X POST http://localhost:8080/api/webhooks/evsys \
  -H "Authorization: Token <GOK_CHARGER_TOKEN>" \
  -H "Content-Type: application/json" \
  -d '{"id":"e1","type":"transaction.start","source":"evsys","sequence":1,
       "time":"2026-08-04T10:00:00Z",
       "data":{"charge_point_id":"Wallbox3","connector_id":1,
               "location_id":"loc-01","transaction_id":12345,"id_tag":"TAG1"}}'
```

Send the same body with `"type":"transaction.stop"` to release the battery.

## Known limitation

evsys emits no meter/power events — `OnMeterValues` updates the database but
notifies no listeners, and only the cumulative `consumed` figure arrives on stop.
Discharge therefore runs at the fixed `power_limit` from the link rather than
tracking what the car is actually drawing. Matching live demand would require
adding a meter event to evsys first.
