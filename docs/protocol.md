# workey v2 Wire Protocol & Pack Specification

`workey` v2 is a standalone, zero-browser execution worker that exposes a local HMAC-authenticated HTTP JSON wire protocol over loopback TCP or a Unix domain socket. Upstream requests are executed directly in pure Go over HTTP/2 with Chrome TLS fingerprint impersonation, driven by embedded JavaScript provider packs running in an isolated `dop251/goja` VM pool and backed by a `sessions.jsonl` credential pool with a circuit breaker.

---

## 1. Architecture Overview

```text
Caller (Loopback TCP / Unix Socket + HMAC-SHA256)
  │
  ▼
internal/server       ──► HMAC-SHA256 auth (±60s window), /v1/* routing, *.licdn.com media relay
  │
  ▼
internal/contract     ──► Operation orchestration, auth routing (none / pool / user), error mapping
  │
  ├──► internal/runtime   ──► Embedded provider pack loader (packs/linkedin) + sync.Pool of goja VMs
  ├──► internal/pool      ──► sessions.jsonl pool (LRU/least-busy, circuit breaker) + ephemeral user sessions
  └──► internal/transport ──► Pure-Go HTTP/2 client with Chrome TLS fingerprint (tls-client) & proxy cache
```

Key properties of `workey` v2:

- **Zero Chrome / CDP**: No headless browser process, no WebSocket debugger, and no DOM polling. Typical resident memory footprint is ~30 MB.
- **Chrome TLS & HTTP/2 impersonation**: `internal/transport` uses `github.com/bogdanfinn/tls-client` (`Chrome_154` profile) with HTTP/3 disabled, redirects disabled (so auth walls can be detected explicitly), and Chrome-matched HTTP/2 pseudo-header and header ordering.
- **Embedded `goja` VM pool**: Pack scripts are compiled once at startup into `*goja.Program` bytecode and executed on a `sync.Pool` of isolated `goja.Runtime` instances with context-aware interruption (`vm.rt.Interrupt`).
- **Two-tier credential model**: Public/guest operations require no cookies (`auth: "none"`), shared scraping operations rotate pooled accounts from `sessions.jsonl` (`auth: "pool"`), and personal account operations use caller-registered ephemeral sessions (`auth: "user"`).

---

## 2. Transport Options

`workey` restricts listeners to local-only transports by default so the worker does not expose an unauthenticated or off-host attack surface:

| Transport | Listen Address Example | Notes |
| --- | --- | --- |
| Loopback TCP (default) | `127.0.0.1:9001` | Must bind to a loopback host (`127.0.0.1`, `::1`, or `localhost`) unless non-loopback binding is explicitly enabled. |
| Unix Domain Socket | `unix:///run/workey/workey.sock` | Created with `0600` permissions; stale socket files are removed before binding and cleaned up on shutdown. |

When calling over a Unix domain socket with `curl`:

```bash
curl --unix-socket /run/workey/workey.sock http://localhost/v1/health
```

Outbound requests from `internal/transport` are restricted to HTTPS on allowlisted upstream hosts (`www.linkedin.com`, `linkedin.com`), with a default 20-second request timeout and an 8 MiB response body limit.

---

## 3. Authentication (HMAC-SHA256)

Every HTTP request requires HMAC-SHA256 authentication using `WORKEY_SECRET` (minimum 32 characters), except `GET /v1/health` when `-public-health` / `WORKEY_PUBLIC_HEALTH=1` is enabled.

Authenticated requests must include two HTTP headers:

- `X-Workey-Timestamp`: Request creation time as a base-10 Unix epoch integer in **seconds** (e.g., `1764630940`).
- `X-Workey-Signature`: HMAC-SHA256 digest formatted with the `sha256=` prefix followed by lowercase hexadecimal bytes: `sha256=<hex>`.

### Replay Window & Body Size Limit

- **Replay window**: The server compares `X-Workey-Timestamp` against current UTC Unix time. Requests outside **±60 seconds** (`|now - timestamp| > 60`) are rejected with `401 Unauthorized` (`code: "unauthorized"`).
- **Body cap**: Request bodies larger than **1 MiB** (`1048576` bytes) are rejected with `413 Payload Too Large` (`code: "payload_too_large"`).

### Canonical Signing String

Compute the HMAC-SHA256 digest using `WORKEY_SECRET` over the UTF-8 string formed by joining four newline-separated (`\n`, `0x0a`) fields:

```text
METHOD + "\n" + PATH + "\n" + TIMESTAMP + "\n" + SHA256_HEX(BODY)
```

Where:

1. `METHOD` — Uppercase HTTP method (`GET`, `POST`, `DELETE`).
2. `PATH` — Request URL path without scheme or host (for example, `/v1/execute`, `/v1/sessions`, or `/v1/sessions/usr_0123456789abcdef0123456789abcdef`).
3. `TIMESTAMP` — Exact string sent in `X-Workey-Timestamp`.
4. `SHA256_HEX(BODY)` — Lowercase hex-encoded SHA-256 digest of the raw HTTP request body bytes. For requests with an empty body (such as `GET /v1/operations` or `DELETE /v1/sessions/{id}`), this is the SHA-256 of `""`: `e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855`.

Format the resulting header as:

```text
X-Workey-Signature: sha256=<lowercase_hmac_sha256_hex>
```

### Concrete Signing Examples

Python 3 reference signer:

```python
import hashlib, hmac, json, os, time, urllib.request

secret = os.environ["WORKEY_SECRET"].encode("utf-8")
method = "POST"
path = "/v1/execute"
body = json.dumps(
    {"operation": "profile.get", "params": {"slug": "ada-lovelace"}},
    separators=(",", ":"),
).encode("utf-8")

ts = str(int(time.time()))
body_hash = hashlib.sha256(body).hexdigest()
canonical = f"{method}\n{path}\n{ts}\n{body_hash}".encode("utf-8")
sig = "sha256=" + hmac.new(secret, canonical, hashlib.sha256).hexdigest()

req = urllib.request.Request(
    f"http://127.0.0.1:9001{path}",
    data=body,
    method=method,
    headers={
        "Content-Type": "application/json",
        "X-Workey-Timestamp": ts,
        "X-Workey-Signature": sig,
    },
)
with urllib.request.urlopen(req) as resp:
    print(resp.status, resp.read().decode("utf-8"))
```

Shell (`openssl`) equivalent:

```bash
export WORKEY_SECRET="replace-with-at-least-32-chars-of-random-secret"
TS="$(date +%s)"
BODY='{"operation":"profile.get","params":{"slug":"ada-lovelace"}}'
BODY_HASH="$(printf '%s' "$BODY" | sha256sum | awk '{print $1}')"
CANONICAL="$(printf 'POST\n/v1/execute\n%s\n%s' "$TS" "$BODY_HASH")"
HEX="$(printf '%s' "$CANONICAL" | openssl dgst -sha256 -hmac "$WORKEY_SECRET" -hex | awk '{print $NF}')"

curl -sS -X POST "http://127.0.0.1:9001/v1/execute" \
  -H "Content-Type: application/json" \
  -H "X-Workey-Timestamp: $TS" \
  -H "X-Workey-Signature: sha256=$HEX" \
  -d "$BODY"
```

---

## 4. Endpoints Reference

All JSON responses set `Content-Type: application/json; charset=utf-8`, `Cache-Control: no-store` (except `POST /v1/media` success responses, which use `Cache-Control: private, max-age=300`), and `X-Content-Type-Options: nosniff`. See [openapi.json](./openapi.json) for formal OpenAPI 3.1.0 schemas.

### `GET /v1/health`

Returns worker readiness, live session pool counters, active ephemeral user session count, combined pack digest, and registered operation count. Requires HMAC auth by default; unauthenticated when `-public-health` / `WORKEY_PUBLIC_HEALTH=1` is set.

Response (`200 OK` — `HealthResponse`):

```json
{
  "ok": true,
  "state": "healthy",
  "sessions_total": 5,
  "sessions_healthy": 4,
  "sessions_cooldown": 1,
  "sessions_unhealthy": 0,
  "active_leases": 2,
  "user_sessions": 3,
  "scripts_digest": "sha256:4b825dc642cb6eb9a060e54bf8d69288fbee4904...",
  "operations_count": 25
}
```

### `GET /v1/openapi.json`

Requires HMAC auth. Serves the embedded OpenAPI 3.1.0 specification (`docs/openapi.json`).

### `GET /v1/operations`

Requires HMAC auth. Returns the loaded provider pack metadata and all operations declared in its manifest, enriched with each script's active `script_digest`.

Response (`200 OK` — `OperationsResponse`):

```json
{
  "pack": "linkedin",
  "pack_version": "2.0.0",
  "scripts_digest": "sha256:...",
  "operations": [
    {
      "name": "jobs.search",
      "auth": "none",
      "script": "jobs_guest.js",
      "script_digest": "sha256:...",
      "description": "Search public LinkedIn job postings via the guest jobs endpoint.",
      "params": [
        {
          "name": "q",
          "type": "string",
          "description": "Keyword search query."
        }
      ]
    },
    {
      "name": "profile.get",
      "auth": "pool",
      "script": "profile.js",
      "script_digest": "sha256:...",
      "description": "Read a LinkedIn member profile by public slug.",
      "params": [
        {
          "name": "slug",
          "type": "string",
          "required": true,
          "description": "Public profile slug."
        }
      ]
    }
  ]
}
```

### `POST /v1/execute`

Requires HMAC auth. Rejects unknown JSON fields. Executes a pack operation through the runtime/transport pipeline:

1. Look up `operation` in the loaded pack (`unknown_operation` if absent).
2. Invoke `buildRequest(params, ctx)` in the `goja` VM pool to validate inputs and produce an `HTTPRequestSpec` (`invalid_params` or `contract_violation` on failure).
3. Route execution by `op.auth`:
   - `none`: Send an unauthenticated HTTP/2 request directly via `transport.Client`.
   - `pool`: If `session_id` is provided, execute with that user session; otherwise acquire a lease from `pool.Pool` and retry up to **3** distinct pooled sessions if upstream returns `429`, `999`, `401`, `403`, or a poolable error.
   - `user`: Look up `session_id` in the in-memory user session store (`session_not_found` if missing or expired) and execute using that session's cookies, optional `user_agent`, and optional `proxy`.
4. Invoke `parseResponse(res, params, ctx)` in the `goja` VM pool to validate status codes and transform the upstream response into JSON (`not_found`, `auth_required`, `rate_limited`, or `contract_violation` on failure).

Request (`ExecuteRequest`):

```json
{
  "operation": "profile.get",
  "params": {
    "slug": "ada-lovelace"
  },
  "session_id": "usr_optional_override_for_pool_or_required_for_user"
}
```

Response (`200 OK` — `ExecuteResult`):

```json
{
  "operation": "profile.get",
  "script": "profile.js",
  "script_digest": "sha256:...",
  "duration_ms": 184,
  "data": { ... }
}
```

### `POST /v1/sessions`

Requires HMAC auth. Rejects unknown JSON fields. Validates caller-supplied `li_at` and `jsessionid` cookies (and optional `bcookie`, `bscookie`, `proxy`, and `user_agent`) by executing the pack's `auth.validate` operation against upstream. If validation succeeds, stores the session in memory with `ttl_seconds` (defaulting to `86400` seconds / 24 hours when omitted or `<= 0`) and returns an opaque `session_id` (`usr_<32-hex>`) alongside the parsed `account` object.

Request (`CreateSessionRequest`):

```json
{
  "li_at": "AQED...",
  "jsessionid": "ajax:1234567890123456789",
  "bcookie": "\"v=2&00000000-0000-0000-0000-000000000000\"",
  "bscookie": "\"v=1&20260101000000-00000000-0000-0000-0000-000000000000\"",
  "proxy": "socks5://127.0.0.1:1080",
  "user_agent": "Mozilla/5.0 ...",
  "ttl_seconds": 3600
}
```

Response (`201 Created` — `CreateSessionResponse`):

```json
{
  "session_id": "usr_9f86d081884c7d659a2feaa0c55ad015",
  "account": { ... }
}
```

### `DELETE /v1/sessions/{id}`

Requires HMAC auth (sign `PATH` as `/v1/sessions/<id>` with an empty body). Revokes an active in-memory user session created by `POST /v1/sessions`.

Response (`200 OK` — `DeleteSessionResponse`):

```json
{
  "deleted": true
}
```

### `POST /v1/media`

Requires HMAC auth. Validates `url` against strict SSRF/allowlist rules (`https` scheme only, no userinfo, non-IP hostname matching `licdn.com` or `*.licdn.com`, checked on every redirect hop up to 10 redirects, 20s timeout, 10 MiB max body) and streams the fetched asset with a sanitized `Content-Type` (`image/*`, `video/*`, `application/pdf`, or `application/octet-stream`).

Request (`MediaRequest`):

```json
{
  "url": "https://media.licdn.com/dms/image/..."
}
```

Response (`200 OK`): Raw binary media payload.

---

## 5. LinkedIn Pack Operations Reference (`packs/linkedin`, v2.0.0)

The embedded LinkedIn pack declares **25 operations** across three authentication modes (`none`, `pool`, and `user`).

### Guest Operations (`auth: "none"`)

No session cookies required.

| Operation | Script | Parameters | Description |
| --- | --- | --- | --- |
| `jobs.search` | `jobs_guest.js` | `q` (string), `location` (string), `geo_id` (string), `start` (integer, `0..975`), `workplace` (string: `onsite` \| `remote` \| `hybrid`), `experience` (string), `employment_type` (string), `posted_within` (string: `24h` \| `week` \| `month`) | Search public LinkedIn job postings via the guest jobs endpoint. |
| `jobs.get` | `jobs_guest.js` | `id` (string, **required**, numeric job ID) | Fetch full details for a public LinkedIn job posting via the guest endpoint. |

### Pooled Operations (`auth: "pool"`)

Automatically lease a healthy session from `sessions.jsonl` (or use `session_id` if explicitly provided).

| Operation | Script | Parameters | Description |
| --- | --- | --- | --- |
| `profile.get` | `profile.js` | `slug` (string, **required**) | Read a LinkedIn member profile by public slug. |
| `profile.contact` | `profile.js` | `slug` (string, **required**) | Read contact information for a LinkedIn member profile. |
| `profile.posts` | `profile.js` | `slug` (string, **required**), `count` (integer, `1..30`), `start` (integer, `0..1000`) | List recent posts shared by a LinkedIn member. |
| `company.get` | `company.js` | `slug` (string, **required**) | Read a LinkedIn company page by universal slug. |
| `company.jobs` | `company.js` | `company_id` (string, **required**, numeric ID), `count` (integer, `1..50`), `start` (integer, `0..1000`) | List open job postings for a LinkedIn company ID. |
| `school.get` | `company.js` | `slug` (string, **required**) | Read a LinkedIn school page by universal slug. |
| `post.get` | `feed.js` | `id` (string, **required**, activity ID or URN) | Fetch a single LinkedIn post by activity ID or URN. |
| `post.comments` | `feed.js` | `id` (string, **required**, activity ID or URN), `count` (integer, `1..50`), `start` (integer, `0..1000`) | Fetch comments on a LinkedIn post by activity ID or URN. |
| `search.people` | `search.js` | `q` (string, **required**), `start` (integer, `0..1000`), `count` (integer, `1..50`), `current_company_id` (string), `geo_id` (string) | Search LinkedIn people with optional company and geography filters. |
| `search.companies` | `search.js` | `q` (string, **required**), `start` (integer, `0..1000`), `count` (integer, `1..50`) | Search LinkedIn companies. |
| `search.posts` | `search.js` | `q` (string, **required**), `start` (integer, `0..1000`), `count` (integer, `1..50`) | Search LinkedIn posts. |
| `search.schools` | `search.js` | `q` (string, **required**), `start` (integer, `0..1000`), `count` (integer, `1..50`) | Search LinkedIn schools. |
| `search.groups` | `search.js` | `q` (string, **required**), `start` (integer, `0..1000`), `count` (integer, `1..50`) | Search LinkedIn groups. |
| `search.events` | `search.js` | `q` (string, **required**), `start` (integer, `0..1000`), `count` (integer, `1..50`) | Search LinkedIn events. |
| `search.all` | `search.js` | `q` (string, **required**), `start` (integer, `0..1000`), `count` (integer, `1..50`) | Search across all LinkedIn entity categories. |

### User-Session Operations (`auth: "user"`)

Require an active `session_id` returned by `POST /v1/sessions`.

| Operation | Script | Parameters | Description |
| --- | --- | --- | --- |
| `auth.me` | `auth.js` | None | Return the authenticated LinkedIn member profile summary. |
| `auth.validate` | `auth.js` | None | Validate that the user session cookies are active. |
| `feed.list` | `feed.js` | `count` (integer, `1..30`), `start` (integer, `0..1000`), `sort` (string: `top` \| `recent`) | List posts from the authenticated user's home feed. |
| `jobs.tracker` | `jobs_voyager.js` | `stage` (string: `saved` \| `applied` \| `interview` \| `archived`), `count` (integer, `1..50`), `start` (integer, `0..1000`) | List tracked jobs for the authenticated user. |
| `notifications.list` | `social.js` | `count` (integer, `1..50`), `start` (integer, `0..1000`) | List notifications for the authenticated user. |
| `network.connections` | `social.js` | `count` (integer, `1..50`), `start` (integer, `0..1000`) | List first-degree connections for the authenticated user. |
| `network.invitations` | `social.js` | `direction` (string: `received` \| `sent`), `count` (integer, `1..50`), `start` (integer, `0..1000`) | List received or sent network invitations. |
| `messaging.conversations` | `social.js` | `mailbox_urn` (string, required, `urn:li:fsd_profile:...`, returned as `fsd_profile_urn` by `auth.me`) | List messaging conversations for the authenticated user. |

---

## 6. Provider Pack Specification

A provider pack is a directory (embedded via `packs/embed.go` or loaded from disk by `internal/runtime.LoadPack`) containing `manifest.json`, an optional shared JS file (`common_js`), and one or more operation JS files.

### `manifest.json` Schema

Manifest decoding is strict (`DisallowUnknownFields`):

```json
{
  "name": "linkedin",
  "version": "2.0.0",
  "base_url": "https://www.linkedin.com",
  "common_js": "common.js",
  "operations": [
    {
      "name": "profile.get",
      "auth": "pool",
      "script": "profile.js",
      "description": "Read a LinkedIn member profile by public slug.",
      "params": [
        {
          "name": "slug",
          "type": "string",
          "required": true,
          "description": "Public profile slug."
        }
      ]
    }
  ]
}
```

Validation rules enforced by `runtime.LoadPack`:

- `name` must be non-empty.
- `common_js` (if set) and every `operations[i].script` must be clean relative paths within the pack directory (no leading `/` or `..` escapes).
- `operations[i].name` must be non-empty and unique across the manifest.
- `operations[i].auth` must be `"none"`, `"pool"`, or `"user"`.
- Every script is hashed (`sha256:<hex>`) and pre-compiled with `goja.Compile(..., true)` at load time. A deterministic `scripts_digest` is computed over the raw `manifest.json` bytes and sorted `(script_name, script_digest)` pairs.

### JavaScript Handler Contract (`register`)

Each VM executes `common_js` first (if present), followed by each unique pack script in manifest order. Scripts register operation handlers using the injected global `register(name, handler)` function:

```javascript
register("example.op", {
  buildRequest: function (params, ctx) {
    // params: JSON object from ExecuteRequest.params
    // ctx: { baseUrl, operation, pack, version }
    return {
      method: "GET",
      url: ctx.baseUrl + "/voyager/api/...",
      query: { q: params.q },       // optional string map
      headers: { Accept: "*/*" },   // optional string map
      body: ""                      // optional string
    };
  },

  parseResponse: function (res, params, ctx) {
    // res: { status, headers, body }
    lib.assertStatus(res);
    var data = lib.parseJSON(res.body);
    return { items: data.elements || [] };
  }
});
```

Contract rules enforced by `internal/runtime.Engine`:

1. Every operation declared in `manifest.json` must be registered with both `buildRequest` and `parseResponse` functions at VM initialization time.
2. `buildRequest(params, ctx)` must return a non-array object with non-empty string `method` and `url` fields. Optional `query` and `headers` must be flat primitive-valued objects; `body` must be a string if present.
3. `parseResponse(res, params, ctx)` must return a JSON-serializable value other than `undefined`.
4. **Structured error signaling**: Throwing `new Error("<code>: <message>")` maps to the corresponding protocol error when `<code>` is one of `invalid_params`, `not_found`, `auth_required`, `rate_limited`, or `contract_violation`. Any other thrown exception or invalid return shape maps to `contract_violation`.
5. **Context cancellation**: If the Go request context cancels or times out during JS execution, `vm.rt.Interrupt` aborts the VM and the tainted VM instance is discarded rather than returned to the `sync.Pool`.

---

## 7. `sessions.jsonl` Format & Circuit Breaker

### File Format

`sessions.jsonl` is a newline-delimited JSON file loaded at startup by `internal/pool.LoadFile`. Blank lines and lines beginning with `#` are ignored.

```jsonl
# Production LinkedIn pool accounts (one fixed proxy per account)
{"id":"acct-us-01","li_at":"AQED...","jsessionid":"ajax:1111111111111111111","bcookie":"\"v=2&...\"","bscookie":"\"v=1&...\"","proxy":"http://user:pass@us-res-01.example:8080","user_agent":"Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/154.0.0.0 Safari/537.36"}
{"id":"acct-eu-01","li_at":"AQED...","jsessionid":"ajax:2222222222222222222","proxy":"socks5://user:pass@eu-res-01.example:1080"}
```

| Field | Required | Description |
| --- | --- | --- |
| `id` | Yes | Unique human-readable session identifier. |
| `li_at` | Yes | LinkedIn `li_at` session cookie value. |
| `jsessionid` | Yes | LinkedIn `JSESSIONID` cookie / CSRF token value. |
| `bcookie` | No | Optional browser device cookie (`bcookie`) appended to the upstream `Cookie` header. |
| `bscookie` | No | Optional secure browser device cookie (`bscookie`) appended to the upstream `Cookie` header. |
| `proxy` | No | Fixed upstream proxy URL (`http://`, `https://`, `socks5://`, or `socks5h://`). |
| `user_agent` | No | Optional `User-Agent` override paired with the session. |

> **Per-Session Fixed Proxy Recommendation:** Bind each pooled account in `sessions.jsonl` to its own dedicated, static residential or ISP `proxy` matching the account's normal region. Sharing one exit IP across multiple accounts or rotating IPs mid-session increases checkpoint/challenge risk. `internal/contract.Executor` caches one `transport.TLSClient` per distinct proxy URL (or direct connection when empty).

### Pool Scheduling & Circuit Breaker

`internal/pool.Pool` tracks live state per pooled session:

- **Selection**: Chooses an eligible (non-blocked, `< 4` in-flight leases) session with the lowest `inFlight` count, breaking ties by oldest `lastUsed` timestamp (LRU).
- **Automatic retry**: `auth: "pool"` requests retry up to **3** distinct sessions if upstream responds with `429`, `999`, `401`, or `403`.
- **Cooldowns**:
  - `OutcomeRateLimited` (`429`, `999`, or JS `rate_limited`): Exponential backoff starting at **60s**, doubling per consecutive rate-limit failure, capped at **30m**.
  - `OutcomeAuthFailed` (`401`, `403`, or JS `auth_required`): Marks the session **unhealthy** for **15m**.
  - `OutcomeError`: Places the session into a **15s** cooldown after **3** consecutive errors.
  - `OutcomeOK`: Resets rate-limit and consecutive error counters to `0`.

---

## 8. Error Model and Status Codes

Every error response returns an `ErrorResponse` JSON envelope:

```json
{
  "error": {
    "code": "auth_required",
    "message": "upstream returned status 401",
    "retryable": false
  }
}
```

| Error Code | HTTP Status | `retryable` | Meaning & Caller Action |
| --- | --- | --- | --- |
| `unauthorized` | `401` | `false` | Missing, malformed, expired (>±60s), or invalid `X-Workey-Signature`. Check `WORKEY_SECRET`, `sha256=` prefix, and clock skew. |
| `method_not_allowed` | `405` | `false` | Endpoint invoked with an unsupported HTTP verb (`Allow` header indicates expected verb). |
| `invalid_params` | `400` | `false` | Malformed JSON body, unknown fields, missing/invalid parameters in `buildRequest`, or invalid session payload. |
| `invalid_media_url` | `400` | `false` | Media URL in `POST /v1/media` is missing, non-HTTPS, contains userinfo, or points to a non-allowlisted host/redirect. |
| `unknown_operation` | `404` | `false` | `operation` name is not declared in the loaded pack manifest. Inspect `GET /v1/operations`. |
| `not_found` | `404` | `false` | Route does not exist, or upstream/pack returned `not_found` for the requested entity. |
| `session_not_found` | `404` | `false` | `session_id` is missing, unknown, expired, or revoked. Register a new session via `POST /v1/sessions`. |
| `auth_required` | `401` | `false` | Upstream returned `401`/`403` or an auth wall/login redirect. Refresh cookies or re-register user session. |
| `rate_limited` | `429` | `true` | Upstream returned `429` or `999`, or pack signaled `rate_limited`. Retry with backoff. |
| `no_available_session` | `503` | `true` | All pooled sessions in `sessions.jsonl` are cooling down, unhealthy, or at max in-flight capacity (or pool is empty). Retry after cooldown. |
| `contract_violation` | `502` | `false` | Pack script threw an unhandled JS error, returned an invalid `HTTPRequestSpec`, or `parseResponse` returned `undefined`/non-JSON or unexpected upstream status. |
| `timeout` | `504` | `true` | Upstream HTTP/2 request, JS execution, media fetch, or caller context exceeded deadline. Retry with backoff. |
| `upstream_error` | `502` | `true` | Transport-level connection, TLS, proxy, or HTTP/2 failure talking to upstream. Retry with backoff. |
| `internal_error` | `500` | `false` | Unhandled worker failure or panic recovery. |

Additional transport/media guard codes:
- `payload_too_large` (`413`, `retryable: false`): Request body exceeds 1 MiB.
- `media_too_large` (`413`, `retryable: false`): Upstream media payload exceeds 10 MiB.
- `media_fetch_failed` (`502`, `retryable: true` on `5xx`/`429`/network read failures, `false` on upstream `4xx`): Upstream media fetch failure.
