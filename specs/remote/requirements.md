# Remote MCP requirements

`spec_status: approved` (owner, 2026-12-22; scope fixed by the hosting contract below). Each criterion is one test. **Result** stays `—` until that test runs.

## Scope

In: `luka serve` (HTTP), MCP over Streamable HTTP (stateless), Luka as the OAuth 2.1 authorization
server of a single owner, `luka hash-password`, a container image and its release workflow.

Out: more than one user, remote destructive tools, a web app, rate limits on `/mcp`.

## Verified client behavior (read 2026-12-22)

| Source | Fact used by this spec |
|---|---|
| claude.com/docs/connectors/custom/remote-mcp | Server URL is HTTPS on port 443; the single callback for web, desktop and mobile is `https://claude.ai/api/mcp/auth_callback`; registration options are CIMD (recommended), DCR and own client; Claude asks for `offline_access` when the authorization server lists it in `scopes_supported`; connections come from Anthropic's cloud, including the phone apps |
| claude.com/docs/connectors/building/authentication | `code_challenge_method=S256` always; the metadata must list it; sign-in starts only on a real 401 with `WWW-Authenticate: Bearer resource_metadata=...`; refresh tokens rotate for public clients and a dead one answers `invalid_grant`; `/token` takes `application/x-www-form-urlencoded`; CIMD clients are public (`token_endpoint_auth_method: none`) |
| MCP spec 2026-07-28 (authorization, transports) | RFC 9728 metadata is required; the AS must publish RFC 8414 metadata with `code_challenge_methods_supported`; exact `redirect_uri` matching; CIMD preferred, DCR deprecated but allowed; `iss` in authorization responses is a SHOULD; tokens must be bound to their audience; Streamable HTTP has no sessions |

Not stated by any source: whether claude.ai sends the `resource` parameter, whether it checks `iss`, the CIMD `client_id` URL claude.ai uses, token lifetimes. The design therefore accepts `resource` when present, always sends `iss`, accepts any HTTPS CIMD URL that passes the checks, and picks its own lifetimes.

## Hosting contract

Image `ghcr.io/rprecigapuentes/luka:<version>` (public, linux/amd64, uid 65532, published when a `v*` tag is pushed). `luka serve` listens on `0.0.0.0:8080`. Variables: `LUKA_DB`, `LUKA_PUBLIC_URL`, `LUKA_OWNER_PASSWORD_HASH` (argon2id), `LUKA_SESSION_KEY` (32 bytes, base64).

## R6. Server and MCP endpoint

| ID | Criterion | Result |
|---|---|---|
| R6.1 | WHEN `GET /healthz` is called THE SYSTEM SHALL answer 200 without authentication | pass (unit) |
| R6.2 | WHEN `/mcp` is called without a valid access token THE SYSTEM SHALL answer 401 with `WWW-Authenticate: Bearer resource_metadata="<LUKA_PUBLIC_URL>/.well-known/oauth-protected-resource"` | pass (unit) |
| R6.3 | WHEN `/mcp` is called with a valid access token THE SYSTEM SHALL serve MCP over Streamable HTTP without sessions and expose the same registry as stdio | pass (unit) |
| R6.4 | WHILE a token carries only the `luka:read` scope THE SYSTEM SHALL list and accept only read tools | pass (unit) |
| R6.5 | IF `LUKA_PUBLIC_URL`, `LUKA_OWNER_PASSWORD_HASH` or `LUKA_SESSION_KEY` is missing or malformed THEN `luka serve` SHALL refuse to start and name the variable | pass (unit) |
| R6.6 | THE SYSTEM SHALL never log a password, token, authorization code or session key | pass (unit) |

## R7. Discovery

| ID | Criterion | Result |
|---|---|---|
| R7.1 | WHEN `/.well-known/oauth-protected-resource` is requested THE SYSTEM SHALL return `resource` equal to `<LUKA_PUBLIC_URL>/mcp`, itself as the only authorization server, and the scopes | pass (unit) |
| R7.2 | WHEN `/.well-known/oauth-authorization-server` is requested THE SYSTEM SHALL return RFC 8414 metadata whose `issuer` equals `LUKA_PUBLIC_URL`, with `code_challenge_methods_supported` = `["S256"]`, `client_id_metadata_document_supported` = true, `authorization_response_iss_parameter_supported` = true, `token_endpoint_auth_methods_supported` including `none`, and `offline_access` in `scopes_supported` | pass (unit) |

## R8. Authorization

| ID | Criterion | Result |
|---|---|---|
| R8.1 | THE SYSTEM SHALL accept a client identified by an HTTPS Client ID Metadata Document URL, and SHALL reject it IF the fetched document's `client_id` differs from the URL, the document is not JSON, it lacks `redirect_uris`, or the URL resolves to a private, loopback or link-local address | pass (unit) |
| R8.2 | WHEN a client registers through `/register` THE SYSTEM SHALL issue a public client whose redirect URIs are all allowed (`https://claude.ai/api/mcp/auth_callback` or a loopback URI) and SHALL reject any other | pass (unit) |
| R8.3 | IF an authorization request has a `redirect_uri` that does not exactly match the client's (loopback ports aside), `response_type` other than `code`, or no `code_challenge` with method S256 THEN THE SYSTEM SHALL answer an error without redirecting to that URI | pass (unit) |
| R8.4 | IF the request carries a `resource` that is not `<LUKA_PUBLIC_URL>/mcp` THEN THE SYSTEM SHALL answer `invalid_target` | pass (unit) |
| R8.5 | WHEN `/authorize` is opened with a valid request THE SYSTEM SHALL show a page with the client's host, the redirect host and the requested scopes, and a password field | pass (unit) |
| R8.6 | WHEN the owner submits the right password and allows THE SYSTEM SHALL redirect to the client's `redirect_uri` with a single-use `code`, the original `state` and `iss` | pass (unit) |
| R8.7 | WHEN the owner denies THE SYSTEM SHALL redirect with `error=access_denied`, `state` and `iss` | pass (unit) |
| R8.8 | IF the password is wrong THEN THE SYSTEM SHALL show the page again with a generic error and count the failure | pass (unit) |
| R8.9 | WHEN 10 failures happen within 15 minutes THE SYSTEM SHALL answer 429 to every password submission until the window passes, even with the right password | pass (unit) |
| R8.10 | THE SYSTEM SHALL verify the password against an argon2id hash in constant time and SHALL never store or compare plaintext | pass (unit) |
| R8.11 | THE SYSTEM SHALL protect the form with a signed, expiring (10 minutes) token derived from `LUKA_SESSION_KEY`, and SHALL reject a tampered or expired one | pass (unit) |

## R9. Tokens

| ID | Criterion | Result |
|---|---|---|
| R9.1 | WHEN `/token` receives a valid code with the matching PKCE verifier, client and redirect URI THE SYSTEM SHALL return a 15-minute access token and a refresh token | pass (unit) |
| R9.2 | IF a code is reused, expired (10 minutes), or paired with a wrong verifier, client or redirect URI THEN THE SYSTEM SHALL answer `invalid_grant`, and a reused code SHALL also revoke the tokens it issued | pass (unit) |
| R9.3 | WHEN a refresh token is used THE SYSTEM SHALL return a new access token and a new refresh token and invalidate the old one | pass (unit) |
| R9.4 | IF a rotated refresh token is presented again THEN THE SYSTEM SHALL revoke the whole token family | pass (unit) |
| R9.5 | WHEN the owner revokes access (`luka revoke`) THE SYSTEM SHALL reject the family's access tokens and refresh tokens immediately | pass (unit) |
| R9.6 | THE SYSTEM SHALL store only hashes of access tokens, refresh tokens and codes | pass (unit) |
| R9.7 | THE SYSTEM SHALL bind an access token to the MCP resource and reject it anywhere else | pass (unit) |

## R10. Password tool

| ID | Criterion | Result |
|---|---|---|
| R10.1 | WHEN `luka hash-password` runs THE SYSTEM SHALL read the password twice without echo from the terminal (or one line from piped input), print only an argon2id hash and refuse an empty or mismatching password | pass (unit) |

## R11. End to end and packaging

| ID | Criterion | Result |
|---|---|---|
| R11.1 | THE SYSTEM SHALL pass one test that runs the whole flow against `luka serve`: discovery, client registration, authorization with password and consent, token exchange, an MCP call, refresh rotation, and revocation | pass (e2e: real listener, CIMD and DCR) |
| R11.2 | THE IMAGE SHALL run as uid 65532 on a distroless base, listen on 8080 and carry no secrets | pass (built and run locally: uid 65532, amd64, serves on 8080; release smoke test checks it) |
| R11.3 | WHEN a `v*` tag is pushed THE RELEASE WORKFLOW SHALL publish the linux/amd64 image to GHCR tagged with the version | pass (v0.1.0 published 2026-12-22; image is tagged `0.1.0` and `latest`, without the `v`; pulled without login) |
