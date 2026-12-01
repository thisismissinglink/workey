# workey Wire Protocol Specification

`workey` exposes a local HTTP/1.1 JSON wire protocol over loopback TCP or a Unix domain socket. Every execution request is validated against a declarative operation contract in Go before driving an existing Chrome/Chromium instance over Chrome DevTools Protocol (CDP).

---

## 1. Transport Options

`workey` restricts listeners to local-only transports by default so the worker does not expose an unauthenticated or off-host attack surface:

| Transport | Listen Address Example | Notes |
| --- | --- | --- |
| Loopback TCP (default) | `127.0.0.1:9001` | Must bind to a loopback host (`127.0.0.1`, `::1`, or `localhost`) unless `-allow-non-loopback` / `WORKEY_ALLOW_NON_LOOPBACK=1` is set. |
| Unix Domain Socket | `unix:///run/workey/workey.sock` | Created with `0600` permissions; stale socket files are removed before binding and cleaned up on shutdown. |

When calling over a Unix domain socket with `curl`:

```bash
curl --unix-socket /run/workey/workey.sock http://localhost/v1/health
```

The attached Chrome DevTools WebSocket endpoint is restricted to loopback IP addresses (`ws://<loopback-ip>:<port>/devtools/browser/<id>`), and browser navigation is restricted to allowlisted target origins (default: `https://www.linkedin.com`).

---

## 2. Authentication (HMAC-SHA256)

Every HTTP request requires HMAC-SHA256 authentication using `WORKEY_SECRET` (minimum 32 characters), except `GET /v1/health` when `-public-health` or `WORKEY_PUBLIC_HEALTH=1` is explicitly enabled.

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

1. `METHOD` — Uppercase HTTP method (`GET`, `POST`).
2. `PATH` — Request URL path without scheme or host (for example, `/v1/execute` or `/v1/operations`).
3. `TIMESTAMP` — Exact string sent in `X-Workey-Timestamp`.
4. `SHA256_HEX(BODY)` — Lowercase hex-encoded SHA-256 digest of the raw HTTP request body bytes. For requests with an empty body (such as `GET /v1/operations`), this is the SHA-256 of `""`: `e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855`.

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

## 3. Endpoints Reference

All JSON responses set `Content-Type: application/json; charset=utf-8`, `Cache-Control: no-store` (except `POST /v1/media` success responses, which use `Cache-Control: private, max-age=300`), and `X-Content-Type-Options: nosniff`. See [openapi.json](./openapi.json) for formal JSON Schemas.

### `GET /v1/health`

Returns worker readiness, Chrome CDP connection state, slot occupancy, combined script digest, and registered operation count. Requires HMAC auth by default; unauthenticated when `-public-health` / `WORKEY_PUBLIC_HEALTH=1` is set.

Response (`200 OK` — `HealthResponse`):

```json
{
  "ok": true,
  "state": "healthy",
  "chrome_connected": true,
  "slots_busy": 0,
  "slots_max": 2,
  "scripts_digest": "sha256:4b825dc642cb6eb9a060e54bf8d69288fbee4904...",
  "operations_count": 30
}
```

### `GET /v1/openapi.json`

Requires HMAC auth. Serves the embedded OpenAPI 3.1.0 specification (`docs/openapi.json`).

### `GET /v1/operations`

Requires HMAC auth. Returns all registered declarative operations sorted alphabetically by `name`, enriched with each extractor's active `script_digest`.

Response (`200 OK` — `OperationsResponse`):

```json
{
  "scripts_digest": "sha256:...",
  "operations": [
    {
      "name": "auth.me",
      "script_id": "auth_session",
      "script_digest": "sha256:...",
      "rendered": false,
      "description": "Validate the active browser session and return authenticated viewer identity."
    },
    {
      "name": "profile.get",
      "script_id": "profile",
      "script_digest": "sha256:...",
      "rendered": true,
      "description": "Read a personal profile page by slug.",
      "params": [
        {
          "name": "slug",
          "type": "string",
          "required": true,
          "description": "Personal profile URL slug."
        }
      ]
    }
  ]
}
```

### `POST /v1/execute`

Requires HMAC auth. Rejects unknown JSON fields. Executes a registered operation through the contract pipeline:

1. Look up `operation` in the contract registry (`unknown_operation` if absent).
2. Validate `params` and build the target URL + script arguments (`invalid_params` on validation failure).
3. Build the executable JS expression from `ScriptProvider` and attach its `script_digest`.
4. Acquire a browser slot (`busy` if `slots_busy >= slots_max`), apply optional pacing delay (`-min-delay` + random `[0, -jitter)`), navigate a temporary tab via CDP (`Read` with 30s timeout or `ReadRendered` with 90s timeout + focus and 1280×900 viewport emulation), and poll (`250ms`) until the extractor resolves or `authGuard` triggers (`auth_required`).
5. Validate the returned JSON payload against the operation's result contract (`not_found`, `auth_required`, or `contract_violation`).

Request (`ExecuteRequest`):

```json
{
  "operation": "company.get",
  "params": {
    "slug": "acme-corp"
  }
}
```

Response (`200 OK` — `ExecuteResult`):

```json
{
  "operation": "company.get",
  "script_id": "company",
  "script_digest": "sha256:...",
  "duration_ms": 412,
  "data": { ... }
}
```

### `POST /v1/login`

Requires HMAC auth. Accepts an optional JSON body (`LoginRequest`). Ensures an authenticated browser session:

- When `force` is `false` (default), runs `auth.validate` first and returns immediately if the session is already authenticated.
- When `force` is `true` or `auth.validate` returns `auth_required`, opens a visible Chrome tab at `<baseURL>/login`, polls (`500ms`) until the auth-wall predicate clears on an allowed origin, and runs `auth.validate` to return the authenticated viewer identity.

Request (`LoginRequest`, optional body):

```json
{
  "force": false
}
```

Response (`200 OK`): `ExecuteResult` from `auth.validate`.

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

## 4. Operations Reference (30 LinkedIn Operations)

All 30 built-in operations are registered by `contract.DefaultRegistry()`. Parameter validation enforces exact types (integers must not be fractional floats, strings must match expected formats and length bounds).

### Common Parameter Formats

- **Profile / Company / School `slug`**: `^[A-Za-z0-9][A-Za-z0-9-]{0,99}$` (1–100 alphanumeric/hyphen characters, cannot start with `-`).
- **Numeric entity ID (`id`, `company_id`)**: `^[1-9][0-9]{0,19}$` (positive base-10 integer, 1–20 digits).
- **Geography ID (`geo_id`)**: `^[1-9][0-9]{0,11}$` (positive base-10 integer, 1–12 digits).
- **Post `id`**: Numeric activity ID (`^[0-9]{1,30}$`), post URN (`^urn:li:(activity|ugcPost|share):[A-Za-z0-9_-]{1,64}$`), or post slug (`^[A-Za-z0-9][A-Za-z0-9_-]{0,199}$`).

### Authentication

| Operation | Script ID | Rendered | Parameters | Description |
| --- | --- | --- | --- | --- |
| `auth.validate` | `auth_session` | `false` | None | Validate the active browser session and return authenticated viewer identity (`/in/me/`). Returns `auth_required` if unauthenticated. |
| `auth.me` | `auth_session` | `false` | None | Alias for `auth.validate`; returns authenticated viewer identity. |

### Feed, Posts, and Entity Timelines

| Operation | Script ID | Rendered | Parameters | Description |
| --- | --- | --- | --- | --- |
| `feed.list` | `feed` | `true` | `limit` (int, `1..30`, optional); `sort` (string: `"top"` \| `"recent"`, optional, default `"top"`) | Read posts from the home feed (`/feed/foryou/` or `/feed/?sortOrder=chronological`). |
| `post.get` | `post_detail` | `true` | `id` (string, **required**) | Read a rendered post and up to 20 initial comments. Returns `not_found` if missing. |
| `post.comments` | `post_detail` | `true` | `id` (string, **required**); `limit` (int, `1..50`, default `20`) | Read comments rendered under a post. Returns `not_found` if missing. |
| `profile.posts` | `entity_posts` | `true` | `slug` (string, **required**); `limit` (int, `1..30`, default `10`) | Read recent posts from a personal profile's activity timeline. Returns `not_found` if missing. |
| `company.posts` | `entity_posts` | `true` | `slug` (string, **required**); `limit` (int, `1..30`, default `10`) | Read recent posts from a company's timeline. Returns `not_found` if missing. |

### Jobs

| Operation | Script ID | Rendered | Parameters | Description |
| --- | --- | --- | --- | --- |
| `jobs.list` | `jobs` | `true` | See parameter modes below | List job recommendations, resolve recommendation sources, or run filtered job searches. |
| `jobs.get` | `job` | `false` | `id` (string, **required**, numeric ID) | Read full details for a single job posting (`/jobs/view/<id>/`). Returns `not_found` if missing. |
| `jobs.locations` | `job_locations` | `true` | `q` (string, **required**, `2..120` chars, trimmed, no control chars) | Typeahead lookup for geography IDs matching a location query. |
| `jobs.companies` | `job_companies` | `true` | `q` (string, **required**, `2..120` chars, trimmed, no control chars) | Typeahead lookup for organization IDs matching a company query. |
| `jobs.tracker` | `job_tracker` | `true` | `stage` (string: `"applied"` \| `"saved"` \| `"interview"` \| `"archived"`, default `"saved"`); `page` (int, `1..20`, default `1`) | List tracked job cards from the job tracker workspace. |

#### `jobs.list` Parameter Modes

`jobs.list` supports three mutually constrained modes:

1. **Recommendations mode** (no `q`, no `source`, no `source_url`, no `page`, no filters):
   - `limit` (int, `1..50`, optional).
2. **Recommendation source mode** (`source` or `source_url`):
   - `source` (string: `"preferences"` \| `"profile_match"`). Cannot be combined with `q`, `limit`, or filters.
   - `source_url` (string, must target `/jobs/search-results/` with query parameters on the configured base origin). Can only be combined with `source` and `page` (`1..100`).
3. **Filtered keyword search mode** (`q` required, `1..240` UTF-8 bytes, trimmed, no control chars; cannot be combined with `limit`):
   - `page` (int, `1..100`, default `1`)
   - `geo_id` (string) **or** `geo_ids` (`string[]`, up to 20 unique IDs; mutually exclusive with `geo_id`)
   - `company_id` (string) **or** `company_ids` (`string[]`, up to 20 unique IDs; mutually exclusive with `company_id`)
   - `posted_within` (string: `"day"` \| `"week"` \| `"month"`)
   - `workplace` (`string[]`, distinct values from: `"remote"`, `"hybrid"`, `"onsite"`)
   - `experience` (`string[]`, distinct values from: `"entry"`, `"senior"`, `"manager"`, `"director"`, `"executive"`)
   - `employment_type` (`string[]`, distinct values from: `"full_time"`, `"part_time"`, `"contract"`, `"internship"`, `"volunteer"`)
   - `easy_apply` (bool), `in_network` (bool), `verified` (bool), `under_10_applicants` (bool)

### Search

| Operation | Script ID | Rendered | Parameters | Description |
| --- | --- | --- | --- | --- |
| `search.people` | `people_search` | `true` | `q` (string, **required**, `<=240` bytes/runes, trimmed); `page` (int, `1..100`, default `1`); `current_company_id` (numeric ID, optional); `geo_id` (geo ID, optional) | Search people with optional current company and geography filters. |
| `search.companies` | `company_search` | `true` | `q` (string, **required**, `<=240` bytes/runes, trimmed); `page` (int, `1..100`, default `1`) | Search companies by keyword. |
| `search.posts` | `vertical_search` | `true` | `q` (string, **required**, `<=200` runes / `<=800` bytes, trimmed); `page` (int, `1..100`, default `1`); `sort` (`"relevance"` \| `"date"`); `date_posted` (`"past-24h"` \| `"past-week"` \| `"past-month"`) | Search posts/content with optional sort and recency filters. |
| `search.schools` | `vertical_search` | `true` | `q` (string, **required**, `<=200` runes / `<=800` bytes, trimmed); `page` (int, `1..100`, default `1`) | Search schools by keyword. |
| `search.groups` | `vertical_search` | `true` | `q` (string, **required**, `<=200` runes / `<=800` bytes, trimmed); `page` (int, `1..100`, default `1`) | Search groups by keyword. |
| `search.events` | `vertical_search` | `true` | `q` (string, **required**, `<=200` runes / `<=800` bytes, trimmed); `page` (int, `1..100`, default `1`) | Search events by keyword. |
| `search.all` | `vertical_search` | `true` | `q` (string, **required**, `<=200` runes / `<=800` bytes, trimmed); `page` (int, `1..100`, default `1`) | Run cross-vertical search across mixed entity types. |

### Profiles, Companies, and Schools

| Operation | Script ID | Rendered | Parameters | Description |
| --- | --- | --- | --- | --- |
| `profile.get` | `profile` | `true` | `slug` (string, **required**) | Read a personal profile page (`/in/<slug>/`). Returns `not_found` if missing. |
| `profile.details` | `profile_details` | `true` | `slug` (string, **required**); `section` (string, **required**; see list below) | Read a profile detail sub-section (`/in/<slug>/details/<section>/`). Returns `not_found` if missing. |
| `profile.contact` | `profile_contact` | `true` | `slug` (string, **required**) | Read a profile's contact-info overlay (`/in/<slug>/overlay/contact-info/`). Returns `not_found` if missing. |
| `company.get` | `company` | `false` | `slug` (string, **required**) | Read a company's About page (`/company/<slug>/about/`). Returns `not_found` if missing. |
| `company.jobs` | `company_page_jobs` | `true` | `slug` (string, **required**); `page` (int, `1..9`, default `1`) | Read job listings on a company's Jobs tab. |
| `company.people` | `company_people` | `true` | `slug` (string, **required**); `q` (string, optional, `<=240` bytes/runes, trimmed) | Read member insights and visible employee cards on a company's People tab. Returns `not_found` if missing. |
| `school.get` | `school` | `false` | `slug` (string, **required**) | Read a school's About page (`/school/<slug>/about/`). Returns `not_found` if missing. |

Supported `profile.details` `section` values:
`experience`, `education`, `skills`, `certifications`, `recommendations`, `projects`, `interests`, `languages`, `publications`, `honors`, `courses`, `organizations`, `patents`, `test-scores`, `causes`, `volunteering` (mapped to route `volunteering-experiences`), `volunteering-experiences`.

### Social Surfaces

| Operation | Script ID | Rendered | Parameters | Description |
| --- | --- | --- | --- | --- |
| `notifications.list` | `notifications` | `true` | `limit` (int, `1..50`, default `20`) | Read notification cards for the signed-in user. |
| `network.connections` | `network` | `true` | `limit` (int, `1..50`, default `20`) | Read 1st-degree connections for the signed-in user. |
| `network.invitations` | `network` | `true` | `direction` (`"received"` \| `"sent"`, default `"received"`); `limit` (int, `1..50`, default `20`) | Read pending received or sent network invitations. |
| `messaging.conversations` | `messaging` | `true` | `limit` (int, `1..50`, default `20`) | Read conversation summaries from messaging. |

---

## 5. Error Model and Status Codes

Every error response returns an `ErrorResponse` JSON envelope:

```json
{
  "error": {
    "code": "auth_required",
    "message": "browser session requires authentication",
    "retryable": false
  }
}
```

| Error Code | HTTP Status | `retryable` | Meaning & Caller Action |
| --- | --- | --- | --- |
| `unauthorized` | `401` | `false` | Missing, malformed, expired (>±60s), or invalid `X-Workey-Signature`. Check `WORKEY_SECRET`, `sha256=` prefix, and clock skew. |
| `method_not_allowed` | `405` | `false` | Endpoint invoked with an unsupported HTTP verb (`Allow` header indicates expected verb). |
| `invalid_params` | `400` | `false` | Malformed JSON body, unknown fields, invalid parameter types/bounds, or disallowed navigation URL. |
| `invalid_media_url` | `400` | `false` | Media URL in `POST /v1/media` is missing, non-HTTPS, contains userinfo, or points to a non-allowlisted host/redirect. |
| `unknown_operation` | `404` | `false` | `operation` name is not registered in the contract registry. Inspect `GET /v1/operations`. |
| `not_found` | `404` | `false` | Route does not exist, or target profile, post, job, company, or school returned `found: false` / `not_found: true`. |
| `busy` | `429` | `true` | All concurrent browser execution slots (`slots_busy == slots_max`) are occupied. Retry with backoff. |
| `contract_violation` | `502` | `false` | JS extractor returned empty, `null`, invalid JSON, non-container scalar, or failed a result contract validator. |
| `auth_required` | `503` | `false` | Browser hit a login/checkpoint/authwall page, redirected off-origin, or `auth.validate` returned `authenticated: false`. Call `POST /v1/login`. |
| `debugger_unavailable` | `503` | `true` | Chrome CDP WebSocket is disconnected or unreachable. Ensure Chrome is running and retry. |
| `timeout` | `504` | `true` | Navigation/evaluation exceeded the operation deadline (30s standard, 90s rendered, 20s media) or client context canceled. Retry with backoff. |
| `internal_error` | `500` | `false` | Unhandled worker, panic recovery, or script composition error. |

Additional transport/media guard codes:
- `payload_too_large` (`413`, `retryable: false`): Request body exceeds 1 MiB.
- `media_too_large` (`413`, `retryable: false`): Upstream media payload exceeds 10 MiB.
- `media_fetch_failed` (`502`, `retryable: true` on `5xx`/`429`/network read failures, `false` on upstream `4xx`): Upstream media fetch failure.

---

## 6. Hot-Swapping & Overriding JS Extractors (`-scripts-dir`)

`workey` compiles all 25 baseline JavaScript extractors into the binary via `//go:embed *.js` in `internal/scripts/embed.go`. You can override any extractor—or add custom scripts—without recompiling Go by pointing `-scripts-dir` (or `WORKEY_SCRIPTS_DIR`) to a directory containing `<script_id>.js` files.

### How Overlay Loading Works

1. At startup (and on `scripts.Registry.Reload`), `workey` loads all embedded `*.js` files keyed by filename stem (`profile.js` → `profile`).
2. If `-scripts-dir` / `WORKEY_SCRIPTS_DIR` is set, every non-empty `*.js` file in the root of that directory overlays the matching script ID (or registers a new script ID if none existed).
3. Non-`.js` files and subdirectories are ignored. Empty or whitespace-only `.js` files fail loading cleanly, leaving prior state untouched during reloads.
4. Per-script digests (`sha256:<hex>`) and the combined `scripts_digest` are recomputed immediately and surfaced in `GET /v1/health`, `GET /v1/operations`, and `ExecuteResult.script_digest`.

### Extractor Authoring Contract

- **Zero-argument extractors** (e.g., `profile.js`, `company.js`, `school.js`, `auth_session.js`): Export either a function `() => ...` / `async () => ...` or an IIFE `(() => { ... })()`. The script registry automatically avoids double-wrapping IIFEs.
- **Parameterized extractors** (e.g., `feed.js`, `post_detail.js`, `people_search.js`): Export a function accepting JSON-serializable arguments matching what the operation's `Prepare` function emits (for instance, `async (limit = 0) => ...`).
- **Composed extractors**: Three scripts compose companion scripts by ID during `Build`:
  - `jobs` receives `job_cards` as its first argument: `(tools, limit, source) => ...`
  - `job` receives `(job_cards, job_description)`: `(tools, readDesc) => ...`
  - `job_companies` receives `(query, job_company_records)`: `(query, parseRecords) => ...`
- **Polling & readiness**: Return `null` or `undefined` while the page DOM is still hydrating; CDP polling (`250ms` default) retries until a non-null JSON object or array is returned or the timeout expires.
- **Not-found signaling**: For operations with a `not_found` validator (`post.get`, `post.comments`, `profile.posts`, `company.posts`, `jobs.get`, `profile.get`, `profile.details`, `profile.contact`, `company.get`, `company.people`, `school.get`), return `{"found": false}` or `{"not_found": true}` to trigger `404 not_found`.

### Example Override Workflow

```bash
# 1. Copy only the extractor you want to hot-fix into an override directory
mkdir -p ./custom-scripts
cp internal/scripts/profile.js ./custom-scripts/profile.js

# 2. Edit ./custom-scripts/profile.js and verify against Node DOM tests
node --test tests/profile-extractor.test.cjs

# 3. Start workey with the override directory (no Go rebuild required)
WORKEY_SECRET="replace-with-at-least-32-chars-of-random-secret" \
  ./workey -scripts-dir ./custom-scripts
```

Check `GET /v1/operations` or `GET /v1/health` to confirm `scripts_digest` and the overridden operation's `script_digest` reflect the new SHA-256 hash.
