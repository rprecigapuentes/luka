# Remote MCP design

`spec_status: approved` (owner, 2026-12-22). Requirements: [requirements.md](requirements.md).

## Shape

One process, `luka serve`, one `http.ServeMux`. Behind the hosting proxy (TLS on 443) it listens on `0.0.0.0:8080`.

| Path | Handler |
|---|---|
| `/healthz` | plain 200 |
| `/mcp` | `auth.RequireBearerToken` (SDK) around `mcp.NewStreamableHTTPHandler` with `Stateless: true`; the server for a request is built from the token's scopes |
| `/.well-known/oauth-protected-resource` | SDK `ProtectedResourceMetadataHandler` |
| `/.well-known/oauth-authorization-server` | RFC 8414 document |
| `/authorize` | GET shows login and consent; POST checks the password and decides |
| `/token` | authorization-code and refresh-token grants |
| `/register` | DCR, public clients only |

## Packages

| Package | Responsibility |
|---|---|
| `internal/auth` | argon2id hashing, the login limiter, the form-token signer, client resolution (CIMD fetch and DCR), the authorization and token endpoints, token storage |
| `internal/httpserver` | the mux, configuration from environment, the MCP endpoint, `/healthz` |
| `cmd/luka` | `serve`, `hash-password`, `revoke` |

## Decisions

- **Scopes** `luka:read` and `luka:write`. A client that asks for only read gets only read tools; asking for nothing means both. The 401 challenge advertises both. `offline_access` is listed only in the authorization-server metadata (the MCP spec says not to advertise it in the resource metadata); it is accepted and ignored because refresh tokens are always issued.
- **Client registration.** CIMD first (any HTTPS URL with a path whose document passes the checks), DCR second. The fetch uses a client that refuses private, loopback and link-local addresses after DNS resolution and on every redirect, a 5 s timeout and a 64 KiB limit. Redirect URIs are restricted by an allowlist: `https://claude.ai/api/mcp/auth_callback` and loopback (`http://localhost`, `127.0.0.1`, `[::1]`, port ignored). The consent page shows the client's host and the redirect host, not its self-asserted name.
- **No login session.** Each authorization is one page: the request details plus the password field. The page carries the request in a hidden field signed with HMAC-SHA256 under `LUKA_SESSION_KEY` and valid for 10 minutes, which doubles as CSRF protection. There is no cookie.
- **Login limiter.** A global counter: 10 failures in a sliding 15 minutes lock password submissions until the window clears. The trade-off is that someone who knows the URL can keep the owner locked out; it was chosen over per-IP counting because behind a proxy the client address cannot be trusted. `luka revoke` and the window itself are the recovery.
- **Tokens.** Opaque random values (32 bytes, base64url). Access tokens live 15 minutes, refresh tokens 30 days, codes 10 minutes. Only SHA-256 hashes are stored (migration 0003: `oauth_clients`, `oauth_grants` with a family id, `oauth_tokens`). A refresh token is single use; presenting a used one revokes its family. A reused authorization code revokes the family it created.
- **Audience.** Tokens are issued for the resource `<LUKA_PUBLIC_URL>/mcp`. A `resource` parameter that differs is `invalid_target`; an absent one is accepted.
- **`iss`.** Always returned in authorization responses, and advertised with `authorization_response_iss_parameter_supported`.
- **Password.** `LUKA_OWNER_PASSWORD_HASH` is a standard PHC argon2id string (`$argon2id$v=19$m=...,t=...,p=...$salt$hash`) produced by `luka hash-password`. Defaults: m=64 MiB, t=3, p=2.
- **Limits.** Request bodies of `/authorize`, `/token`, `/register` are capped at 64 KiB.
- **Source.** Writes through this endpoint record `source = "mcp"`.

## Configuration

| Variable | Meaning |
|---|---|
| `LUKA_DB` | SQLite file (`/data/luka.db` in the image) |
| `LUKA_PUBLIC_URL` | public HTTPS origin, no path, no trailing slash; the issuer |
| `LUKA_OWNER_PASSWORD_HASH` | argon2id PHC string |
| `LUKA_SESSION_KEY` | base64 of exactly 32 bytes |
| `LUKA_ADDR` | listen address, default `0.0.0.0:8080` (tests use `127.0.0.1:0`) |

`luka serve` starts with the write tools enabled for tokens that carry `luka:write`; the local `luka mcp` keeps its own `--write` flag.

## Image

Multi-stage: `golang` builds a static binary (`CGO_ENABLED=0`), copied into `gcr.io/distroless/static-debian12:nonroot` (uid 65532), `ENTRYPOINT ["/luka", "serve"]`, `EXPOSE 8080`, `/data` as a volume. The release workflow runs on `v*` tags, logs in to GHCR with the workflow token and pushes `ghcr.io/rprecigapuentes/luka:<version>` for linux/amd64.
