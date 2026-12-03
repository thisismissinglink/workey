# PostgreSQL session store

`workey-sessions` manages versioned pooled sessions in PostgreSQL. It does not
print cookie values: `list` reports metadata only.

## PostgreSQL setup

Build the administrator CLI with `go build -o workey-sessions ./cmd/workey-sessions`.

Use a dedicated PostgreSQL database. Set `WORKEY_SESSIONS_DRIVER=postgres`
and `WORKEY_SESSIONS_DSN` for each process using the store. The same driver
supports a local socket or TCP:

| Connection | Example DSN (without a password) |
| --- | --- |
| Local Unix socket | `host=/var/run/postgresql dbname=workey user=workey_reader` |
| Remote PostgreSQL | `postgres://workey_reader@db.example.org:5432/workey?sslmode=verify-full` |

Supply credentials through a protected environment file or secret manager.
Use a hostname (or IP) that matches the server certificate for remote TLS.
Run the schema migration with the migration role before starting Workey:

```sh
workey-sessions migrate
```

Use distinct database roles for migration, the importer, and the worker. The
worker needs `SELECT` on `session_versions`; the importer needs `SELECT`,
`INSERT`, and `UPDATE` on that table. Give both roles `CONNECT` on the database
and `USAGE` on the schema. Keep DDL privileges with the migration role.

In database mode Workey loads the active sessions before listening and checks
for updates every `WORKEY_SESSIONS_REFRESH_INTERVAL` (default `30s`, Go duration
syntax). An unsuccessful read leaves the last successful snapshot in memory;
a successful read with zero active sessions empties the pool. Use either the
database configuration or `-sessions` / `WORKEY_SESSIONS_FILE`. Existing
file-based installs need no configuration changes. Wayfarer uses the same API.

## Commands

```sh
workey-sessions import --file /secure/path/sessions.jsonl
workey-sessions list --valid true
workey-sessions list --valid false
workey-sessions set-valid --id acct-01 --valid false
```

Input is the same JSONL format as the worker's file-based pool. Import rejects
an empty file and commits a valid batch as one transaction. Reimporting the
same values updates `last_seen_at`; changed values create a new version. A
session that was omitted stays as it was. `list` returns metadata ordered from
newest to oldest, without session cookies. `set-valid` changes the latest
version of the given ID; it does not reactivate older versions. A manually
disabled session stays disabled through future imports until explicitly
reactivated. `valid` controls pool eligibility; it does not indicate that the
provider has accepted or checked the credentials.

Expired historical payloads can be set to `NULL` by a database administrator
while retaining their metadata. Keep the payload of a disabled version if you
intend to reactivate that version without importing again.

## Scheduled imports

Save the following script as `~/.local/bin/workey-refresh-sessions` and make
it executable. Put `wow` and `workey-sessions` in `~/.local/bin` or use their
absolute paths. Run only one scheduled importer per profile set; systemd
does not start a second copy of the same active oneshot service.

```sh
#!/bin/sh
set -eu
umask 077
export PATH="$HOME/.local/bin:$PATH"
tmpdir="$(mktemp -d "${TMPDIR:-/tmp}/workey-sessions.XXXXXXXX")"
tmp="$tmpdir/sessions.jsonl"
cleanup() { rm -f "$tmp"; rmdir "$tmpdir" 2>/dev/null || true; }
trap cleanup EXIT
trap 'exit 1' HUP INT TERM

wow sessions export --output "$tmp"
test -s "$tmp"
workey-sessions import --file "$tmp"
```

Example `~/.config/systemd/user/workey-sessions-refresh.service`:

```ini
[Unit]
Description=Refresh workey session store

[Service]
Type=oneshot
EnvironmentFile=%h/.config/workey/session-import.env
ExecStart=%h/.local/bin/workey-refresh-sessions
```

Example `~/.config/systemd/user/workey-sessions-refresh.timer` (refresh every
six hours, with a randomized delay):

```ini
[Unit]
Description=Periodically refresh workey sessions

[Timer]
OnBootSec=5min
OnUnitActiveSec=6h
RandomizedDelaySec=10min
Unit=workey-sessions-refresh.service

[Install]
WantedBy=timers.target
```

Enable it with `systemctl --user daemon-reload` and
`systemctl --user enable --now workey-sessions-refresh.timer`. Set the
importer's `WORKEY_SESSIONS_DRIVER` and `WORKEY_SESSIONS_DSN` in the protected
environment file. The service must run under the account whose browser
profiles Wow reads.

## Tests

`go test -race ./...` runs the Workey suite. To also run the PostgreSQL tests,
set `WORKEY_TEST_POSTGRES_DSN` to a test database where the role can create
and drop temporary test schemas.
