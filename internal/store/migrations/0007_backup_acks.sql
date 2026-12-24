-- backup_acks: one row per machine and verified archive, bounded to the 100
-- newest by the store. created_at is the server's receipt time; verified_at is
-- the client's own claim, kept for information only.
CREATE TABLE backup_acks (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 machine TEXT NOT NULL,
 archive_sha256 TEXT NOT NULL,
 verified_at TEXT NOT NULL,
 created_at TEXT NOT NULL
) STRICT;
-- phase: create_backup_acks

-- served_exports: the archive hashes this server really served (last 100), so
-- an acknowledgement cannot name an archive it never produced.
CREATE TABLE served_exports (
 sha256 TEXT PRIMARY KEY,
 served_at TEXT NOT NULL
) STRICT;
-- phase: create_served_exports
