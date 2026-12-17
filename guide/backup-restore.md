# Backup and restore

## Desktop app (built-in mode)

Open **Settings › 고급 (Advanced) › 데이터 (Data)**.

- **지금 백업 (Back up now)** saves a full backup to `Documents/Arkism Backups`.
- The app also makes one backup a day and keeps the last seven automatic ones. Backups you make by hand are never pruned.
- Pick a backup in the list to restore it. Restoring replaces the current data.
- **모든 데이터 지우기 (Erase all data)** removes the built-in database and settings. Backups in `Documents/Arkism Backups` stay.

The backup folder sits outside the app's data folder, so erasing data or uninstalling the app does not touch it.

## Server

A server backup is a nightly job you schedule yourself (a systemd timer or cron). The repository ships the `arkism` subcommands it is built from, not the job script. It needs the recipient certificate in `ARKISM_BACKUP_CERT`. Each run:

1. pauses writers only while it pins a database snapshot and copies the file store (`arkism backup-snapshot`),
2. bundles the `pg_dump -Fc` archive and the files (`arkism backup-bundle create`),
3. encrypts the bundle with CMS into `/srv/arkism/backups/arkism-prod-pg-<time>.cms` (`arkism backup-archive encrypt`).

Attached files kept in object storage (`MEMORY_BLOB_S3_*`, `MEMORY_BLOB_SHAREDKEY_*` or `MEMORY_BLOB_SERVICE_ACCOUNT_*`, see [server.md](server.md#upgrade-to-the-memory-review-features)) are not copied into this backup. When those settings are in the environment of `arkism backup-bundle create`, the bundle lists every stored object's digest and size, and the restore checks the storage still holds each one. Back the bucket up separately (versioning or a scheduled copy) and restore it to the same time as the database.

A bundle made with object storage on carries an extra `objects` list in its manifest. Only `arkism` and `memoryd` binaries that include this change can read it; an older binary refuses the bundle as an unsupported manifest, so restore it with the same or a newer version. Bundles made without object storage have no `objects` list and still restore with older binaries, and the new binaries restore every older bundle.

`arkism-backup-retention.timer` removes old archives, then, with `--privacy-worker <worker container>`, tells the memory worker the oldest archive it kept so privacy deletions finished before that time can complete.

Before an upgrade, `tools/pre_upgrade_backup.sh` runs that backup once more and exits non-zero when no new archive appeared (the backup unit exits 0 without one while another backup holds its lock), so the upgrade stops; it then keeps only the newest `ARKISM_BACKUP_KEEP` archives (10 by default) with `arkism backup-retention --keep`, so repeated upgrades cannot fill the disk. The desktop app takes a backup into `Documents/Arkism Backups` right before it installs an update and keeps the last seven automatic ones.

### Restore

If the old server still runs, save its deletion list first: `POST /v1/deletions/export` with `{"scope": ...}` returns every deletion for that scope.

Keep every writer (API, worker, timers) stopped, and restore into a **new, empty** database. Prepare it with the same roles, `extensions` schema and `vector` extension as in [server.md](server.md#install-by-hand) step 1, but do not run `--init-db`.

1. Decrypt and unpack the archive:

   ```bash
   arkism backup-archive decrypt --cert backup-recipient.pem --key backup-recipient.key --input X.cms --output bundle.zip
   arkism backup-bundle extract --input bundle.zip --output restore
   ```

   This gives `restore/database.archive` and `restore/files`.

2. Load the database:

   ```bash
   pg_restore --exit-on-error -d "$NEW_DATABASE_URL" < restore/database.archive
   ```

3. After the dump has loaded, use the matching or newer binary and the migration
   owner connection to run `memoryd --init-db`. This preserves the restored
   identity and recovery pause, checks versioned history, and adopts an older
   unversioned dump. See [database-migrations.md](database-migrations.md). Then bind
   the restored files to the restored database. File storage stays locked until this runs.

   ```bash
   export MEMORY_DATABASE_URL="$NEW_DATABASE_URL" MEMORY_BLOB_DIRECTORY="$PWD/restore/files" MEMORY_WORKER_TOKEN=...
   memoryd --adopt-restored-blobs
   memoryd --check-indexes
   ```

   With object storage on, set the same `MEMORY_BLOB_S3_*`, `MEMORY_BLOB_SHAREDKEY_*` or `MEMORY_BLOB_SERVICE_ACCOUNT_*`
   settings here. Adoption then refuses unless the storage holds every object the
   bundle lists at its recorded size, uploads the files the bundle carried, and
   removes their local copies.

4. Replay deletions made after the backup was taken. Start `memoryd --recovery`. It listens on loopback only, serves just the deletion and expiry endpoints, and needs the same `MEMORY_SESSION_ARCHIVE_KEY` as before. Encrypted spaces also need the same `MEMORY_KEK` (or, when it was unset, the same archive key): the dump holds only their ciphertext and wrapped data keys. For each target in the saved list, send `POST /v1/privacy/deletions` with a stable idempotency key such as `restore-<target id>`, so a repeated replay does not create a second request. Then call `POST /v1/session-archives/expire` for each scope. `memoryd --inspect-restored-recovery` shows what is still pending.
5. The normal API refuses to start until the restore is reviewed. There is no command for this step yet. After the replay, remove the review marker with the `arkism_init` connection, then start the API and worker as usual:

   ```sql
   DELETE FROM arkism.memory_storage_metadata WHERE key = 'restore_review_pending';
   ```
