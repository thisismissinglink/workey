# workey v2

> **Versions:** This document covers **v2** (pure-HTTP/2 Chrome TLS impersonation + `goja` JS pack runtime + `sessions.jsonl` pool, 57 LinkedIn operations). For the **v1** Chrome DevTools Protocol (CDP) browser architecture, see [README.v1.md](README.v1.md) or checkout tag `v1`.

`workey` v2 is a standalone, zero-browser LinkedIn execution worker written in Go. It exposes a local HMAC-authenticated HTTP/Unix-socket API that executes embedded JavaScript provider packs inside a `dop251/goja` VM pool over pure-Go HTTP/2 with Chrome TLS fingerprint impersonation and a Nitter-style `sessions.jsonl` credential pool with circuit-breaker failover.

## Architecture

```text
Caller (HTTP / Unix Socket + HMAC-SHA256)
  │
  ▼
internal/server       ──► HMAC-SHA256 auth (±60s window), /v1/* routing, *.licdn.com media relay
  │
  ▼
internal/contract     ──► Operation execution, auth routing (none / pool / user), error mapping
  │
  ├──► internal/runtime   ──► Embedded JS packs (packs/linkedin) + sync.Pool of compiled goja VMs
  ├──► internal/pool      ──► Nitter-style sessions.jsonl pool (circuit breaker) + user sessions
  └──► internal/transport ──► Pure-Go HTTP/2 client with Chrome TLS impersonation & proxy cache
```

- **Zero browser / zero CDP (~30 MB RAM)**: No Chrome/Chromium binary, no DevTools WebSocket, and no DOM polling.
- **Chrome TLS & HTTP/2 impersonation**: Uses `github.com/bogdanfinn/tls-client` (`Chrome_154`) with HTTP/3 disabled, explicit redirect handling, and Chrome-matched header ordering.
- **Embedded `goja` VM pool**: `packs/linkedin` is compiled into the binary (`packs/embed.go`). Each request runs `buildRequest(params, ctx)` and `parseResponse(res, params, ctx)` on a `sync.Pool` of pre-compiled `goja` runtimes.
- **Nitter-style `sessions.jsonl` pool with circuit breaker**: `auth: "pool"` operations lease the least-busy healthy account from `sessions.jsonl`, automatically fail over across up to 3 accounts on `429`/`999`/`401`/`403`, and apply exponential cooldowns (60s → 30m) or 15m auth quarantines.
- **Two-tier + guest auth model**:
  - `auth: "none"` — Public guest endpoints (`jobs.search`, `jobs.get`) with no cookies required.
  - `auth: "pool"` — Shared scraping operations rotated across `sessions.jsonl` (or overridden with `session_id`).
  - `auth: "user"` — Personal account operations (`auth.me`, `feed.list`, `jobs.tracker`, `notifications.list`, `network.*`, `messaging.conversations`) using ephemeral sessions registered via `POST /v1/sessions`.

## Quickstart

For a shared or versioned session catalog, see the optional
[PostgreSQL session store](docs/session-store.md). File-based sessions remain
available for standalone installations.

### 1. Build the binary

```bash
go build -o workey ./cmd/workey
```

### 2. Create `sessions.jsonl` (optional for `auth: "none"` / `auth: "user"` only)

Each line is a JSON object representing one pooled LinkedIn account. Assigning each account its own dedicated static residential/ISP proxy is strongly recommended:

```jsonl
{"id":"acct-us-01","li_at":"AQED...","jsessionid":"ajax:1111111111111111111","proxy":"http://user:pass@us-res-01.example:8080"}
{"id":"acct-eu-01","li_at":"AQED...","jsessionid":"ajax:2222222222222222222","proxy":"socks5://user:pass@eu-res-01.example:1080"}
```

### 3. Run `workey`

`WORKEY_SECRET` is required and must be at least 32 characters:

```bash
export WORKEY_SECRET="$(openssl rand -hex 32)"

# Listen on loopback TCP (default 127.0.0.1:9001):
./workey -sessions sessions.jsonl -listen 127.0.0.1:9001

# Or listen on a 0600 Unix domain socket:
./workey -sessions sessions.jsonl -listen unix:///run/workey/workey.sock
```

## Example Signed Requests

Requests are signed with `X-Workey-Timestamp` (Unix seconds, ±60s replay window) and `X-Workey-Signature` (`sha256=<hex>` over `METHOD\nPATH\nTIMESTAMP\nSHA256_HEX(BODY)`):

```bash
TS="$(date +%s)"
BODY='{"operation":"jobs.search","params":{"q":"golang engineer","workplace":"remote"}}'
BODY_HASH="$(printf '%s' "$BODY" | sha256sum | awk '{print $1}')"
CANONICAL="$(printf 'POST\n/v1/execute\n%s\n%s' "$TS" "$BODY_HASH")"
SIG="$(printf '%s' "$CANONICAL" | openssl dgst -sha256 -hmac "$WORKEY_SECRET" -hex | awk '{print $NF}')"

curl -sS -X POST "http://127.0.0.1:9001/v1/execute" \
  -H "Content-Type: application/json" \
  -H "X-Workey-Timestamp: $TS" \
  -H "X-Workey-Signature: sha256=$SIG" \
  -d "$BODY"
```

### Endpoints

| Method & Path | Purpose |
| --- | --- |
| `GET /v1/health` | Worker readiness, session pool counters, active leases, user sessions, and pack digest |
| `GET /v1/openapi.json` | Embedded OpenAPI 3.1.0 specification |
| `GET /v1/operations` | Loaded pack metadata and all operations (`auth`, `script`, `script_digest`, `params`) |
| `POST /v1/execute` | Execute a pack operation (`{ operation, params?, session_id? }`) |
| `POST /v1/sessions` | Validate and register an ephemeral in-memory user session (`{ li_at, jsessionid, proxy?, user_agent?, ttl_seconds? }`) |
| `DELETE /v1/sessions/{id}` | Revoke an ephemeral user session |
| `POST /v1/media` | SSRF-safe `*.licdn.com` HTTPS media relay |

See [docs/protocol.md](./docs/protocol.md) for the complete v2 wire protocol, all 25 LinkedIn operations, provider pack contract, and error codes, and [docs/openapi.json](./docs/openapi.json) for the OpenAPI 3.1.0 schema.

## Updating LinkedIn Extractors

All LinkedIn request builders and response parsers live in `packs/linkedin/`:

- `packs/linkedin/manifest.json` — Declares operation names, `auth` modes (`none` | `pool` | `user`), script filenames, descriptions, and parameter metadata.
- `packs/linkedin/common.js` — Shared helpers (`lib.assertStatus`, `lib.parseJSON`, `lib.indexIncluded`, HTML decoding, parameter validators, and standard headers).
- `packs/linkedin/*.js` — Operation handlers registered via `register(name, { buildRequest, parseResponse })`.

To update or add an extractor:

1. Edit `packs/linkedin/*.js` and (if adding/changing operations or parameters) `packs/linkedin/manifest.json`.
2. Run the Node.js pack unit tests and the Go test suite with the race detector:

```bash
node --test tests/*.test.cjs
go test -race ./...
```

3. Rebuild the binary (`go build -o workey ./cmd/workey`) so `packs/embed.go` embeds the updated pack.
