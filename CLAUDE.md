# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Project Overview

GOK-Pi is a Go-based service for automated battery discharge/charge control with optional remote monitoring and control. It uses a driver-based architecture to support multiple battery vendors (currently Sonnen). It manages battery systems via vendor APIs, executes scheduled operations, and exposes Prometheus metrics.

Documentation lives in `doc/`; the index is `doc/README.md`. Keep new docs there and add them to the index.

## Build and Run Commands

### Agent (primary battery controller)
```bash
go run ./cmd/gok -conf config.yml -log /var/log
go build -o gok ./cmd/gok
```

### Control Server (central monitoring)
```bash
go run ./cmd/controlserver -config deploy/gok-cs.config.example
go build -o controlserver ./cmd/controlserver
```

### Agent Updater
```bash
go build -o agentupdater ./cmd/agentupdater
```

### Web UI (Angular dashboard)
```bash
cd web/ui
npm install
npm run dev      # ng serve on localhost:5173, proxies /api (and the /api/ui WebSocket) to :8080
npm run build    # Production build to dist/gok-ui/browser
npm run icons    # Rebuild public/icons.svg after adding a name to scripts/icons.txt
```
Angular 22 + Material, zoneless, signals, en/es via ngx-translate (strings in
`public/i18n/<lang>/<part>.json`, one part per feature). App-independent building
blocks (shell, table, badge, page header, segmented, date range, formatters) live
in `src/app/kit` and must not import app code; they are meant to move to a library
shared with evsys-front. Every page has a URL: `/overview`, `/electricity`,
`/sessions`, `/settings`, `/devices/<id>/{monitor,config/<section>,service}`. The
control server serves `index.html` for client routes (`remote/server/static.go`).
There is no public mode: users sign in with Wattbrews accounts (OAuth through
evsys-back) as `admin` (everything) or `operator` (sees everything, changes
nothing), or with the fallback `ui_username`/`ui_password` (admin); see
`doc/access.md`.

### Cross-compile agent for Raspberry Pi (ARM64)
```bash
./deploy/build_agent_release.sh -o /tmp/release --goos linux --goarch arm64
```

### Run Tests
```bash
go test ./...                           # All tests
go test ./battery/controller/...        # Specific package
go test -run TestName ./package/...     # Single test
```

## Architecture

Three main executables:
- **Agent** (`cmd/gok`) - Runs on device near battery, polls Sonnen API every 10 seconds, executes discharge/charge schedules
- **Control Server** (`cmd/controlserver`) - Central WebSocket hub for multi-agent telemetry and remote commands
- **Agent Updater** (`cmd/agentupdater`) - Auto-updates agent binary by comparing SHA-256 hashes

Key packages:
- `battery/controller` - Unified charge/discharge control loop, parameterized by direction
- `battery/driver` - Battery driver interface and registry; drivers self-register via `init()`
- `battery/driver/sonnen` - Sonnen battery API driver implementation
- `battery/driver/huawei` - Huawei LUNA2000B cabinet point table, SmartLogger (unit 0) and power meter tables, codec and alarms; read-only driver `huawei` (SoC, power, vendor alarms in the telemetry, cabinets from the logger's device list); no writes, see `doc/huawei-integration.md`
- `battery/entity` - Shared domain types (BatteryConfig, Schedule, AgentConfig, SystemStatus) and helpers
- `internal/modbus` - Modbus-TCP client; `Client` is read-only (`0x03`, `0x2B`), writes (`0x06`, `0x10`) only through an explicit `NewWriter`, called solely by `cmd/writeproof` and `cmd/dispatchtest`; `modbussim` is its test server
- `internal/remote/wsclient` - Agent-side WebSocket client with reconnection backoff
- `remote/server` - Control server WebSocket handlers, config store, UI serving
- `remote/server/email` - Brevo-backed daily/weekly/monthly email reports built from session DB + price fetcher
- `remote/server/chargers.go` + `charger_links.go` - evsys EV charger integration: webhook receiver, charger↔battery links, active session tracking
- `remote/server/agent_registry.go` - Agents stay listed when offline (`connected: false`, `last_seen` kept in `sessions.db` table `agent_presence`); `DELETE /api/agents/<id>` removes an offline agent (admin; history kept); see `doc/agent-lifecycle.md`
- `remote/server/vendor_alarms.go` - Vendor alarms from telemetry (`alarms`: null = not read, [] = none) into `site_events` as `vendor_alarm`, email on major or unlevelled starts; `GET /api/agents/<id>/events` feeds the Service tab's history
- `remote/server/site_power.go` - `GET /api/site-power` for the evsys load balancer: latest frame per battery and grid import over the current 15-minute UTC window, webhook token, in memory
- `remote/server/service_api.go` + `site_energy.go` + `daily_totals.go` + `site_events.go` - Read-only service API for evsys-back under `/api/svc/v1/` (own `service_token`, webhook token refused): sites, now, series, energy, sessions, alarms; `daily_totals` table kept for good (minutes are 90 days); alarms are server-observed events plus vendor alarms (`vendor_alarm`); see `doc/service-api.md`
- `remote/server/recommend` - Daily battery recommendation per agent+battery (advice only, no writes): REE spot, Open-Meteo PV, load forecast from telemetry history, SoC plan from `electricity/planner`, next-day evaluation; see `doc/site-recommendation.md`
- `electricity/planner`, `electricity/tariff`, `electricity/pvforecast` - Pure hourly battery model and dynamic program, 3.0TD periods and indexed price, Open-Meteo client
- `metrics/observers` - Prometheus gauges and telemetry snapshots
- `internal/netscan` - Two-stage IP sweep (TCP port check, then an injected probe) behind the battery-scan RPC; vendor-agnostic, see `doc/battery-scan.md`
- `internal/sysinfo` - Host board health (SoC temperature, Raspberry Pi throttling flags) from sysfs; sent on every agent heartbeat and shown in the web UI, nil off a Pi
- `internal/config` - YAML config loading via cleanenv, thread-safe updates
- `internal/lib/atomicfile` - Atomic file writes (write-to-temp-then-rename)

## Configuration

Config file: `config.yml` (YAML format)
- `batteries[]` - Battery endpoints with driver, URL, token, capacity_limit
- `schedules[]` - Time-based discharge/charge windows with power_limit and soc_limit
- `remote_control` - WebSocket connection to control server (enabled, server_url, shared_secret)
- `metrics` - Prometheus endpoint settings

Control server config (`cmd/controlserver`) additionally has `charger_token` /
`charger_links` / `charger_sessions` for the evsys integration; see
`doc/evsys-integration.md`. `recommendations[]` configures the daily battery
recommendation; see `doc/site-recommendation.md`. `oauth` enables sign-in with
Wattbrews; see `doc/access.md`. `service_token` enables the
service API for evsys-back; see `doc/service-api.md`.

Environment variables override config values via cleanenv tags.

## Data Flow

1. Agent loads `config.yml`, starts workers for enabled batteries/schedules
2. Workers poll Sonnen API, execute scheduled operations based on time windows
3. If remote_control enabled: WebSocket streams telemetry to control server, receives commands
4. Control server aggregates telemetry, broadcasts to web UI clients, routes commands to agents
5. Config updates from UI persist to agent's local `config.yml` via optimistic locking
6. EV charger integration: evsys POSTs `transaction.start`/`transaction.stop` to `/api/webhooks/evsys`; the server matches the event to a charger link (by evsys location, falling back to charge point id) and sends `start_discharge`/`stop_discharge` to that link's agent. The discharge is an override that outranks schedules and survives config pushes; see `doc/evsys-integration.md`.
7. Email scheduler (control server) ticks every minute; for each agent with `email_reports.enabled` and a populated recipients list, it dispatches daily / weekly (Mon) / monthly (1st) summaries through Brevo at the agent's configured `send_hour` in the agent timezone. A report is built when at least one recipient is subscribed to it; subscriptions are the only switch (the old agent-level `daily`/`weekly`/`monthly` flags are kept for migration only). Last-sent date per (agent, kind) is persisted to `data/email-reports-state.json` so reports are not duplicated across restarts. Brevo credentials live in the controlserver config (`email_provider`); per-agent recipients/toggles live in `AgentConfig.email_reports` and are editable from the web UI.

8. Connectivity alerts (control server): `agentWatcher` (`remote/server/agent_alerts.go`) raises one email per outage when an agent stays disconnected for 10 minutes, and one recovery notice when it returns. Agents known to the config store are seeded as offline at startup, so a device that is down while the server restarts is still reported. Alerts need `email_reports.enabled` plus recipients subscribed to `alerts`.
   Subscriptions are per address: `email_reports.recipients` is a list of `{address, daily, weekly, monthly, alerts}`. `EmailReportsConfig.UnmarshalJSON` still accepts the original plain-string list — migrated addresses inherit the agent's report toggles and are never auto-subscribed to alerts. Use `RecipientsFor(entity.EmailKind*)` rather than reading `Recipients` directly.
9. Battery scan: `POST /api/agents/<id>/scan-battery` sends `server.scan.request`; the agent sweeps an address range with `internal/netscan` (port check, then a `driver.Driver.Status()` probe with the battery's own token) and answers `agent.scan.response`. It exists to tell a battery that took a new DHCP lease from one that is off the air — the agent log cannot distinguish them. One sweep at a time, read-only on the battery, admins only; see `doc/battery-scan.md`.
10. Remote restart: `POST /api/agents/<id>/restart` sends the `restart_agent` command; the agent shuts down as it would on SIGTERM and exits 75 (`restartExitCode`), which brings it back under either `Restart=always` or `Restart=on-failure`. Use it when an agent is reachable but misbehaving — the binary updater (30 min timer) is the path for shipping code.

## Battery Drivers

The agent uses a driver-based architecture (`battery/driver`) to support multiple battery vendors.
Each driver implements the `driver.Driver` interface and self-registers via `init()`.

Adding a new driver:
1. Create package `battery/driver/<name>/` implementing `driver.Driver`
2. Call `driver.Register("<name>", constructor)` in its `init()`
3. Add blank import `_ "gok-pi/battery/driver/<name>"` in `cmd/gok/main.go`
4. Add the driver to `DRIVERS` in the Web UI (`web/ui/src/app/features/device/configure/config-model.ts`)

The driver options in the UI must match the registered driver names in the backend.

`battery/driver/huawei` is read-only: it registers `huawei` and reports SoC,
power and vendor alarms, but every command either refuses (`ErrReadOnly`) or
succeeds without writing. Dispatch is planned through the SmartLogger at unit 0 (register 40381), not
per cabinet. See `doc/huawei-integration.md` for the site details, the logger
registers, the handover options still to be decided, and the bring-up stages.

## Development Notes

- Always run `go build ./...` after making changes to verify the code compiles before reporting completion
