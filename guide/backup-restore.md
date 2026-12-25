# Backup and restore

## Desktop app (built-in mode)

Open **Settings › 고급 (Advanced) › 데이터 (Data)**.

- **지금 백업 (Back up now)** saves a full backup to `Documents/Arkism Backups`.
- The app also makes one backup a day and keeps the last seven automatic ones. Backups you make by hand are never pruned.
- Pick a backup in the list to restore it. Restoring replaces the current data.
- **모든 데이터 지우기 (Erase all data)** removes the built-in database and settings. Backups in `Documents/Arkism Backups` stay.

The backup folder sits outside the app's data folder, so erasing data or uninstalling the app does not touch it.

## Server

For the Docker stack, see [Back up and restore](../docs/guides/docker.md#back-up-and-restore) there.

A server backup is a nightly job you schedule yourself (a systemd timer or cron). The repository ships the `arkism` subcommands it is built from, not the job script or its units. Each run:

1. pauses writers only while it pins a database snapshot and copies the file store (`arkism backup-snapshot`),
2. bundles the `pg_dump -Fc` archive and the files (`arkism backup-bundle create`),
3. encrypts the bundle with CMS into `/srv/arkism/backups/arkism-prod-pg-<time>.cms` (`arkism backup-archive encrypt --cert <recipient certificate>`).

Attached files kept in object storage (`MEMORY_BLOB_S3_*`, `MEMORY_BLOB_SHAREDKEY_*` or `MEMORY_BLOB_SERVICE_ACCOUNT_*`, see [server.md](server.md#upgrade-to-the-memory-review-features)) are not copied into this backup. When those settings are in the environment of `arkism backup-bundle create`, the bundle lists every stored object's digest and size, and the restore checks the storage still holds each one. Back the bucket up separately (versioning or a scheduled copy) and restore it to the same time as the database.

A bundle made with object storage on carries an extra `objects` list in its manifest. Only `arkism` and `memoryd` binaries that include this change can read it; an older binary refuses the bundle as an unsupported manifest, so restore it with the same or a newer version. Bundles made without object storage have no `objects` list and still restore with older binaries, and the new binaries restore every older bundle.

Add a second job of your own for `arkism backup-retention --directory /srv/arkism/backups --execute`: it removes old archives, then, with `--privacy-worker <worker container>`, tells the memory worker the oldest archive it kept so privacy deletions finished before that time can complete.

Before an upgrade, `tools/pre_upgrade_backup.sh` starts your backup unit (`arkism-backup.service`, or the name in `ARKISM_BACKUP_UNIT`) once more and exits non-zero when no new archive appeared (the backup unit exits 0 without one while another backup holds its lock), so the upgrade stops; it then keeps only the newest `ARKISM_BACKUP_KEEP` archives (10 by default) with `arkism backup-retention --keep`, so repeated upgrades cannot fill the disk. The desktop app takes a backup into `Documents/Arkism Backups` right before it installs an update and keeps the last seven automatic ones.

### Restore

A restore makes a **new** database and a new file folder; the old ones stay as they are. Keep every writer (API, worker, timers) stopped until step 6. You need the Arkism version that made the backup or a newer one, `psql` and `pg_restore` of PostgreSQL 17 or newer, and a copy of this repository: run the commands in its folder. An automated test runs them as they stand here.

If the old server still runs, save its deletion list first: `POST /v1/deletions/export` with `{"scope": ...}` returns every deletion for that scope.

Set these values first, with your own passwords. Step 2 gives the two passwords to the roles `arkism_init` (owns the data) and `arkism_app` (runs the server). If the PostgreSQL server already has these roles, use the passwords they have now, or the Arkism that uses them can no longer log in.

```bash
export ADMIN_DATABASE_URL='postgres://postgres:PASSWORD@127.0.0.1:5432/postgres?sslmode=disable'
export NEW_DATABASE=arkism_restored INIT_PASSWORD='...' APP_PASSWORD='...'
export INIT_DATABASE_URL="postgres://arkism_init:$INIT_PASSWORD@127.0.0.1:5432/$NEW_DATABASE?sslmode=disable"
export APP_DATABASE_URL="postgres://arkism_app:$APP_PASSWORD@127.0.0.1:5432/$NEW_DATABASE?sslmode=disable"
export MEMORY_WORKER_TOKEN="$(cat worker-token)"   # the worker's token of the old server
```

1. Decrypt and unpack the archive:

   ```bash
   arkism backup-archive decrypt --cert backup-recipient.pem --key backup-recipient.key --input X.cms --output bundle.zip
   arkism backup-bundle extract --input bundle.zip --output restore
   ```

   This gives `restore/database.archive` and `restore/files`.

2. Create the new database with its roles, then load the backup into it. Do not run `memoryd --init-db` before the load.

   ```bash
   psql "$ADMIN_DATABASE_URL" -v ON_ERROR_STOP=1 -v init_pw="$INIT_PASSWORD" -v app_pw="$APP_PASSWORD" \
     -c "CREATE DATABASE $NEW_DATABASE" -c "\connect $NEW_DATABASE" -f tools/roles.sql
   psql "$INIT_DATABASE_URL" -v ON_ERROR_STOP=1 \
     -c "ALTER DEFAULT PRIVILEGES IN SCHEMA arkism REVOKE ALL ON TABLES FROM arkism_app" \
     -c "ALTER DEFAULT PRIVILEGES IN SCHEMA arkism REVOKE ALL ON SEQUENCES FROM arkism_app"
   pg_restore --exit-on-error --single-transaction --no-owner -n arkism -d "$INIT_DATABASE_URL" restore/database.archive
   ```

   Only the first command needs the PostgreSQL administrator. The second one keeps the load from giving `arkism_app` more rights than it had; the backup brings the rights of every table with it. The load is one transaction: when it fails, the database is still empty and you can run it again.

3. Bring the schema up to date and bind the restored files to the restored database, still as `arkism_init`. `--init-db` keeps the restored identity and recovery pause, checks versioned history, and adopts an older unversioned dump (see [database-migrations.md](database-migrations.md)). File storage stays locked until the files are adopted.

   ```bash
   export MEMORY_DATABASE_URL="$INIT_DATABASE_URL" MEMORY_BLOB_DIRECTORY="$PWD/restore/files"
   memoryd --init-db
   memoryd --adopt-restored-blobs
   memoryd --check-indexes
   ```

   The restored database accepts the tokens of the time of the backup. When a command says the token is not accepted, it has expired (after 90 days at most) or was replaced since: [rotate it](principal-tokens.md#inspect-and-rotate) in the new database, from the token of that time to a new one.

   With object storage on, set the same `MEMORY_BLOB_S3_*`, `MEMORY_BLOB_SHAREDKEY_*` or `MEMORY_BLOB_SERVICE_ACCOUNT_*`
   settings here. Adoption then refuses unless the storage holds every object the
   bundle lists at its recorded size, uploads the files the bundle carried, and
   removes their local copies.

   **Without a bundle** (a plain `pg_dump` loaded into a new database, and the old
   server's file directory copied as it is): the new database has a different
   identity, so the copied directory is still bound to the old one and the API
   refuses to start. Point `MEMORY_BLOB_DIRECTORY` at the copy and run this in
   place of the adoption command above, with the dump file the database was
   loaded from:

   ```bash
   memoryd --adopt-restored-blobs --restored-dump old.dump
   ```

   This writes the restore manifest (`.restore-pending`) from the directory's
   own `.database` marker, its files and the dump's SHA-256, then adopts it as
   above. It refuses a directory whose marker the restored database did not
   record as its own active binding (a file directory of another database), a
   directory already bound to this database, and any entry other than file
   digests. Adoption still checks every file's digest and size and every
   reference in the database before the directory opens. With object storage
   on, the manifest lists the objects the storage holds now. Remove leftover
   `.upload-*` files from the copy first; they are unfinished uploads.

4. Replay deletions made after the backup was taken. Start `memoryd --recovery`. It listens on loopback only, serves just the deletion and expiry endpoints, and needs the same `MEMORY_SESSION_ARCHIVE_KEY` as before. Encrypted spaces also need the same `MEMORY_KEK` (or, when it was unset, the same archive key): the dump holds only their ciphertext and wrapped data keys. For each target in the saved list, send `POST /v1/privacy/deletions` with a stable idempotency key such as `restore-<target id>`, so a repeated replay does not create a second request. Then call `POST /v1/session-archives/expire` for each scope. To see which deletions the restored database knows, write them to a file, as `arkism_init` too:

   ```bash
   memoryd --inspect-restored-recovery > restored-deletions.json
   ```

5. The normal API refuses to start until the restore is reviewed. After the replay, remove the review marker with the `arkism_init` connection:

   ```bash
   memoryd --release-restore-review
   ```

   It says whether the server can start now. It leaves the server closed in one case: the database holds native dynamics records, which exist only where the server ran with the experimental `--dynamics-runtime-config`. There is no command yet that reconciles those with the old database.

6. Start the API and the worker as usual: `MEMORY_DATABASE_URL` is now `$APP_DATABASE_URL`, `MEMORY_BLOB_DIRECTORY` is the restored folder, and `MEMORY_SESSION_ARCHIVE_KEY` and `MEMORY_KEK` are the ones of the old server. The folder may move to another place first; it must belong to the user that runs `memoryd` and be closed to everyone else (`chmod 700`).

While any of these steps is unfinished, `memoryd` stops with a message that
names the next command: `--adopt-restored-blobs --restored-dump` for a file
directory bound to another database, `--adopt-restored-blobs` for a written but
unadopted manifest, `--recovery-write-gate resume` for paused writes, and
`--release-restore-review` for a pending review.
