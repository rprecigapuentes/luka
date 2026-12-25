---
feature: backup
spec_status: approved
card_exception: personal repository; no company card or kanban id
format_exception: this repository's established spec format (front matter above, no company nine-field header)
harness: null
---

# Personal backup of the Luka database: requirements

Owner request 2026-12-23: an automatic copy of the production database onto the owner's own PCs (a laptop and a gaming PC, both Linux with HyDE), in case the server fails. The server already has an off-site restic backup (AutomindAI ORG-120); this is a personal copy on top of it. Builds on export format 2 (data-api D-T2, merged) and carries the current export format whenever it changes. Migration numbers are assigned in implementation order: this phase's migration takes the next free number when BK-T3 starts, and the bills and debts specs' numbers shift by one as a mechanical text change made at the start of each of their tasks.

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
| R34.2 | THE SYSTEM SHALL build the export from one database transaction on the store's single connection and end that transaction before streaming, so a write is either wholly in the archive or wholly absent and a slow client never blocks writers | export: TestExportIsOneSnapshot (int) | — |
| R34.2b | THE SYSTEM SHALL remove the server's temporary archive file after each response, and at start-up any left by a crash | httpserver: TestExportTempFileRemoved (int) | — |
| R34.3 | THE SYSTEM SHALL write in the archive a separate file `checksums.json` with the `sha256` and byte size of every other file, and leave `manifest.json` byte-for-byte as the current export writes it, so an importer built before this change still reads the archive | export: TestChecksumsInSeparateFile | — |
| R34.3b | WHEN `luka import` finds `checksums.json` THE SYSTEM SHALL verify each file and reject the import on a mismatch | export: TestImportVerifiesChecksums (int) | — |
| R34.3c | WHEN `luka import` finds no `checksums.json` THE SYSTEM SHALL import as before | export: TestImportWithoutChecksums | — |
| R34.3d | THE SYSTEM SHALL let an importer built before this change import the archive's tables, ignoring `checksums.json` | export: TestOldImporterIgnoresChecksums | — |
| R34.4 | THE SYSTEM SHALL send the `sha256` of the whole archive in the header `X-Luka-Archive-SHA256` | httpserver: TestExportArchiveHashHeader (int) | — |
| R34.5 | THE SYSTEM SHALL exclude OAuth data, API tokens, preview tokens, idempotency records, reminder state, `backup_acks` and `served_exports` from the archive | export: TestArchiveExcludesSecrets (int) | — |
| R34.6 | THE SYSTEM SHALL answer with `Cache-Control: no-store` | httpserver: TestExportNoStore | — |
| R34.6b | THE SYSTEM SHALL answer without compression | httpserver: TestExportNoCompression | — |
| R34.7 | WHEN `luka token create --scope export --days N [--label L]` runs THE SYSTEM SHALL print the token once with its `id`, and store only the SHA-256 of the token | auth: TestExportTokenStoredHashed (int) | — |
| R34.7a | THE SYSTEM SHALL format the token as `luka_pat_` followed by 32 random bytes in base64url, as the data-api PAT design says | auth: TestTokenFormat | — |
| R34.7e | WHEN `luka token list` runs THE SYSTEM SHALL print each token's id, scope, label, creation, expiry and revocation, and never its hash or value | auth: TestTokenListShowsNoSecrets (int) | — |
| R34.7f | WHEN `luka token revoke <id>` runs THE SYSTEM SHALL mark that token revoked and answer 401 for it from then on | auth: TestTokenRevoke (int) | — |
| R34.7g | IF `luka token revoke` names an unknown id THEN THE SYSTEM SHALL exit non-zero and change nothing | auth: TestTokenRevokeUnknown | — |
| R34.7b | THE SYSTEM SHALL rebuild `api_tokens` in a forward-only migration with `id TEXT PRIMARY KEY`, `label`, `scope IN ('read','write','export')` and every existing row kept (an `id` generated for old rows), amending the data-api schema accordingly | store: TestMigrateApiTokenScopeExport (int) | — |
| R34.7c | IF any statement of that migration fails THEN THE SYSTEM SHALL leave the database at its previous version, unchanged | store: TestMigrateApiTokensRollsBack (int, failure injected per phase) | — |
| R34.7d | IF `foreign_key_check` reports a row THEN THE SYSTEM SHALL abort that migration before commit, and foreign keys SHALL read on afterwards on the same store | store: TestMigrateApiTokensForeignKeyCheck (int) | — |
| R34.8 | THE SYSTEM SHALL accept an `export` PAT only on `GET /v1/export` and `POST /v1/export/ack` and answer 403 `insufficient_scope` on every other `/v1` route (tested with a stub route registered by the test, since no other route exists yet) | httpserver: TestExportScopeLimited (int) | — |
| R34.8b | THE SYSTEM SHALL answer 403 `insufficient_scope` when a `read` or `write` PAT calls `GET /v1/export` | httpserver: TestOtherScopesCannotExport (int) | — |
| R34.9 | THE SYSTEM SHALL answer 401 for a missing, unknown, expired or revoked token and 401 for any token on `/mcp` that is a PAT | httpserver: TestExportAuthFailures (int) | — |
| R34.10 | THE SYSTEM SHALL never log the token | httpserver: TestExportNeverLogsToken (int) | — |
| R34.10b | THE SYSTEM SHALL log each export request with the token's id, the archive size and the duration only | httpserver: TestExportLogFields (int) | — |
| R34.11 | WHEN one token is used for more than 30 requests in a minute THE SYSTEM SHALL answer 429 with `Retry-After` for that token, keyed by the token and not by the client address | httpserver: TestExportRateLimited (int) | — |
| R34.11b | WHEN more than 60 requests with invalid or missing tokens reach the export routes in a minute THE SYSTEM SHALL answer 429 to further requests whose token lookup fails, as data-api R18.19c does for `/v1`, and keep serving a valid token | httpserver: TestExportAuthFloodBounded (int) | — |

## R35. `luka backup pull` (client)

| ID | Criterion | Test | Result |
|---|---|---|---|
| R35.1 | WHEN `luka backup pull --url U --token-file F --dir D` runs THE SYSTEM SHALL download the archive to a temporary file inside `D` | backup: TestPullDownloadsToTemp (int, fake server) | — |
| R35.1b | IF `U` is not `https` and its host is not `localhost` or a loopback address THEN THE SYSTEM SHALL refuse before any request | backup: TestPullRefusesPlainHTTP | — |
| R35.1c | IF the token file is missing, empty or readable by group or others THEN THE SYSTEM SHALL refuse with a message and exit non-zero, sending nothing | backup: TestPullTokenFileChecks | — |
| R35.1d | THE SYSTEM SHALL send the token only as an `Authorization: Bearer` header | backup: TestPullTokenOnlyInHeader | — |
| R35.1f | THE SYSTEM SHALL never print or log the token | backup: TestPullTokenNotLogged | — |
| R35.1e | THE SYSTEM SHALL time out a pull after 5 minutes | backup: TestPullTimeout | — |
| R35.1g | THE SYSTEM SHALL cap the archive at 256 MiB | backup: TestPullSizeCap | — |
| R35.2 | WHEN the archive's sha256 differs from `X-Luka-Archive-SHA256` THE SYSTEM SHALL discard the download and exit non-zero without touching any copy | backup: TestPullRejectsHashMismatch (int) | — |
| R35.2b | IF the header is absent THEN THE SYSTEM SHALL discard the download and exit non-zero | backup: TestPullRejectsMissingHash | — |
| R35.3 | WHEN the checksums in `checksums.json` do not match the archive's files THE SYSTEM SHALL discard the download and exit non-zero without touching any copy | backup: TestPullRejectsChecksumMismatch (int) | — |
| R35.3b | THE SYSTEM SHALL reject archive entries that are not regular files | backup: TestPullRejectsNonRegular | — |
| R35.3c | THE SYSTEM SHALL reject entries whose path leaves the extraction directory | backup: TestPullRejectsPathTraversal | — |
| R35.3d | THE SYSTEM SHALL accept only the entry names `manifest.json`, `checksums.json` and the table files the manifest lists | backup: TestPullEntryAllowList | — |
| R35.4 | THE SYSTEM SHALL verify the archive by importing it into a throwaway database in a temporary directory, exporting that database again and comparing every table row for row | backup: TestVerifyRoundTrip (int) | — |
| R35.4b | IF the round trip differs or the import fails THEN THE SYSTEM SHALL discard the download, exit non-zero and keep every existing copy | backup: TestVerifyFailureKeepsGoodCopy (int) | — |
| R35.4c | THE SYSTEM SHALL delete the throwaway database and every temporary file on success and on failure | backup: TestPullCleansTemporaries (int) | — |
| R35.5 | WHEN verification succeeds THE SYSTEM SHALL sync the archive and rename it into `D/daily/luka-YYYY-MM-DD.tar` within the same filesystem | backup: TestPullRenamesAtomically (int) | — |
| R35.5c | THE SYSTEM SHALL sync the directory after the rename and before deleting any old copy | backup: TestDirSyncBeforeDelete | — |
| R35.5b | IF the process is killed at any point THEN THE SYSTEM SHALL leave no partial file under its final name in `daily/` or `monthly/` and SHALL remove stale temporaries on the next run | backup: TestKilledPullLeavesNoPartial (int) | — |
| R35.6 | WHEN today's copy already exists THE SYSTEM SHALL make no request and exit zero | backup: TestPullSkipsWhenTodayExists | — |
| R35.6b | THE SYSTEM SHALL take its dates from the local clock of the machine | backup: TestPullUsesLocalDate | — |
| R35.7 | WHEN the server answers 401, 403, 429 or 5xx THE SYSTEM SHALL exit non-zero with a message naming the status | backup: TestPullServerErrors | — |
| R35.7b | WHEN the server answers an error THE SYSTEM SHALL keep every copy | backup: TestPullErrorKeepsCopies (int) | — |
| R35.8 | WHEN two pulls run at once on one directory THE SYSTEM SHALL let one proceed and the other exit zero with a message, using an advisory `flock` that a killed process releases | backup: TestPullLocked (int) | — |
| R35.9 | THE SYSTEM SHALL create copy files `0600` and directories `0700` | backup: TestPullPermissions | — |
| R35.10 | IF the archive's format or schema version is above what the client supports THEN THE SYSTEM SHALL refuse it with the message that the client is too old, record it in `state.json` and exit non-zero | backup: TestPullRefusesNewerFormat | — |
| R35.11 | IF the archive's revision is below the newest kept copy's revision THEN THE SYSTEM SHALL not rotate it in, save it under `D/quarantine/` (the 3 newest kept), record a warning in `state.json` and exit non-zero | backup: TestRegressedArchiveQuarantined (int) | — |
| R35.12 | WHERE `--accept-regression` is given THE SYSTEM SHALL rotate in an archive whose revision is below the newest copy's (used after restoring the server from an older copy) | backup: TestAcceptRegressionFlag (int) | — |

## R36. Retention and `luka backup status`

| ID | Criterion | Test | Result |
|---|---|---|---|
| R36.1 | WHEN a new daily copy is verified THE SYSTEM SHALL keep the 14 newest files of `daily/` and delete older ones | backup: TestRetentionDaily (int) | — |
| R36.2 | WHEN a verified copy is the first of its calendar month THE SYSTEM SHALL also place it as `monthly/luka-YYYY-MM.tar` by hard link, or by copy to a temporary file, sync and rename when linking is impossible | backup: TestMonthlyCopyCreated (int) | — |
| R36.2b | THE SYSTEM SHALL keep the 6 newest files of `monthly/` and delete older ones | backup: TestRetentionMonthly (int) | — |
| R36.3 | THE SYSTEM SHALL delete old copies only after the new copy is in place and verified | backup: TestRetentionAfterNewCopy (int) | — |
| R36.4 | WHEN a machine was off for days THE SYSTEM SHALL keep the old copies, since retention counts files and not days | backup: TestRetentionCountsFilesNotDays | — |
| R36.5 | WHEN `luka backup status --dir D` runs THE SYSTEM SHALL print the newest good copy's file name, its date and its age, the age counting from the time the copy was verified (`state.json` `last_good.time`, when it is for that file and not in the future) and otherwise from the start of the file's date; under one hour it is shown in minutes | backup: TestStatusPrintsLastGood, TestStatusAgeFromLastGoodTime, TestStatusAgeIgnoresUnusableLastGood; cmd/luka: TestFormatAge | — |
| R36.5b | WHEN `--max-age 7d` is given and the newest copy is older THE SYSTEM SHALL exit non-zero | backup: TestStatusMaxAge | — |
| R36.5c | WHEN there is no copy THE SYSTEM SHALL say so and exit non-zero | backup: TestStatusNoCopy | — |
| R36.6 | THE SYSTEM SHALL record in `D/state.json` the time and file of the last good pull | backup: TestStateFileGood (int) | — |
| R36.6b | THE SYSTEM SHALL record in `D/state.json` the time and message of the last failure or warning | backup: TestStateFileFailure (int) | — |
| R36.7 | THE SYSTEM SHALL ignore files in `D` that do not match its names when rotating | backup: TestRotationIgnoresForeignFiles | — |

## R37. Acknowledgement and the stale-copy warning

| ID | Criterion | Test | Result |
|---|---|---|---|
| R37.0 | THE SYSTEM SHALL name the machine by `--machine`, defaulting to the host name, limited to 64 characters of `[A-Za-z0-9._-]` | backup: TestMachineNameRules | — |
| R37.1 | WHEN a pull is verified THE SYSTEM SHALL tell the server by `POST /v1/export/ack` with the machine name, the archive sha256 and the verification time | backup: TestPullSendsAck (int) | — |
| R37.1b | IF the acknowledgement fails THEN THE SYSTEM SHALL still keep the copy and exit zero, recording the failure in `state.json` | backup: TestAckFailureKeepsCopy (int) | — |
| R37.1c | WHEN today's copy exists and `state.json` records a failed acknowledgement for it THE SYSTEM SHALL retry the acknowledgement without downloading | backup: TestAckRetriedOnSkip (int) | — |
| R37.2 | WHEN the server receives an acknowledgement for the sha256 of an archive it served THE SYSTEM SHALL store the machine name and the server's receipt time in `backup_acks` (the client's `verified_at` is stored for information only) | httpserver: TestAckStored (int) | — |
| R37.2d | WHEN the same machine acknowledges the same sha256 again THE SYSTEM SHALL answer 200 and store no second row | httpserver: TestAckIdempotent (int) | — |
| R37.2e | THE SYSTEM SHALL answer acknowledgement errors as problem bodies like the other `/v1` routes | httpserver: TestAckErrorShape | — |
| R37.2f | THE SYSTEM SHALL keep at most the 100 newest rows of `served_exports` | store: TestServedExportsRetention (int) | — |
| R37.2b | IF the sha256 was not served by this server THEN THE SYSTEM SHALL answer 400 and store nothing | httpserver: TestAckUnknownHashRejected (int) | — |
| R37.2c | THE SYSTEM SHALL keep at most the 100 newest acknowledgements | store: TestAckRetention (int) | — |
| R37.3 | WHEN no acknowledgement was received within 7 days and an export token (active, expired or revoked) was created more than 7 days ago THE SYSTEM SHALL add the line "No verified backup copy in 7 days" to the morning ntfy message of the reminder job, judged by the server's receipt time | reminder: TestStaleBackupLine (int) | — |
| R37.3b | WHEN an acknowledgement is newer than 7 days THE SYSTEM SHALL add no backup line | reminder: TestNoBackupLineWhenFresh (int) | — |
| R37.3c | WHEN the stale line is the only content THE SYSTEM SHALL still send the message, and the reminder's "nothing to report" rule (bills R33.5) SHALL count the stale line as something to report | reminder: TestStaleLineAloneIsSent (int) | — |
| R37.3d | WHEN no export token was ever created, or every export token ever created is younger than 7 days, with no acknowledgement yet THE SYSTEM SHALL add no backup line | reminder: TestNoLineWithoutBackupSetup (int) | — |
| R37.3e | WHERE `LUKA_NTFY_URL` and `LUKA_NTFY_TOKEN` are not set THE SYSTEM SHALL send no backup warning (the reminder job is off) | reminder: TestStaleLineNeedsReminders | — |
| R37.3f | WHEN an active export token expires within the next 14 days (after now, up to 14 days inclusive) THE SYSTEM SHALL add to the morning message, for each such token, the line "your backup token for <label> expires on <YYYY-MM-DD>, renew it with `luka token create`" (the token id when it has no label; the date in the owner's time zone), after the items and before the stale line; the line counts as something to report | reminder: TestExpiryLineRendered, TestExpiryLineAloneIsSent, TestExpiryAndStaleLinesTogether, TestExpiryLinesSurviveCut; service: TestReminderItemsExpiringTokens; store: TestExpiringExportTokens | — |

## R38. Scheduling and notification (dotfiles repository)

| ID | Criterion | Test | Result |
|---|---|---|---|
| R38.1 | THE SYSTEM SHALL provide in the dotfiles a stow package `luka-backup` with `luka-backup.service` and `luka-backup.timer` under `.config/systemd/user/` | dotfiles: check-units.sh (systemd-analyze verify) | — |
| R38.2 | THE SYSTEM SHALL set in the timer `OnBootSec=3min`, `OnCalendar=daily`, `Persistent=true` | dotfiles: check-units.sh | — |
| R38.2b | THE SYSTEM SHALL also run the timer every hour (`OnCalendar=hourly` besides `daily`) so a failed run is retried within an hour, the skip rule of R35.6 making extra runs free, and SHALL NOT use `Restart=` on the service | dotfiles: check-units.sh | — |
| R38.3 | THE SYSTEM SHALL order the service after `network-online.target` and want it | dotfiles: check-units.sh | — |
| R38.4 | THE SYSTEM SHALL read the server URL and token path from `~/.config/luka/backup.env` and the token from a `0600` file in `~/.config/luka/`, neither stored in the repository | dotfiles: check-units.sh (no URL or token in the package) | — |
| R38.5 | WHEN the service fails THE SYSTEM SHALL run a notifier unit that calls `notify-send` | dotfiles: check-notify.sh | — |
| R38.5b | THE SYSTEM SHALL notify at most once per calendar day for failures, however many hourly retries fail | dotfiles: check-notify.sh | — |
| R38.6 | WHERE `~/.config/luka/ntfy.env` exists THE SYSTEM SHALL also post the failure to the ntfy topic with a Bearer token and never print it | dotfiles: check-notify.sh (fake server) | — |
| R38.6b | THE SYSTEM SHALL pass the ntfy token to `curl` from a file or standard input, never on the command line | dotfiles: check-notify.sh | — |
| R38.7 | WHERE `ntfy.env` does not exist THE SYSTEM SHALL skip ntfy silently | dotfiles: check-notify.sh | — |
| R38.8 | THE SYSTEM SHALL run unchanged on both machines with the same package | dotfiles: README.md documents `stow` for both | — |
| R38.9 | THE SYSTEM SHALL document the first-time setup (create the token on the server, place the files, enable the timer) in the dotfiles `SYSTEMD.md` | dotfiles: review | — |
| R38.10 | THE SYSTEM SHALL document token rotation before the 365-day expiry (create, replace the file, revoke the old id) | dotfiles: review | — |

## R39. Restore runbook and data hygiene

| ID | Criterion | Test | Result |
|---|---|---|---|
| R39.1 | THE SYSTEM SHALL ship `docs/restore-from-backup.md` covering a new server and a local instance | docs: review | — |
| R39.2 | THE SYSTEM SHALL make the runbook's commands work against a synthetic copy: extract the archive and run `luka import` into a new database | backup: TestRunbookRestoreSteps (int) | — |
| R39.3 | THE SYSTEM SHALL show, after the runbook's import, the same balances, net worth and allowance week as the source database | backup: TestRestoredFiguresMatch (int) | — |
| R39.4 | THE SYSTEM SHALL contain no real data, token or server address in the repository, tests or fixtures: backup tests build their data in code and commit no fixture file other than those listed in an allow-list | backup: TestNoRealDataInFixtures (lists `internal/backup/testdata` against the allow-list) and the gitleaks job | — |
| R39.5 | THE SYSTEM SHALL run every backup test against a fake HTTP server (`httptest`) and no test SHALL contact a real Luka or ntfy server | backup: TestFakeServerOnly | — |

## Decisions taken for the owner (reversible)

1. **Staleness ignores token state** (orchestrator decision, 2026-12-24). The 7-day warning counts from the last good acknowledgement, whatever the state of the export tokens, as long as one export token was ever created more than 7 days ago. Reason: the owner asked to be told when there is no good copy in 7 days, so going quiet when the 365-day token expires (pulls fail, the warning is the only signal) would be a defect. The owner can reverse it by asking for the "live tokens only" rule (R37.3, R37.3d) back; the code change is one query in `Store.BackupStale`. Consequence: if the owner revokes every export token on purpose, the warning keeps firing until a new copy is acknowledged; there is no way to silence it short of one good pull.
   Token labels shown in the expiry line are cut to 64 characters, control characters become spaces, and at most 5 expiry lines are added, so the 4000-byte limit holds.
2. **Expiry notice 14 days ahead** (R37.3f), same decision, so the token is renewed before the warning has to fire.

## Open questions for the owner (none blocks the work)

1. **Encryption at rest.** The copies on the PCs are plain tar files `0600` in the owner's home. Encrypting them with `age` (public key on the PCs, private key kept offline) would protect a stolen laptop; it costs a key to manage and a decrypt step in the restore.
2. **A PC that stays off for weeks.** Retention counts files, so a long absence keeps the old copies; the warning "no verified copy in 7 days" fires on the server side while any machine is off, and stops when either machine pulls again.
3. **Two machines, one copy each.** Each PC keeps its own set; nothing syncs them. If the owner wants one authoritative copy, one machine can be the only puller.
4. **Export size.** The 256 MiB cap is far above today's few megabytes; revisit if attachments or documents ever enter the export.
