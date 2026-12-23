---
feature: backup
spec_status: draft
harness: null
---

# Personal backup: design

Requirements: [requirements.md](requirements.md).

## Shape

```
 server (luka serve)                         owner's PC (laptop, gaming PC)
 ───────────────────                         ──────────────────────────────
 GET  /v1/export  ── tar + sha256 header ──▶ luka backup pull
 POST /v1/export/ack ◀── machine, sha256 ──   1 download to temp
 backup_acks table                            2 check archive sha256 + manifest sha256
 reminder job: "no copy in 7 days"            3 import into throwaway DB, export, compare
                                              4 fsync, atomic rename into daily/, rotate
                                              5 ack (best effort)
```

The server only reads; the client never writes to the server except the acknowledgement. Nothing on the server can be changed through the `export` scope.

## Server

- **Export in one snapshot.** `export.Write` already builds the tables from one `store.Snapshot`; the endpoint opens a read transaction (WAL gives a consistent view while writers continue), builds the tar into a temporary file (a few megabytes today), computes its SHA-256 while writing, then streams it with `X-Luka-Archive-SHA256`, `Content-Type: application/x-tar`, `Cache-Control: no-store`, no `Content-Encoding` (R34.1–R34.6). The temporary file is `0600` in the process temp directory and removed after the response.
- **Manifest checksums.** `TableInfo` gains `sha256` and `bytes` (additive, `omitempty`); `luka import` verifies them when present and imports as before when absent (R34.3, R34.3b, R34.3c).
- **Token scope.** `api_tokens` exists since migration 0004 with `scope IN ('read','write')`. The backup phase's migration (the next free number when it is implemented; the table is tiny and has no foreign keys pointing at it) rebuilds it with `scope IN ('read','write','export')` and copies every row (R34.7b), creates `backup_acks(id INTEGER PRIMARY KEY AUTOINCREMENT, machine TEXT NOT NULL, archive_sha256 TEXT NOT NULL, verified_at TEXT NOT NULL, created_at TEXT NOT NULL)` and `served_exports(sha256 TEXT PRIMARY KEY, served_at TEXT NOT NULL)` (the hashes the server really served, last 100, so an acknowledgement cannot be forged, R37.2b). Foreign keys do not reference these tables, so the rebuild runs inside the migration transaction and `foreign_key_check` stays empty.
- **PAT minimal mechanism.** The data-api spec describes PATs but implements none yet. This phase implements only what `export` needs, under the data-api contract so data-api reuses it: `luka token create --scope export --days N` prints the token once (32 random bytes, base64url, prefix `lk_`), stores the SHA-256 hash, `luka token revoke <id-prefix>` revokes; a bearer middleware on `/v1/export*` resolves the hash, checks expiry and revocation and the scope; a PAT is refused on `/mcp` and an OAuth token on `/v1` (R34.7–R34.9). The owner runs `luka token create` himself on the server; no agent sees the token.
- **Rate limit.** 30 requests per minute per token on the export routes (R34.11), in memory.
- **HTTPS.** The server sits behind the existing HTTPS front end; `X-Forwarded-Proto: http` is refused (R34.12). The client also refuses non-HTTPS URLs except loopback (R35.1b).
- **Reminder line.** The reminder job of the bills phase (R33) asks `backup_acks` for the newest `verified_at`; if none is newer than 7 days and at least one export token was ever created, the morning message gets "No verified backup copy in 7 days" (R37.3), alone it still sends (R37.3c). This part depends on bills task BL-T8 and is implemented after it.

## Client (`internal/backup`, `cmd/luka`)

`luka backup pull --url U --token-file F --dir D [--machine NAME]`, `luka backup status --dir D [--max-age 7d]`.

1. Validate: URL is `https` or loopback; token file exists, non-empty, mode `0600` (R35.1b, R35.1c). Take the directory lock `D/.lock` (R35.8). Remove stale `D/tmp-*` (R35.5b). If `daily/luka-<today>.tar` exists, exit 0 (R35.6).
2. `GET` with the bearer header, 5-minute timeout, body capped at 256 MiB, into `D/tmp-<random>/archive.tar` (R35.1, R35.1e). Non-200: exit non-zero keeping everything (R35.7).
3. Compute SHA-256 while downloading; compare with `X-Luka-Archive-SHA256`; mismatch or missing header discards (R35.2, R35.2b).
4. Extract to a temporary directory with path checks (only regular files, no `..`, no absolute paths; R35.3b); verify manifest checksums (R35.3).
5. **Round trip** (R35.4): import into a new SQLite file in the temporary directory with the same `export.Import` the server uses (so schema validation and domain rules apply), export it again, and compare every table's rows with the extracted ones (canonical JSON per row, order by primary key). Any difference or error discards (R35.4b).
6. `fsync` the archive, rename into `D/daily/luka-YYYY-MM-DD.tar` (same filesystem as the temporary file, since both are under `D`; R35.5); if `monthly/luka-YYYY-MM.tar` does not exist, copy it there (R35.2 monthly; R36.2).
7. Rotate: keep the 14 newest `daily/luka-*.tar` and the 6 newest `monthly/luka-*.tar`, deleting only after the new copy is in place (R36.1–R36.3); other files are ignored (R36.7).
8. Acknowledge (best effort, R37.1, R37.1b); write `state.json` (R36.6); remove temporaries (R35.4c).

Dates come from the local clock; `Persistent=true` makes a machine that was off run at the next boot, and a copy is "today's" by the machine's date.

`luka backup status` reads file names and `state.json`; `--max-age` makes it a health check (R36.5).

## Dotfiles card (separate repository, `40-dotfiles`)

Stow package `luka-backup/`:

- `.config/systemd/user/luka-backup.service`: `Type=oneshot`, `After=network-online.target`, `Wants=network-online.target`, `EnvironmentFile=%h/.config/luka/backup.env` (`LUKA_URL`, `LUKA_TOKEN_FILE`, `LUKA_BACKUP_DIR`), `ExecStart=%h/.local/bin/luka backup pull --url ${LUKA_URL} --token-file ${LUKA_TOKEN_FILE} --dir ${LUKA_BACKUP_DIR}`, `OnFailure=luka-backup-notify.service`.
- `.config/systemd/user/luka-backup.timer`: `OnBootSec=3min`, `OnCalendar=daily`, `Persistent=true`, `[Install] WantedBy=timers.target`.
- `.config/systemd/user/luka-backup-notify.service` and `.local/bin/luka-backup-notify`: `notify-send` with the failure line; if `~/.config/luka/ntfy.env` exists, `curl` posts to the topic with the Bearer token read from that file (never echoed).
- `README.md` and a section in `SYSTEMD.md`: create the token on the server (`luka token create --scope export --days 365`), write `~/.config/luka/backup.env` and the token file (`chmod 600`), `stow luka-backup`, `systemctl --user enable --now luka-backup.timer`.
- Checks (`check-units.sh`, `check-notify.sh`): `systemd-analyze --user verify`, grep that no URL or token is in the package, and the notifier against a local fake HTTP server (R38).

The `luka` binary on the PCs is built from this repository (`go build ./cmd/luka`, installed to `~/.local/bin`); the runbook says how.

## Restore runbook (`docs/restore-from-backup.md`)

1. Pick a copy: `ls ~/Backups/luka/daily ~/Backups/luka/monthly`.
2. Extract: `mkdir restore && tar -xf luka-YYYY-MM-DD.tar -C restore`.
3. **Local:** `luka import --dir restore --db ~/luka-restored.db`, then `luka serve` against it; compare `balances` with what the owner remembers.
4. **New server:** install the binary and service as in the deploy docs, copy the extracted directory, run `luka import`, start the service, create OAuth and export tokens again (they are never exported), re-register the MCP connector, run the restic restore only if the off-site copy is newer.
5. Check: schema version, row counts per table from the manifest, `luka backup status`.

## Threat model (STRIDE, short)

| Threat | Case | Control | Status |
|---|---|---|---|
| Spoofing | someone fetches the export | `export` PAT, hashed, expiring, revocable; 401 otherwise | planned tests R34.7, R34.9 |
| Tampering | a corrupted or altered download replaces a good copy | archive hash, manifest hash, round-trip verification, atomic rename | planned tests R35.2, R35.3, R35.4b |
| Tampering | an archive with `../` entries | path checks | planned test R35.3b |
| Repudiation | who downloaded | log of token id prefix, size and duration | planned test R34.10 |
| Information disclosure | export in transit, in logs, in caches, on the PC | HTTPS only, `no-store`, no compression, no token in logs, files `0600` in `0700` directories; encryption at rest is an open question | planned tests R34.6, R35.9; partly verified |
| Denial of service | repeated large exports | rate limit, size cap, one snapshot | planned tests R34.11, R35.1e |
| Elevation | a leaked export token writes | the scope only reaches the two export routes | planned tests R34.8, R34.8b |
| Prompt injection | none: no text from the export is shown to an agent by this feature | n/a | n/a |

## Failure matrix

| Situation | Result |
|---|---|
| Server unreachable or 5xx | non-zero exit, copies untouched, notifier runs |
| Hash mismatch, manifest mismatch or round-trip difference | download discarded, copies untouched, non-zero exit |
| Killed mid-download | only `tmp-*` leftovers, removed next run |
| Disk full | write fails before rename, copies untouched |
| Both machines pulled the same day | each keeps its own copy |
| No pull for 7 days | morning ntfy message says so |

## Testing

Go tests use synthetic data built in the test, `httptest` servers and temporary directories. The dotfiles checks run `systemd-analyze` and a local fake server. No real database, URL or token appears anywhere in either repository.
