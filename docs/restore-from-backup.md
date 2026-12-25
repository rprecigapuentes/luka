# Restore Luka from a backup copy

This runbook rebuilds a Luka database from a copy that `luka backup pull` kept on a PC. It has
two paths: a **local instance** (look at the data on your PC) and a **new server** (replace a
lost server). Every value in angle brackets is a placeholder; fill it in yourself and never
paste a real token, host name or address into a file you commit.

## What you have

`luka backup pull` keeps its copies in one directory, `<dir>` (the `--dir` of the pull):

```
<dir>/daily/luka-YYYY-MM-DD.tar     the newest days (14 are kept by default)
<dir>/monthly/luka-YYYY-MM.tar      one per month (6 are kept by default)
<dir>/quarantine/                   archives refused for a revision regression (see step 7)
<dir>/state.json                    the last good copy (file, revision, sha256) and the last failure
```

A copy is a tar with `manifest.json` first, then `checksums.json` and one JSON file per table.
Tokens, OAuth grants and sessions are never exported, so you create them again.

## 1. Pick the newest good copy

```
luka backup status --dir <dir>
```

It prints the newest daily copy, its date and its age (exit 1 when there is none; add
`--max-age 7d` to also fail on an old one). Every copy was verified when it was downloaded, so
the newest one is normally the one to use. If you need another day, list `<dir>/daily` and
`<dir>/monthly` and pick by file name. `<dir>/quarantine` is not a source: those archives were
refused.

## 2. Verify it

Work on a copy of the file, never on the only one:

```
cp <dir>/daily/luka-YYYY-MM-DD.tar <work>/luka.tar
sha256sum <work>/luka.tar
```

For the newest copy, `state.json` holds the sha256 the server announced (`last_good.sha256`);
the two must be equal. Older copies have no recorded hash: rely on the inner checksums.

Inside the archive, `checksums.json` lists the sha256 and size of `manifest.json` and of every
table file. `luka import` checks them (step 4) and stops on any mismatch. Note that `luka
import` accepts a directory with **no** `checksums.json` and then checks nothing, so confirm
the file is there after extracting (step 3).

## 3. Extract into an empty directory

```
mkdir <work>/restore
tar -xf <work>/luka.tar -C <work>/restore
ls <work>/restore        # manifest.json, checksums.json, accounts.json, ... one file per table
```

A good archive holds only regular files with plain names. If `tar` reports a path with `/` or
`..`, a link or a device, stop: do not use that copy.

## 4. Import into a NEW database

```
luka import --db <work>/luka-restored.db <work>/restore
```

(`--db` goes before the directory; without it the path is `$LUKA_DB`, then
`~/.local/share/luka/luka.db`.)

What it does and refuses:

- When the database file does not exist, it imports into `<db>.importing` and renames it to
  `<db>` only on success, so a failure leaves nothing behind. Use a path that does not exist.
- It refuses a database that already has data (`import needs an empty database`). It does not
  merge and does not overwrite: to redo it, delete the target and run again.
- It refuses a schema version newer than this binary's and an unknown archive format. Build
  or install a `luka` at least as new as the one that made the copy.
- It refuses a table that does not match its row count, a file that does not match
  `checksums.json`, and rows that break the ledger rules (amounts, formats, references).
- It restores the revision of the copy, which matters for step 7.

Exit code 0 means the database is complete.

## 5. Local instance

Point the tools at the restored file and look at it (step 8). No server and no token are
needed:

```
luka mcp --db <work>/luka-restored.db        # read-only MCP over stdio
```

Stop here if you only wanted to read the data.

## 6. New server

On the new machine, install the `luka` binary and its service as in the deploy docs, then:

1. Copy the extracted directory (or the tar) to the server, and run step 4 there with the
   database path the service will use, for example `--db <data-dir>/luka.db`.
2. Set the variables the service reads (the values are yours; none belongs in a repository):

   | Variable | Meaning |
   |---|---|
   | `LUKA_PUBLIC_URL` | `https://<host>`: an https origin, no path, no trailing slash (required) |
   | `LUKA_OWNER_PASSWORD_HASH` | output of `luka hash-password` (required) |
   | `LUKA_SESSION_KEY` | base64 of 32 random bytes, for example `openssl rand -base64 32` (required) |
   | `LUKA_DB` | database path; same as in step 4 (default: the XDG data directory) |
   | `LUKA_ADDR` | listen address, `<addr>:<port>` |

   Optional: `LUKA_NTFY_URL` and `LUKA_NTFY_TOKEN` turn on the morning reminder.
3. Start it: `luka serve`. It refuses to start and names the variable when a required one is
   missing or malformed.
4. Create the export token again; the old one is not in the copy:

   ```
   luka token create --db <data-dir>/luka.db --scope export --days 365 --label <pc-name>
   ```

   It prints `id: ...` and `token: ...` once. Put the token in the PC's token file
   (`chmod 600`, in `<token-file>`), never in a command line or a repository. `luka token list`
   shows the ids; `luka token revoke <id>` ends one.
5. Authorize the MCP connector again (OAuth grants are not in the copy).
6. If an off-site copy of the database file is newer than your newest tar, restore from that
   instead; the tar is a daily snapshot.

## 7. After restoring an older copy: the next pull needs `--accept-regression`

The pull compares the revision of each downloaded archive with the newest copy it already
holds. A server restored from an older copy has a **lower** revision, so the next pull treats
the archive as a regression, saves it in `<dir>/quarantine/` and exits 1. That is the guard
against a broken or rolled-back server replacing good history. When you did the rollback on
purpose, run the pull **once** with the flag on each PC that keeps copies:

```
luka backup pull --url https://<host>/v1/export --token-file <token-file> --dir <dir> --accept-regression
```

The archive is then rotated in as today's copy, and later pulls go back to normal (without the
flag). Do not leave the flag in the timer or service unit.

## 8. Check the restore

There is no `balances` CLI command; the figures come from the tools, over MCP, on the restored
database (`luka mcp --db <path>` for a local instance, the connector for a server):

- `balances`: every account's balance, total debt and net worth per currency. Compare them with
  your bank apps and with the figures you saw before the failure.
- `week_allowance`: the current week's allowance, carried over, spent and left.
- `list_transactions`: the last entries; the newest should be the day of the copy at most.

Then check the structure:

```
luka backup status --dir <dir>
luka token list --db <data-dir>/luka.db      # server only: the new export token is listed
```

The row counts per table are in `manifest.json` (`tables.<name>.rows`); `luka import` already
enforced them. The revision of the restored data is `revision` in the same file. Anything
recorded after the copy's day is lost: record it again.
