# Auth

High-level index and patterns for authentication and authorization in `acceleration/`. Full wire spec and proxy guide: `acceleration/docs/auth.md`.

## Packages

| Path | Owns |
| --- | --- |
| `internal/auth/` | Core authenticators (`api_key`, `proxy`, `noauth`, `ManageAuth`), `Principal`, `Kind`, `Scope*`, `ParseKeySet` |
| `internal/api/auth/` | `routing.Middleware` (+ `routing.HumaMiddleware`) structs: `RequireApp`, `AllowAnonymous`, `ServerOnly`, `RequireManage` |
| `internal/api/deps/` | `deps.Container` carries `Identity(ctx)` |
| `internal/api/routes/deps.go` | `routes.Deps` middleware helpers: `RequireApp()`, `AllowAnonymous()`, `ServerOnly()`, `RequireManage(scopes...)` |
| `internal/api/reqctx/` | Request context identity (`IdentityFrom`, `CustomerFrom`, `OrganizationFrom`, `ServerSideFrom`) |

## Auth Surfaces & Modes

| Surface | Config / Mode | Mechanism |
| --- | --- | --- |
| **Router API** | `ROUTER_AUTH_MODE=api_key` *(default)* | `?api_key=vak_...` + HS256 JWT (WS: `Sec-WebSocket-Protocol: stream-agents.v1, stream-auth.<jwt>`) |
| **Router API** | `ROUTER_AUTH_MODE=proxy` | HS256 JWT signed with `ROUTER_AUTH_SIGNING_KEYS` (`Authorization: Bearer` on HTTP and WS; `api_key` in JWT claim) |
| **Router API** | `ROUTER_AUTH_MODE=noauth` | Dev only (`DEVELOPMENT=true` required); unsigned JWT with `alg` unset |
| **Router API** | `ROUTER_AUTH_MODE=custom` | Custom `auth.Authenticator` via `api.WithAuthenticator(...)` |
| **Management API** (`/v1/manage/*`) | `ROUTER_AUTH_MANAGE_KEYS` | HS256 JWT with `kid`, `actor_id`, `iat`, `exp` (<=15m), `scope` (`manage` or `activity:read`); empty keys -> `400 not_configured` |
| **Webhooks / Consent / Peers / Health** | Per surface | No Router/Manage JWT middleware; verified by vendor signature, path token, or `node.Serve` |

## Attaching Auth as Middleware

Auth is built from config in `cmd/router/main.go`, loaded into `deps`, and attached in `internal/api/routes/*.go` — never checked ad-hoc inside handlers.

| Helper on `*routes.Deps` | Concrete type | Enforces |
| --- | --- | --- |
| `d.RequireApp()` | `apiauth.RequireApp` | Verified caller (`401` if absent); on Huma ops also `403 server_side_only` unless `endpoint.AccessClientAccessible`, and `403 permission_denied` for an end-user device that lacks the operation's permissions |
| `d.Permitted(operation)` | `apiauth.Permitted` | `403 permission_denied` for an end-user device that lacks the permissions of `operation`, on a route served by hand (the two sockets) |
| `d.AllowAnonymous()` | `apiauth.AllowAnonymous` | Verifies credentials if sent; otherwise allows anonymous (`POST /v1/agents/guests`) |
| `d.ServerOnly()` | `apiauth.ServerOnly` | `403 server_side_only` for non-`server` callers on raw `routing.HTTP` routes |
| `d.RequireManage(scopes...)` | `apiauth.RequireManage` | Valid manage JWT with one of `scopes` (`auth.ScopeManage`, `auth.ScopeActivityRead`) |

```go
// routes/manage.go
manage := route.Prefix("/manage") // under /v1, set by routes.All
manage.Middleware(d.RequireManage(auth.ScopeManage, auth.ScopeActivityRead)).Group(...)
manage.Middleware(d.RequireManage(auth.ScopeManage)).Group(...)

// Opt out on a single route or subgroup by concrete middleware type:
route.Get("/socket", routing.HTTP(d.OpenSocketSession)).Without(apiauth.ServerOnly{})
```

## Caller Kinds, Access & Identity

- `auth.Kind`: `KindServer` (`ServerSide: true`), `KindAuthenticated`, `KindGuest`, `KindAnonymous`.
- Controller access (`endpoint.Spec.Access`):
  - `endpoint.AccessServerOnly` *(zero-value default)* — requires `kind: server`.
  - `endpoint.AccessClientAccessible` — sets `x-client-accessible: true`; end-user devices may call it.
  - Per-field restriction: tag optional fields with `serverside:"true"` (enforced by `humabind` validators).
- Read caller identity in controllers through `Deps`:

```go
id, err := c.Deps.Identity(ctx) // returns reqctx.Identity{OrganizationID, AppID, Caller, Kind, ServerSide}
if err != nil {
	return nil, err // apierr.ErrMissingCustomer
}
```

## Auth Errors

| Status | Code | When |
| --- | --- | --- |
| `400` | `invalid_usage_categories` | Malformed `team` or `usage_categories` claim |
| `400` | `not_configured` | `/v1/manage/*` called with no `ROUTER_AUTH_MANAGE_KEYS` |
| `401` | `missing_customer` | Router API: missing/invalid/expired JWT, bad `?api_key=` (`apierr.ErrMissingCustomer`) |
| `401` | `unauthenticated` | `/v1/manage/*` only: missing/invalid/expired JWT, unknown `kid`, missing `actor_id`, TTL > 15m |
| `403` | `forbidden` | App refuses `anonymous`/`guest` level, or manage JWT lacks required `scope` |
| `403` | `server_side_only` | Non-`server` caller on a server-only route or `serverside:"true"` field |
| `403` | `permission_denied` | End-user device without a permission that the operation, or a feature of its session, needs (`internal/permission`) |

## Rules

- Do not read or re-introduce legacy headers (`Stream-Auth-Type`, `X-Stream-User-Id`, `X-Customer-Id`, `X-Api-Key`, `X-Stream-Server-Token*`, `X-Stream-User-Email`).
- Keep `ROUTER_AUTH_SIGNING_KEYS` and `ROUTER_AUTH_MANAGE_KEYS` disjoint (startup refuses overlap or secrets < 32 bytes).
- Never fall back to anonymous when a caller sent invalid credentials — return `401`.
- A new client-accessible operation gets a row in `permission.Operations`. An end-user device is refused every operation that has no row.
- `ROUTER_PERMISSIONS_MODE` says what a missing permission does: `shadow` (the default) only counts and logs it, `enforce` refuses, `off` checks nothing. `ROUTER_PERMISSIONS_ENFORCE_APPS` lists apps that run in `enforce` when the mode is `shadow`. `off` wins over the list. The router reads both at start, so a change needs a restart.
