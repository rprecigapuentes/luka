---
feature: backup
spec_status: draft
card_exception: personal repository; no company card or kanban id
format_exception: this repository's established spec format (front matter above, no company nine-field header)
harness: null
---

# Personal backup of the Luka database: requirements

Owner request 2026-12-23: an automatic copy of the production database onto the owner's own PCs (a laptop and a gaming PC, both Linux with HyDE), in case the server fails. The server already has an off-site restic backup (AutomindAI ORG-120); this is a personal copy on top of it. Builds on export format 2 (data-api D-T2, merged) and carries the current export format whenever it changes (format 3 after the bills phase).

## Scope

In: a read-only authenticated export endpoint on the server (`GET /v1/export`) behind a PAT of scope `export` only; a client command `luka backup pull` that downloads, checks the sha256, verifies by a round trip into a throwaway database and only then rotates the copy into place (14 daily, 6 monthly); `luka backup status`; a verification acknowledgement to the server so the morning ntfy message can say that no machine made a good copy in 7 days; a systemd user service and timer plus a failure notifier in the dotfiles repo; a restore runbook; synthetic-data tests against a fake HTTP server.

Out: encryption of the copies at rest (open question 1), the restic job (ORG-120), the ntfy server (ORG-126), the rest of the REST API and the `read`/`write` PAT scopes (data-api), Windows and macOS clients, incremental or differential copies, restoring automatically.

## Rules that hold for every task

- **No real data outside the owner's machines.** Tests and fixtures use synthetic data only; no export of the real database is ever committed, pasted or sent to a service. The token and the server URL are never committed (they live in `~/.config/luka/`).
- **A good copy is never replaced by a bad one.** Any failure before the final rename leaves every existing copy untouched.
- Files containing financial data are created `0600`, directories `0700`; the token file must be `0600` or the client refuses it.
- Every criterion is one verifiable behavior with a named test; `(int)` marks an integration test.
- The 12 original tools and the existing commands keep behavior; `TestNetWorth` is untouched.

## R34. Export endpoint and the `export` scope (server)

| ID | Criterion | Test | Result |
|---|---|---|---|
| R34.1 | WHEN `GET /v1/export` is called with a valid `export` PAT THE SYSTEM SHALL answer 200 with a tar archive of the current export (the manifest and one JSON file per table) | httpserver: TestExportEndpointServesArchive (int) | — |
| R34.2 | THE SYSTEM SHALL take the export inside one read transaction, so a write that commits during the download is either wholly in the archive or wholly absent | export: TestExportIsOneSnapshot (int) | — |
| R34.3 | THE SYSTEM SHALL add to the manifest, for every table file, its `sha256` and byte size (an additive field: older importers ignore it) | export: TestManifestHasChecksums | — |
| R34.3b | WHEN `luka import` reads a manifest with checksums THE SYSTEM SHALL verify each file and reject the import on a mismatch | export: TestImportVerifiesChecksums (int) | — |
| R34.3c | WHEN `luka import` reads a manifest without checksums THE SYSTEM SHALL import as before | export: TestImportWithoutChecksums | — |
| R34.4 | THE SYSTEM SHALL send the `sha256` of the whole archive in the header `X-Luka-Archive-SHA256` | httpserver: TestExportArchiveHashHeader (int) | — |
| R34.5 | THE SYSTEM SHALL exclude OAuth data, API tokens, preview tokens, idempotency records and reminder state from the archive | export: TestExportExcludesSecrets (int) | — |
| R34.6 | THE SYSTEM SHALL answer with `Cache-Control: no-store` and no compression | httpserver: TestExportNoStoreNoCompression | — |
| R34.7 | WHEN `luka token create --scope export --days N` runs THE SYSTEM SHALL print a token once and store only its SHA-256 | auth: TestExportTokenStoredHashed (int) | — |
| R34.7b | THE SYSTEM SHALL widen `api_tokens.scope` to accept `export` in a forward-only migration that keeps every existing token row | store: TestMigrateApiTokenScopeExport (int) | — |
| R34.8 | THE SYSTEM SHALL accept an `export` PAT only on `GET /v1/export` and `POST /v1/export/ack` and answer 403 `insufficient_scope` elsewhere on `/v1` | httpserver: TestExportScopeLimited (int) | — |
| R34.8b | THE SYSTEM SHALL answer 403 `insufficient_scope` when a `read` or `write` PAT calls `GET /v1/export` | httpserver: TestOtherScopesCannotExport (int) | — |
| R34.9 | THE SYSTEM SHALL answer 401 for a missing, unknown, expired or revoked token and 401 for any token on `/mcp` that is a PAT | httpserver: TestExportAuthFailures (int) | — |
| R34.10 | THE SYSTEM SHALL never log the token and SHALL log each export request with the token's id prefix, size and duration only | httpserver: TestExportLogsNoSecrets (int) | — |
| R34.11 | WHEN a token is used from more than 30 requests in a minute THE SYSTEM SHALL answer 429 with `Retry-After` | httpserver: TestExportRateLimited (int) | — |
| R34.12 | THE SYSTEM SHALL serve `GET /v1/export` only to requests the server's existing HTTPS front end forwards; plain HTTP requests marked as such by the proxy header are refused | httpserver: TestExportRefusesPlainHTTP | — |

## R35. `luka backup pull` (client)

| ID | Criterion | Test | Result |
|---|---|---|---|
| R35.1 | WHEN `luka backup pull --url U --token-file F --dir D` runs THE SYSTEM SHALL download the archive to a temporary file inside `D` | backup: TestPullDownloadsToTemp (int, fake server) | — |
| R35.1b | IF `U` is not `https` and its host is not `localhost` or a loopback address THEN THE SYSTEM SHALL refuse before any request | backup: TestPullRefusesPlainHTTP | — |
| R35.1c | IF the token file is missing, empty or readable by group or others THEN THE SYSTEM SHALL refuse with a message and exit non-zero, sending nothing | backup: TestPullTokenFileChecks | — |
| R35.1d | THE SYSTEM SHALL send the token only as an `Authorization: Bearer` header and never print or log it | backup: TestPullTokenNotLogged | — |
| R35.1e | THE SYSTEM SHALL time out a pull after 5 minutes and cap the archive at 256 MiB | backup: TestPullLimits | — |
| R35.2 | WHEN the archive's sha256 differs from `X-Luka-Archive-SHA256` THE SYSTEM SHALL discard the download and exit non-zero without touching any copy | backup: TestPullRejectsHashMismatch (int) | — |
| R35.2b | IF the header is absent THEN THE SYSTEM SHALL discard the download and exit non-zero | backup: TestPullRejectsMissingHash | — |
| R35.3 | WHEN the manifest checksums do not match the archive's files THE SYSTEM SHALL discard the download and exit non-zero | backup: TestPullRejectsManifestMismatch (int) | — |
| R35.3b | THE SYSTEM SHALL reject archive entries whose path leaves the extraction directory or that are not regular files | backup: TestPullRejectsPathTraversal | — |
| R35.4 | THE SYSTEM SHALL verify the archive by importing it into a throwaway database in a temporary directory, exporting that database again and comparing every table row for row | backup: TestVerifyRoundTrip (int) | — |
| R35.4b | IF the round trip differs or the import fails THEN THE SYSTEM SHALL discard the download, exit non-zero and keep every existing copy | backup: TestVerifyFailureKeepsGoodCopy (int) | — |
| R35.4c | THE SYSTEM SHALL delete the throwaway database and every temporary file on success and on failure | backup: TestPullCleansTemporaries (int) | — |
| R35.5 | WHEN verification succeeds THE SYSTEM SHALL move the archive into `D/daily/luka-YYYY-MM-DD.tar` by an atomic rename in the same filesystem, after syncing it | backup: TestPullRenamesAtomically (int) | — |
| R35.5b | IF the process is killed between download and rename THEN THE SYSTEM SHALL leave no partial file in `daily/` and SHALL remove stale temporaries on the next run | backup: TestKilledPullLeavesNoPartial (int) | — |
| R35.6 | WHEN today's copy already exists THE SYSTEM SHALL make no request and exit zero | backup: TestPullSkipsWhenTodayExists | — |
| R35.6b | THE SYSTEM SHALL take its dates from the local clock of the machine | backup: TestPullUsesLocalDate | — |
| R35.7 | WHEN the server answers 401, 403, 429 or 5xx THE SYSTEM SHALL exit non-zero with a message naming the status and keep every copy | backup: TestPullServerErrors | — |
| R35.8 | WHEN two pulls run at once on one directory THE SYSTEM SHALL let one proceed and the other exit zero with a message, by a lock file | backup: TestPullLocked (int) | — |
| R35.9 | THE SYSTEM SHALL create copy files `0600` and directories `0700` | backup: TestPullPermissions | — |

## R36. Retention and `luka backup status`

| ID | Criterion | Test | Result |
|---|---|---|---|
| R36.1 | WHEN a new daily copy is verified THE SYSTEM SHALL keep the 14 newest files of `daily/` and delete older ones | backup: TestRetentionDaily (int) | — |
| R36.2 | WHEN a verified copy is the first of its calendar month THE SYSTEM SHALL also place it as `monthly/luka-YYYY-MM.tar` | backup: TestMonthlyCopyCreated (int) | — |
| R36.2b | THE SYSTEM SHALL keep the 6 newest files of `monthly/` and delete older ones | backup: TestRetentionMonthly (int) | — |
| R36.3 | THE SYSTEM SHALL delete old copies only after the new copy is in place and verified | backup: TestRetentionAfterNewCopy (int) | — |
| R36.4 | WHEN a machine was off for days THE SYSTEM SHALL keep the old copies, since retention counts files and not days | backup: TestRetentionCountsFilesNotDays | — |
| R36.5 | WHEN `luka backup status --dir D` runs THE SYSTEM SHALL print the newest good copy's file name, its date and its age | backup: TestStatusPrintsLastGood | — |
| R36.5b | WHEN `--max-age 7d` is given and the newest copy is older THE SYSTEM SHALL exit non-zero | backup: TestStatusMaxAge | — |
| R36.5c | WHEN there is no copy THE SYSTEM SHALL say so and exit non-zero | backup: TestStatusNoCopy | — |
| R36.6 | THE SYSTEM SHALL record in `D/state.json` the time and file of the last good pull and the time and message of the last failure | backup: TestStateFileRecorded (int) | — |
| R36.7 | THE SYSTEM SHALL ignore files in `D` that do not match its names when rotating | backup: TestRotationIgnoresForeignFiles | — |

## R37. Acknowledgement and the stale-copy warning

| ID | Criterion | Test | Result |
|---|---|---|---|
| R37.1 | WHEN a pull is verified THE SYSTEM SHALL tell the server by `POST /v1/export/ack` with the machine name, the archive sha256 and the verification time | backup: TestPullSendsAck (int) | — |
| R37.1b | IF the acknowledgement fails THEN THE SYSTEM SHALL still keep the copy and exit zero, recording the failure in `state.json` | backup: TestAckFailureKeepsCopy (int) | — |
| R37.2 | WHEN the server receives an acknowledgement for the sha256 of an archive it served THE SYSTEM SHALL store the machine name and time in `backup_acks` | httpserver: TestAckStored (int) | — |
| R37.2b | IF the sha256 was not served by this server THEN THE SYSTEM SHALL answer 400 and store nothing | httpserver: TestAckUnknownHashRejected (int) | — |
| R37.2c | THE SYSTEM SHALL keep at most the 100 newest acknowledgements | store: TestAckRetention (int) | — |
| R37.3 | WHEN no acknowledgement is newer than 7 days THE SYSTEM SHALL add the line "No verified backup copy in 7 days" to the morning ntfy message of the reminder job | reminder: TestStaleBackupLine (int) | — |
| R37.3b | WHEN an acknowledgement is newer than 7 days THE SYSTEM SHALL add no backup line | reminder: TestNoBackupLineWhenFresh (int) | — |
| R37.3c | WHEN the stale line is the only content THE SYSTEM SHALL still send the message | reminder: TestStaleLineAloneIsSent (int) | — |
| R37.3d | WHEN no export PAT was ever created THE SYSTEM SHALL add no backup line | reminder: TestNoLineWithoutBackupSetup (int) | — |

## R38. Scheduling and notification (dotfiles repository)

| ID | Criterion | Test | Result |
|---|---|---|---|
| R38.1 | THE SYSTEM SHALL provide in the dotfiles a stow package `luka-backup` with `luka-backup.service` and `luka-backup.timer` under `.config/systemd/user/` | dotfiles: check-units.sh (systemd-analyze verify) | — |
| R38.2 | THE SYSTEM SHALL set in the timer `OnBootSec=3min`, `OnCalendar=daily`, `Persistent=true` | dotfiles: check-units.sh | — |
| R38.3 | THE SYSTEM SHALL order the service after `network-online.target` and want it | dotfiles: check-units.sh | — |
| R38.4 | THE SYSTEM SHALL read the server URL and token path from `~/.config/luka/backup.env` and the token from a `0600` file in `~/.config/luka/`, neither stored in the repository | dotfiles: check-units.sh (no URL or token in the package) | — |
| R38.5 | WHEN the service fails THE SYSTEM SHALL run a notifier unit that calls `notify-send` | dotfiles: check-notify.sh | — |
| R38.6 | WHERE `~/.config/luka/ntfy.env` exists THE SYSTEM SHALL also post the failure to the ntfy topic with a Bearer token and never print the token | dotfiles: check-notify.sh (fake server) | — |
| R38.7 | WHERE `ntfy.env` does not exist THE SYSTEM SHALL skip ntfy silently | dotfiles: check-notify.sh | — |
| R38.8 | THE SYSTEM SHALL run unchanged on both machines with the same package | dotfiles: README.md documents `stow` for both | — |
| R38.9 | THE SYSTEM SHALL document the first-time setup (create the token on the server, place the files, enable the timer) in the dotfiles `SYSTEMD.md` | dotfiles: review | — |

## R39. Restore runbook and data hygiene

| ID | Criterion | Test | Result |
|---|---|---|---|
| R39.1 | THE SYSTEM SHALL ship `docs/restore-from-backup.md` covering a new server and a local instance | docs: review | — |
| R39.2 | THE SYSTEM SHALL make the runbook's commands work against a synthetic copy: extract the archive and run `luka import` into a new database | backup: TestRunbookRestoreSteps (int) | — |
| R39.3 | THE SYSTEM SHALL show, after the runbook's import, the same balances, net worth and allowance week as the source database | backup: TestRestoredFiguresMatch (int) | — |
| R39.4 | THE SYSTEM SHALL contain no real data, token or server address in the repository, tests or fixtures | repo: gitleaks job plus TestNoRealDataInFixtures | — |
| R39.5 | THE SYSTEM SHALL run every backup test against a fake HTTP server (`httptest`) and no test SHALL contact a real Luka or ntfy server | backup: TestFakeServerOnly | — |

## Open questions for the owner (none blocks the work)

1. **Encryption at rest.** The copies on the PCs are plain tar files `0600` in the owner's home. Encrypting them with `age` (public key on the PCs, private key kept offline) would protect a stolen laptop; it costs a key to manage and a decrypt step in the restore.
2. **A PC that stays off for weeks.** Retention counts files, so a long absence keeps the old copies; the warning "no verified copy in 7 days" fires on the server side while any machine is off, and stops when either machine pulls again.
3. **Two machines, one copy each.** Each PC keeps its own set; nothing syncs them. If the owner wants one authoritative copy, one machine can be the only puller.
4. **Export size.** The 256 MiB cap is far above today's few megabytes; revisit if attachments or documents ever enter the export.
