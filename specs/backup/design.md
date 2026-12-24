---
feature: backup
spec_status: approved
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
 backup_acks table                            2 check archive sha256 + checksums.json
 reminder job: "no copy in 7 days"            3 import into throwaway DB, export, compare
                                              4 fsync, atomic rename into daily/, rotate
                                              5 ack (best effort)
```

The server only reads; the client never writes to the server except the acknowledgement. The `export` scope reaches only the two export routes; the only things they write are the acknowledgement row and the record of which archive hashes were served, both bounded (R37.2f).

## Server

- **Export in one snapshot.** `export.Export` already builds the tables from one `store.Snapshot`, which runs in one transaction on the store's single connection (writers wait for it; a few megabytes today). A new `export.WriteArchive` writes the same files as a tar into a temporary file, computes its SHA-256 while writing and ends the transaction before anything is streamed (R34.2); then the endpoint streams it with `X-Luka-Archive-SHA256`, `Content-Type: application/x-tar`, `Cache-Control: no-store`, no `Content-Encoding` (R34.1–R34.6). The temporary file is `0600` in the process temp directory and removed after the response.
- **Checksums.** The archive carries a separate `checksums.json` (name → sha256 and size) and `manifest.json` is unchanged, because the importer decodes it with `DisallowUnknownFields`; an older binary imports the archive and ignores the extra file. `luka import` verifies `checksums.json` when present (R34.3–R34.3d).
- **Token scope.** `api_tokens` exists since migration 0004 with `scope IN ('read','write')`. The backup phase's migration (the next free number when it is implemented; the table is tiny and has no foreign keys pointing at it) rebuilds it with `id TEXT PRIMARY KEY` (random, short, shown by `token list` and used by `token revoke`), `label`, `scope IN ('read','write','export')` and copies every row, generating ids for old rows (R34.7b), creates `backup_acks(id INTEGER PRIMARY KEY AUTOINCREMENT, machine TEXT NOT NULL, archive_sha256 TEXT NOT NULL, verified_at TEXT NOT NULL, created_at TEXT NOT NULL)` and `served_exports(sha256 TEXT PRIMARY KEY, served_at TEXT NOT NULL)` (the hashes the server really served, last 100, so an acknowledgement cannot name an archive this server never served, R37.2b; any holder of an export token can still acknowledge a recent served hash without downloading it, a limit accepted by the threat model). Foreign keys do not reference these tables; the migration follows the store's migration procedure (failure injection per phase, `foreign_key_check` before commit, foreign keys restored on every exit), which the store generalizes from version 4 to the migration's version when this task starts (R34.7c, R34.7d). The data-api schema for `api_tokens` is amended to this shape; data-api task D-T11 reuses this phase's token commands and middleware and only adds the `read` and `write` routes.
- **PAT minimal mechanism.** The data-api spec describes PATs but implements none yet. This phase implements only what `export` needs, under the data-api contract so data-api reuses it: `luka token create --scope export --days N` prints the token once with its id (32 random bytes, base64url, prefix `luka_pat_` as in the data-api design), stores the SHA-256 hash, `luka token list` shows ids and metadata, never hashes or values; `luka token revoke <id>` revokes (R34.7e–R34.7g); a bearer middleware on `/v1/export*` resolves the hash, checks expiry and revocation and the scope; a PAT is refused on `/mcp` and an OAuth token on `/v1` (R34.7–R34.9). The owner runs `luka token create` himself on the server; no agent sees the token.
- **Rate limits.** 30 requests per minute per token, keyed by the token and not by the client address (R34.11); and the data-api R18.19c bound for failed lookups: more than 60 requests a minute whose token lookup fails get 429 after the lookup, while a valid token keeps being served (R34.11b). The failed-lookup counter is the same one D-T11 uses for all of `/v1`, implemented once, in memory.
- **HTTPS.** TLS is the existing front end's job; the client refuses non-HTTPS URLs except loopback (R35.1b).
- **Reminder line.** The reminder job of the bills phase (R33) asks `backup_acks` for the newest receipt time (the server's clock, not the client's); if none is newer than 7 days and an export token older than 7 days exists, the morning message gets "No verified backup copy in 7 days" (R37.3, R37.3d). It counts as something to report, so bills R33.5 reads "nothing to report" only without it (R37.3c); it needs the `LUKA_NTFY_*` variables like the rest of the reminder (R37.3e). This part depends on bills task BL-T8 and is implemented after it.

## Client (`internal/backup`, `cmd/luka`)

`luka backup pull --url U --token-file F --dir D [--machine NAME]`, `luka backup status --dir D [--max-age 7d]`.

1. Validate: URL is `https` or loopback; token file exists, non-empty, mode `0600` (R35.1b, R35.1c). Take the directory lock `D/.lock` (R35.8). Remove stale `D/tmp-*` (R35.5b). If `daily/luka-<today>.tar` exists, exit 0 (R35.6).
2. `GET` with the bearer header, 5-minute timeout, body capped at 256 MiB, into `D/tmp-<random>/archive.tar` (R35.1, R35.1e). Non-200: exit non-zero keeping everything (R35.7).
3. Compute SHA-256 while downloading; compare with `X-Luka-Archive-SHA256`; mismatch or missing header discards (R35.2, R35.2b).
4. Extract to a temporary directory with path checks (only regular files, no `..`, no absolute paths; R35.3b); verify `checksums.json` (R35.3).
5. **Round trip** (R35.4): import into a new SQLite file in the temporary directory with the same `export.Import` the server uses (so schema validation and domain rules apply), export it again, and compare every table's rows with the extracted ones (canonical JSON per row, order by primary key). Any difference or error discards (R35.4b).
6. Guards: refuse a newer format than the client supports (R35.10) and quarantine an archive whose revision is below the newest kept copy's unless `--accept-regression` (R35.11, R35.12); neither is rotated in.
7. `fsync` the archive, rename into `D/daily/luka-YYYY-MM-DD.tar` (same filesystem as the temporary file, since both are under `D`; R35.5); if `monthly/luka-YYYY-MM.tar` does not exist, hard-link it there, or copy to a temporary file, sync and rename (R36.2, R35.5b).
8. Rotate (the directory is synced first, R35.5c): keep the 14 newest `daily/luka-*.tar` and the 6 newest `monthly/luka-*.tar`, deleting only after the new copy is in place (R36.1–R36.3); other files are ignored (R36.7).
9. Acknowledge (best effort, R37.1, R37.1b; when today's copy already exists and `state.json` records a failed acknowledgement for it, the skip path retries the acknowledgement without downloading, R37.1c); write `state.json` (R36.6); remove temporaries (R35.4c).

Dates come from the local clock; `Persistent=true` makes a machine that was off run at the next boot, and a copy is "today's" by the machine's date.

`luka backup status` reads file names and `state.json`; `--max-age` makes it a health check (R36.5).

## Dotfiles card (separate repository, `40-dotfiles`)

Stow package `luka-backup/`:

- `.config/systemd/user/luka-backup.service`: `Type=oneshot`, `After=network-online.target`, `Wants=network-online.target`, `EnvironmentFile=%h/.config/luka/backup.env` (`LUKA_URL`, `LUKA_TOKEN_FILE`, `LUKA_BACKUP_DIR`), `ExecStart=%h/.local/bin/luka backup pull --url ${LUKA_URL} --token-file ${LUKA_TOKEN_FILE} --dir ${LUKA_BACKUP_DIR}`, `OnFailure=luka-backup-notify.service`.
- `.config/systemd/user/luka-backup.timer`: `OnBootSec=3min`, `OnCalendar=daily`, `OnCalendar=hourly` (retries, R38.2b), `Persistent=true`, `[Install] WantedBy=timers.target`.
- `.config/systemd/user/luka-backup-notify.service` and `.local/bin/luka-backup-notify`: `notify-send` with the failure line, at most once per day (a stamp file in `~/.cache/luka/`), since the hourly retries would otherwise notify up to 24 times a day (R38.5b); if `~/.config/luka/ntfy.env` exists, `curl` posts to the topic with the Bearer token passed through a header file, never on the command line (R38.6b).
- `README.md` and a section in `SYSTEMD.md`: create the token on the server (`luka token create --scope export --days 365`), write `~/.config/luka/backup.env` and the token file (`chmod 600`), `stow luka-backup`, `systemctl --user enable --now luka-backup.timer`.
- Checks (`check-units.sh`, `check-notify.sh`): `systemd-analyze --user verify`, grep that no URL or token is in the package, and the notifier against a local fake HTTP server (R38).

Amendments to approved specs are owned by tasks: data-api `api_tokens` schema and the `export` scope (BK-T3, with a note in data-api D-T11) and bills R33.5 reading "nothing to report" without the stale-backup line (BK-T8).

The `luka` binary on the PCs is built from this repository (`go build ./cmd/luka`, installed to `~/.local/bin`); the runbook says how.

## Restore runbook (`docs/restore-from-backup.md`)

1. Pick a copy: `ls ~/Backups/luka/daily ~/Backups/luka/monthly`.
2. Extract: `mkdir restore && tar -xf luka-YYYY-MM-DD.tar -C restore`.
3. **Local:** `luka import --dir restore --db ~/luka-restored.db`, then `luka serve` against it; compare `balances` with what the owner remembers.
4. **New server:** install the binary and service as in the deploy docs, copy the extracted directory, run `luka import`, start the service, create OAuth and export tokens again (they are never exported), re-register the MCP connector, run the restic restore only if the off-site copy is newer. After the server is restored from an older copy, the first pull on each PC needs `luka backup pull --accept-regression` once (R35.12), because the restored revision is below the newest kept copy's.
5. Check: schema version, row counts per table from the manifest, `luka backup status`.

## Threat model (STRIDE, short)

| Threat | Case | Control | Status |
|---|---|---|---|
| Spoofing | someone fetches the export | `export` PAT, hashed, expiring, revocable; 401 otherwise | planned tests R34.7, R34.9 |
| Tampering | a corrupted or altered download replaces a good copy | archive hash, `checksums.json` hashes, round-trip verification, atomic rename | planned tests R35.2, R35.3, R35.4b |
| Tampering | an archive with `../` entries | path checks | planned test R35.3b |
| Repudiation | who downloaded | log of token id, size and duration | planned test R34.10 |
| Information disclosure | export in transit, in logs, in caches, on the PC | HTTPS only, `no-store`, no compression, no token in logs, files `0600` in `0700` directories; encryption at rest is an open question | planned tests R34.6, R35.9; partly verified |
| Denial of service | repeated large exports | rate limit, size cap, one snapshot | planned tests R34.11, R35.1e |
| Elevation | a leaked export token writes | the scope only reaches the two export routes | planned tests R34.8, R34.8b |
| Prompt injection | none: no text from the export is shown to an agent by this feature | n/a | n/a |

## Failure matrix

| Situation | Result |
|---|---|
| Server unreachable or 5xx | non-zero exit, copies untouched, notifier runs |
| Hash mismatch, checksum mismatch or round-trip difference | download discarded, copies untouched, non-zero exit |
| Killed mid-download | only `tmp-*` leftovers, removed next run |
| Disk full | write fails before rename, copies untouched |
| Both machines pulled the same day | each keeps its own copy |
| No pull for 7 days | morning ntfy message says so |

## Testing

Go tests use synthetic data built in the test, `httptest` servers and temporary directories. The dotfiles checks run `systemd-analyze` and a local fake server. No real database, URL or token appears anywhere in either repository.
