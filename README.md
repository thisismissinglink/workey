# workey

`workey` is a standalone, contract-driven, pluggable browser execution worker. It exposes a local HMAC-authenticated HTTP/Unix-socket API that validates declarative operation contracts in Go, drives an existing Chrome/Chromium session over Chrome DevTools Protocol (CDP), and runs contract-validated JavaScript extractors.

## Architecture

```text
Caller (HTTP / Unix Socket + HMAC-SHA256)
  │
  ▼
internal/server       ──► HMAC-SHA256 auth (±60s window), media relay, /v1/* routing
  │
  ▼
internal/contract     ──► 30 declarative operation specs, param validation, result contracts
  │
  ├──► internal/scripts   ──► 25 embedded JS extractors + -scripts-dir runtime overlay & SHA-256 digests
  │
  └──► internal/browser   ──► Loopback Chrome CDP driver, DevToolsActivePort discovery, slot pool, auth guard
```

- **Thin Go core, pluggable JS extractors**: All parameter validation, URL building, slot concurrency, origin allowlisting, auth-wall detection, and JSON result validation live in Go (`internal/contract`, `internal/browser`). DOM/page extraction lives in self-contained JavaScript modules (`internal/scripts/*.js`) that can be overridden at runtime without recompiling.
- **Zero-trust local boundary**: Listens on loopback TCP (`127.0.0.1:9001`) or a `0600` Unix domain socket by default, enforces `WORKEY_SECRET` (minimum 32 characters) HMAC-SHA256 signing on requests, restricts Chrome CDP to loopback WebSocket endpoints, and restricts navigation to allowlisted origins.

## Quickstart

### 1. Build the single binary

```bash
go build -o workey ./cmd/workey
```

### 2. Start Chrome/Chromium with remote debugging enabled

If `-chrome-ws` / `WORKEY_CHROME_WS` is omitted, `workey` automatically discovers `DevToolsActivePort` from:
- `$XDG_CONFIG_HOME/google-chrome/DevToolsActivePort`
- `$HOME/.config/google-chrome/DevToolsActivePort`
- `$HOME/.config/chromium/DevToolsActivePort`

```bash
google-chrome --remote-debugging-port=9222
```

### 3. Run `workey`

`WORKEY_SECRET` is required and must be at least 32 characters:

```bash
export WORKEY_SECRET="$(openssl rand -hex 32)"
./workey
```

### Configuration (Flags & Environment Variables)

| Flag | Environment Variable | Default | Description |
| --- | --- | --- | --- |
| — | `WORKEY_SECRET` | *(required)* | Shared HMAC-SHA256 signing secret (minimum 32 characters). |
| `-listen` | `WORKEY_LISTEN` | `127.0.0.1:9001` | Listen address (`host:port` or `unix:///path/to/workey.sock`). |
| `-allow-non-loopback` | `WORKEY_ALLOW_NON_LOOPBACK` | `false` | Allow binding TCP listeners to non-loopback addresses (`1`/`true`). |
| `-chrome-ws` | `WORKEY_CHROME_WS` | *(auto-discover)* | Explicit loopback Chrome CDP URL (`ws://127.0.0.1:<port>/devtools/browser/<id>`). |
| `-scripts-dir` | `WORKEY_SCRIPTS_DIR` | `""` | Directory of `*.js` files overlaying or extending embedded extractors. |
| `-max-slots` | `WORKEY_MAX_SLOTS` | `2` | Maximum concurrent browser execution slots (`1..8`). |
| `-min-delay` | `WORKEY_MIN_DELAY` | `0` | Minimum pacing delay before tab navigation (e.g., `250ms`). |
| `-jitter` | `WORKEY_JITTER` | `0` | Maximum random pacing jitter added to `-min-delay` (e.g., `500ms`). |
| `-public-health` | `WORKEY_PUBLIC_HEALTH` | `false` | Allow unauthenticated `GET /v1/health` (`1`/`true`). |

## Example Signed Request (`POST /v1/execute`)

Requests are signed with `X-Workey-Timestamp` (Unix seconds, ±60s window) and `X-Workey-Signature` (`sha256=<hex>` over `METHOD\nPATH\nTIMESTAMP\nSHA256_HEX(BODY)`):

```bash
TS="$(date +%s)"
BODY='{"operation":"profile.get","params":{"slug":"ada-lovelace"}}'
BODY_HASH="$(printf '%s' "$BODY" | sha256sum | awk '{print $1}')"
CANONICAL="$(printf 'POST\n/v1/execute\n%s\n%s' "$TS" "$BODY_HASH")"
SIG="$(printf '%s' "$CANONICAL" | openssl dgst -sha256 -hmac "$WORKEY_SECRET" -hex | awk '{print $NF}')"

curl -sS -X POST "http://127.0.0.1:9001/v1/execute" \
  -H "Content-Type: application/json" \
  -H "X-Workey-Timestamp: $TS" \
  -H "X-Workey-Signature: sha256=$SIG" \
  -d "$BODY"
```

See [docs/protocol.md](./docs/protocol.md) for the full wire protocol, all 30 operations, and error semantics, and [docs/openapi.json](./docs/openapi.json) for the OpenAPI 3.1.0 specification (also served at `GET /v1/openapi.json`).

## Swapping JS Extractors at Runtime (`-scripts-dir`)

Every operation maps to a `<script_id>.js` extractor compiled into the binary. To hot-fix or customize an extractor without rebuilding Go:

```bash
mkdir -p ./override-scripts
cp internal/scripts/profile.js ./override-scripts/profile.js
# Edit ./override-scripts/profile.js, then start workey with -scripts-dir:
./workey -scripts-dir ./override-scripts
```

`workey` overlays every non-empty `*.js` file found in `-scripts-dir` over the embedded scripts, recomputes per-script and combined `sha256:<hex>` digests, and reports the updated digests in `GET /v1/health`, `GET /v1/operations`, and `POST /v1/execute` responses.

## Testing

Run the Go unit/race suite and the Node DOM extractor tests:

```bash
go test -race ./...
node --test tests/*.test.cjs
```
