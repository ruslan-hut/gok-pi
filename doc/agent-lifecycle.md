# Agent lifecycle

An agent the control server has heard from is in one of three states: online,
offline or deleted (P-195).

## Online

The agent holds a WebSocket to `/api/agent`. It is in `GET /api/agents` with
`connected: true`, and its telemetry, commands and config pushes work as usual.
Every 30 s, and when it disconnects, the server records it in `sessions.db`
(table `agent_presence`): the last time it was heard from, its env, hostname and
version.

## Offline

The socket is gone. The agent stays in `GET /api/agents` with
`connected: false`, and `last_seen` is when it was last heard from. The
server sends the UI an `agent.summary` with `connected: false`, not
`agent.removed`.

The list holds every agent with a stored config (`agent-configs.json`) and
every agent with a presence row. After a restart, `last_seen` comes from
`agent_presence`. An agent last connected before that table existed falls back
to the minute of its latest telemetry in `telemetry_history`.

Reads work for an offline agent:
- its config;
- its events and alarms;
- history, sessions and recommendations;
- charger links and price limits.

Commands, restart, battery scan, logs and diagnostics need the agent and fail.
The UI shows the agent greyed out, sorted after the online ones. Its page is
view only, with "No connection with the agent since …" at the top.

## Deleted

An admin deletes an offline agent from the Service tab with
`DELETE /api/agents/{id}`:

| Answer | When |
|---|---|
| 403 | An operator sent the request |
| 409 | The agent is connected |
| 404 | The server does not know the agent |
| 200 | The agent was deleted; the body says what was removed |

Deletion removes:
- the agent's config;
- its charger links;
- its email report state (last-sent dates);
- the offline-alert watcher and the vendor alarm state;
- its presence row.

The agent's open events are closed. An `agent_deleted` event records the name
of the admin who deleted it. The UI receives `agent.removed`.

The history stays in `sessions.db`: sessions, telemetry history, daily totals,
events and recommendations. It ages out on its own retention. Price limits are
global and are not touched.

The agent is gone from `GET /api/agents` and from the service API's `sites`. If
the device connects again, it shows up as a new agent and seeds its config from
its own `config.yml`.

## Code

| File | Role |
|---|---|
| `remote/server/agent_registry.go` | presence, the offline list, `DELETE /api/agents/{id}` |
| `remote/server/sessiondb/agents.go` | the `agent_presence` table |
| `web/ui/src/app/core/agents.ts` | the agent list in the UI: sort, offline, deletion |
| `web/ui/src/app/features/device/service/service.ts` | the delete button and its confirmation |
