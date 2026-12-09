# Dashboard access: Wattbrews sign-in, roles, fallback

There is no public dashboard. Every page and every UI API call needs a
session; a visitor without one sees the sign-in page only. Accounts and
roles live in evsys-back (Wattbrews): gok-cs is an OAuth client of its
authorization server. The fallback sign-in from the gok-cs config stays for
when evsys-back is down.

## Roles

| Role | gok-pi |
|---|---|
| `admin` | everything: agent config, battery commands, restart, battery scan, price limits, charger links, test email, recomputing a recommendation, the Advanced config section |
| `operator` | sees everything (overview, monitor, history, electricity with limits, sessions with money, config, service tools including logs and the status message) and changes nothing |
| `user`, no session | no access |

The fallback sign-in is an `admin`.

On the server, every UI read needs at least `operator` and every write
`admin`: no session is 401, a lower role 403. Logs and diagnostics are reads
even when they come as `POST`. The UI WebSocket `/api/ui` needs an operator
session too (`?token=`); it is refused before the upgrade and closed when its
session ends.

Not part of this scheme, each with its own credential: agents
(`/api/agent`, shared secret), the evsys webhook and `/api/site-power`
(webhook token), the service API `/api/svc/v1/` (service token, see
[service-api.md](service-api.md)), and `/downloads/` for the agent updater.

If neither the fallback nor OAuth is configured, nobody gets in (the server
logs an error at start): a secret lost in a deploy closes the dashboard, it
never opens it. An OAuth block with a field missing disables Wattbrews
sign-in and is logged as an error.

The fallback sign-in closes for a minute after 10 failed attempts (429).

## Sign-in with Wattbrews

```
browser ── GET /api/auth/login?return=/page ──> gok-cs
gok-cs ── 302 ──> wattbrews.me/api/v1/oauth/authorize (PKCE S256, resource)
                  └─ the user signs in on wattbrews.me (password or Firebase)
evsys-back ── 302 ──> gok-cs /api/auth/callback?code&state&iss
gok-cs ── code + client secret + PKCE verifier ──> /api/v1/oauth/token
gok-cs ── access token ──> /api/v1/oauth/userinfo → role
gok-cs ── 302 ──> /login#session=<gok-cs token>&return=/page
```

- gok-cs is a confidential client (`client_secret_basic`). The PKCE verifier
  and the page to return to are kept on the server under the `state`, for
  10 minutes, single use. The `state` is also set in an HttpOnly cookie
  (`gok_oauth_state`, SameSite=Lax), so a callback URL finished in another
  browser is refused. The callback must carry `iss` equal to the issuer.
- The browser only ever holds the gok-cs session token, delivered in the URL
  fragment (never sent to a server or logged) and stored like before
  (`X-Auth-Token`). The Wattbrews access and refresh tokens stay in gok-cs.
- A role other than `admin` or `operator` gets `/login?error=forbidden`, and
  the grant is revoked.
- Every ≤ 30 minutes, and before the access token (≤ 1 h) runs out, gok-cs
  refreshes the tokens and reads the role again. A changed role applies at
  once; a refused refresh, a revoked grant or a role without access ends the
  session and revokes the grant. A network failure keeps the session (and
  the rotated tokens, if the refresh went through) and retries a minute later.
- The UI socket carries the session token in `?token=`; `deploy/nginx.cfg`
  turns the access log off for `/api/ui` so it is not written to disk.
- Signing out (`POST /api/auth/logout`) ends the session and revokes the
  grant in evsys-back.
- Sessions are in memory, 24 hours: a gok-cs restart signs everyone out.

Errors come back as `/login?error=` with `forbidden`, `denied` (consent
refused), `expired` (unknown or reused `state`), `unavailable` (OAuth not
configured) or `failed`.

## API

| Endpoint | |
|---|---|
| `GET /api/auth/methods` | `{wattbrews, local}`: which sign-ins exist; public |
| `GET /api/auth/login?return=` | starts the Wattbrews sign-in |
| `GET /api/auth/callback` | the registered `redirect_uri` |
| `GET /api/auth/me` | `{username, name, role, source, expires_at}`; 401 without a session |
| `POST /api/auth/logout` | ends the session, revokes the grant |
| `POST /api/login` | fallback sign-in `{username, password}` → `{token, expires_at}` |

## Configuration

```yaml
ui_username: "…"          # fallback sign-in, admin
ui_password: "…"
oauth:
  issuer: "https://wattbrews.me/api/v1/oauth"
  client_id: "gok-pi"
  client_secret: "…"      # GOK_OAUTH_CLIENT_SECRET
  redirect_uri: "https://bat.wattbrews.es/api/auth/callback"
  # resource: defaults to the origin of redirect_uri, https://bat.wattbrews.es
```

All four of `issuer`, `client_id`, `client_secret` and `redirect_uri` are
needed; otherwise only the fallback works. The client, its secret, its
`redirect_uri` list and its resource are configured in evsys-back too
(P-193): the secret must be the same value in both repositories' GitHub
secrets (`GOK_OAUTH_CLIENT_SECRET`). The CI deploy writes the `oauth` block
only when that secret is set.

For local development evsys-back also registers
`http://localhost:<any port>/api/auth/callback`.

## Code

- `remote/server/auth.go`: sessions, roles, `requireRole`, sign-in handlers.
- `remote/server/oauth_client.go`: the OAuth client.
- `Server.apiRoutes` in `remote/server/server.go`: which route needs which role.
- Tests: `remote/server/access_test.go`, with every UI route by role, the
  socket, and the OAuth flow against a fake evsys-back.
- UI: `web/ui/src/app/core/auth.ts`, `features/login/`.
