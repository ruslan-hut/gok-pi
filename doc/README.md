# Documentation

| Document | Contents |
|---|---|
| [architecture.md](architecture.md) | Executables, package map, control loop, drivers, remote protocol, config sync, metrics |
| [deployment.md](deployment.md) | Control server config, CI deploy, systemd units, agent build, config and auto-update |
| [pi-agent-setup.md](pi-agent-setup.md) | Raspberry Pi as on-site agent: OS, service user, systemd, updater, migrating Merce 5 off the L2TP link |
| [merce5-isolation-router.md](merce5-isolation-router.md) | Merce 5: spare MikroTik to isolate the batteries, find their addresses and fix an IP conflict on site |
| [battery-scan.md](battery-scan.md) | Finding a battery that moved: the Tools-tab sweep, range forms, two-stage probe, code map |
| [evsys-integration.md](evsys-integration.md) | EV charger webhooks: evsys setup, charger↔battery links, override behaviour; `GET /api/site-power` for the evsys load balancer |
| [agent-lifecycle.md](agent-lifecycle.md) | Agent states: online, offline (listed, view only), deleted by an admin; what deletion removes and keeps |
| [access.md](access.md) | Dashboard access: sign-in with Wattbrews (OAuth evsys-back), admin and operator roles, fallback sign-in, configuration |
| [service-api.md](service-api.md) | Read-only service API for evsys-back (`/api/svc/v1/`): sites, live frame, series, energy, sessions, alarms; daily totals; token |
| [site-recommendation.md](site-recommendation.md) | Daily battery recommendation (advice only): spot prices, PV and load forecasts, the SoC plan, the fact-vs-recommendation record, config keys and API |
| [huawei-integration.md](huawei-integration.md) | Huawei LUNA2000B over Modbus-TCP: site, validated point table, SmartLogger dispatch registers and handover options, bring-up stages |
| [backlog.md](backlog.md) | Open deferred items from the stability review |

Reference material:

- [huawei/LUNA2000B ESS Modbus Port Definitions.pdf](huawei/LUNA2000B%20ESS%20Modbus%20Port%20Definitions.pdf) — vendor register document, issue 01
- [huawei/regen_tables.py](huawei/regen_tables.py) — re-extracts the point and alarm tables from that PDF
- [huawei/SmartLogger V300R024C10 ModBus Interface Definitions.pdf](huawei/SmartLogger%20V300R024C10%20ModBus%20Interface%20Definitions.pdf) — logger (unit 0) and power meter registers, issue 54

Elsewhere in the repo:

- [../README.md](../README.md) — project overview and quick start
- [../CLAUDE.md](../CLAUDE.md) — working notes for Claude Code
- [../scripts/README.md](../scripts/README.md) — price export script
