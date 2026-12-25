---
feature: backup
spec_status: approved
harness: null
---

# Personal backup: tasks

Each task is one PR: tests first (red), implementation, green, auditor in code mode, CI green, squash merge by `scripts/merge-pr.sh`. **Common DoD:** `gofmt -l .` empty, `go vet ./...` clean, `go test -race ./...` green, existing tests unchanged, no real data, results recorded. Order: this phase after the bills spec is merged and before bills BL-T2.

| Task | Work | Criteria | Specific DoD | Result |
|---|---|---|---|---|
| BK-T1 | This spec; auditor spec mode PASS | process | Verdict in the overnight report | done (round 4 PASS, claude-sonnet-5-5) |
| BK-T2 | Archive writer, `checksums.json`, import verification, one-snapshot export | R34.2, R34.2b, R34.3–R34.3d, R34.5 | Existing export tests unchanged; old-importer test | done (code audit PASS, claude-sonnet-5-5; note for BK-T4: the pull must require checksums.json itself, and a tar truncated exactly at an entry boundary reads as EOF) |
| BK-T3 | `api_tokens` rebuild migration, `luka token create/list/revoke`, bearer middleware, `GET /v1/export`, headers, rate limits | R34.1, R34.4, R34.6–R34.11 (including R34.6b, R34.7–R34.7g, R34.10b, R34.11b) | Failure injection per phase; concurrency test with `-race`; amend data-api `api_tokens` schema and R18 for the `export` scope and note the reuse in data-api D-T11 | done (code audit PASS, claude-sonnet-5-5; migration 0006 is the api_tokens rebuild only, backup_acks and served_exports move to BK-T6's migration 0007; open minors: no write timeout and no cap on concurrent exports, HEAD builds the whole archive and POST gets 403/404 instead of 405, stale-file cleanup in a shared temp dir, log duration is build time) |
| BK-T4 | `internal/backup` and `luka backup pull`: download, hash and manifest checks, round trip, atomic rename, flock, version and regression guards | R35.1–R35.12 (including R35.12, R35.1f, R35.1g, R35.3c, R35.3d, R35.5c) | Fake server; killed-process test | done together with BK-T5 (code audit PASS, claude-sonnet-5-5; open minors: with a clock behind the newest copy retention can delete the copy just placed; a failed directory sync still lets retention delete old copies; cleanStale removes any `tmp-*` name; `maxFormat` duplicates the importer's accepted formats; a corrupt state.json drops `last_good` on the next failure write; dead `ErrNotImplemented`; the round trip shares import and export code, so a symmetric bug would not show) |
| BK-T5 | Retention, `luka backup status`, `state.json` | R36.1–R36.7 (including R36.6b) | Clock injection | done with BK-T4 |
| BK-T6 | Acknowledgement endpoint, `backup_acks`, `served_exports`, client ack | R37.0–R37.2f (including R37.1c) | Forged-hash test; receipt time | done (code audit PASS, claude-sonnet-5-5; deviation: an ack failure is recorded in `last_ack` and the result warnings, not in `last_failure`; open minors: served_at RFC3339Nano ordering, a 400 ack is retried on every hourly skip run until midnight) |
| BK-T7 | Dotfiles card (repository `40-dotfiles`, branch and PR): stow package, units, notifier, checks, README and `SYSTEMD.md` | R38.1–R38.10 (including R38.5b) | `systemd-analyze` clean; notifier test against a fake server | Done: dotfiles PR #1 merged (CI: shellcheck, both checks, gitleaks over history); two audit rounds PASS; open minors: checks do not test curl-config escaping or the both-channels-fail case, D-Bus for notify-send unverified |
| BK-T8 | Stale-copy line in the reminder message (needs bills BL-T8) | R37.3–R37.3e | Fake ntfy server; amends bills R33.5 (nothing to report excludes the stale line); closes with BL-T8, outside BK-T9's gate | Done: `Store.BackupStale` (strict 7-day limits, receipt time, live export tokens only: not revoked, not expired), `ReminderData.StaleBackup`, `StaleBackupLine` placed last and kept within the 4000-byte cut. Bills R33.5 amended |
| BK-T9 | Restore runbook and its test; final gate: every criterion except BK-T8's (R37.3–R37.3e) run and recorded, final auditor in code mode | R39.1–R39.5, all except R37.3–R37.3e | Result column complete | Done 2026-12-24 (PR #38): runbook and tests merged; final audit PASS for BK-T8b and BK-T9 (report `audit-bk-t8b-t9-sonnet.md`); R38.* run in the dotfiles repository, the rest in Luka CI |

## State at 2026-12-23 evening (quota stop at 89 % of the 5-hour window)

- BK-T1 done: spec approved by the Claude spec-mode auditor (claude-sonnet-5-5), round 4 PASS (rounds 1-3 FAIL, addressed). Merged in PR 22. No code written yet.
- Next card: BK-T2 (archive writer and `checksums.json`), tests first; implementers are Sonnet subagents, one per file set. BK-T7 is a separate commit and PR in `~/github/rprec/40-dotfiles`.
- Remember when starting BK-T3: generalize the store's migration procedure from version 4 to the new version; renumber the bills (0005) and debts (0006) migrations text by one at the start of their tasks if backup lands first.

## State at 2026-12-24 (quota stop at 83 % of the 5-hour window)

- BK-T1 to BK-T6 done and merged (PRs 22, 32, 33, 34, 35): spec, archive and checksums, export token with migration 0006 and `GET /v1/export`, `luka backup pull` and `status`, acknowledgement with migration 0007.
- Next: BK-T7 (dotfiles card: stow package `luka-backup` with units, notifier and checks, in `~/github/rprec/40-dotfiles` on a branch with a PR; confirm the remote name first), BK-T8 (stale-copy line in the reminder message; bills BL-T8 is merged so it is unblocked; amends bills R33.5), BK-T9 (runbook `docs/restore-from-backup.md` and the final gate).
- After backup: debts DB-T3 onward (renumber the debts migration to 0008, version 8, export format 4: bills took 0005, the export token 0006, the acknowledgement 0007; add the `DueSource` in DB-T6), then the investments spec.
- Implementers and auditors are Claude subagents (claude-sonnet-5-5), tests first; CI runs golangci-lint (not installed locally: avoid staticcheck QF1001, QF1008 and ST1013 in tests) and gitleaks (never write credential-looking literals).
- BK-T8b (2026-12-24, orchestrator decision): `Store.BackupStale` ignores token state (any export token older than 7 days counts); `Store.ExpiringExportTokens` and the 14-day notice line (R37.3f). Open minors from the BK-T8 audit: a `BackupStale` error fails the whole reminder instead of going to Warnings; no test for an ack from the future or `expires_at == now` with offsets; no multibyte test with the lines.
- BK-T9 audit minors (2026-12-24): `TestFakeServerOnly` and `TestNoRealDataInFixtures` are tripwires, not enforcement (they do not scan `cmd/luka` tests, miss URL concatenation, `net.Dialer`, userinfo URLs and bare IPv6; gitleaks and review carry the rest). R38.* are checked in the dotfiles repository (CI there runs the two check scripts).

## State at 2026-12-24 (evening)

- Backup phase complete: BK-T1 to BK-T9 and BK-T8b merged (Luka PRs 22, 32–39; dotfiles PR 1). Open minors are in the Result cells above and in the notes at the end of the table.
- Next: debts DB-T3 onward (renumber its migration to 0008, schema version 8, export format 4), then the investments spec.
