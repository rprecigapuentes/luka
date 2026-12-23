---
feature: backup
spec_status: draft
harness: null
---

# Personal backup: tasks

Each task is one PR: tests first (red), implementation, green, auditor in code mode, CI green, squash merge by `scripts/merge-pr.sh`. **Common DoD:** `gofmt -l .` empty, `go vet ./...` clean, `go test -race ./...` green, existing tests unchanged, no real data, results recorded. Order: this phase after the bills spec is merged and before bills BL-T2.

| Task | Work | Criteria | Specific DoD | Result |
|---|---|---|---|---|
| BK-T1 | This spec; auditor spec mode PASS | process | Verdict in the overnight report | in progress |
| BK-T2 | Export manifest checksums, import verification, one-snapshot export | R34.2, R34.3, R34.3b, R34.3c, R34.5 | Existing export tests unchanged | — |
| BK-T3 | `export` scope: migration, `luka token create/revoke`, bearer middleware, `GET /v1/export`, headers, rate limit | R34.1, R34.4, R34.6–R34.12 (including R34.7b) | Concurrency test with `-race` | — |
| BK-T4 | `internal/backup` and `luka backup pull`: download, hash and manifest checks, round trip, atomic rename, lock | R35.1–R35.9 | Fake server; killed-process test | — |
| BK-T5 | Retention, `luka backup status`, `state.json` | R36.1–R36.7 | Clock injection | — |
| BK-T6 | Acknowledgement endpoint, `backup_acks`, `served_exports`, client ack | R37.1–R37.2c | Forged-hash test | — |
| BK-T7 | Dotfiles card (repository `40-dotfiles`, branch and PR): stow package, units, notifier, checks, README and `SYSTEMD.md` | R38.1–R38.9 | `systemd-analyze` clean; notifier test against a fake server | — |
| BK-T8 | Restore runbook and its test; final gate: every criterion run and recorded, final auditor in code mode | R39.1–R39.5, all | Result column complete | — |
| BK-T9 | Stale-copy line in the reminder message (needs bills BL-T8) | R37.3–R37.3d | Fake ntfy server | blocked until BL-T8 |
