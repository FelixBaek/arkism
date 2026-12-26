# Backup and restore

## Desktop app (built-in mode)

Open **Settings › 더 보기 (More) › 데이터와 개인정보 (Data and privacy)**.

- **지금 백업 (Back up now)** saves a full backup to `Documents/Arkism Backups`.
- The app also makes one backup a day and keeps the last seven automatic ones. Backups you make by hand are never pruned.
- Pick a backup in the list to restore it. Restoring replaces the current data.
- **모든 데이터 지우기 (Erase all data)** removes the built-in database and settings. Backups in `Documents/Arkism Backups` stay.

The backup folder sits outside the app's data folder, so erasing data or uninstalling the app does not touch it.

## Server

For a copy of a whole Docker stack, see [Back up and restore](../docs/guides/docker.md#back-up-and-restore) there.

A server backup has three parts, and a restore needs all of them:

- the **database**,
- the **folder with the attached files** (`MEMORY_BLOB_DIRECTORY`),
- the **keys and tokens**: `MEMORY_SESSION_ARCHIVE_KEY`, `MEMORY_KEK`, `MEMORY_WEBHOOK_KEY` and `MEMORY_CONNECTOR_KEY` if you set them, and the tokens of the owner and the worker. Without the archive key nobody can open the saved session originals or the encrypted spaces again.

The commands below put the first two into one encrypted archive. Save the keys and tokens yourself, once and again after every change, and not next to the archives. An archive opens only with the private key you make here. Keep that key away from the server too; the server needs just the certificate, which can only encrypt:

```bash
openssl req -x509 -newkey rsa:3072 -nodes -subj /CN=arkism-backup -days 3650 \
  -keyout backup-recipient.key -out backup-recipient.pem
```

The repository ships the commands, not the job: save them as a script and run it every night with a systemd timer or cron. Keep the names of the archives (`arkism-prod-pg-<UTC time>.cms`): `arkism backup-retention` looks for them and reads from the name when the backup began. So take that time first, as both scripts do. With a later one, a text erased in between passes for gone although the archive still holds it.

### Back up a server in Docker

This is for the stack of [Headless server with Docker](../docs/guides/docker.md). Run it as root on the host. Once, in the folder with the two files you just made:

```bash
install -d /srv/arkism/bin
install -d -m 700 /srv/arkism/backups
install -m 644 backup-recipient.pem /srv/arkism/
docker cp arkism-api-1:/usr/local/bin/arkism /srv/arkism/bin/arkism
(umask 077; docker cp arkism-api-1:/var/lib/arkism/secrets - > secrets.tar)   # the keys and tokens
```

Move `secrets.tar` and `backup-recipient.key` away from the server, and copies of `deploy/docker/.env` and `deploy/docker/server.env` (it may hold your `MEMORY_KEK`). Every backup:

```bash
set -eu
umask 077
cd /srv/arkism
archive="backups/arkism-prod-pg-$(date -u +%Y%m%dT%H%M%SZ).cms"
work=$(mktemp -d "${TMPDIR:-/var/tmp}/arkism-backup.XXXXXX")
trap 'rm -rf "$work"' EXIT
bin/arkism backup-snapshot --container arkism-db-1 --db-user postgres \
  --writer arkism-api-1 --writer arkism-worker-1 --owner 0 \
  --blob-root "$(docker volume inspect -f '{{.Mountpoint}}' arkism_blobs)" \
  --output "$work/database.pgdump" --snapshot-root "$work/files"
bin/arkism backup-archive encrypt --cert backup-recipient.pem --output "$archive" -- \
  bin/arkism backup-bundle create --writers-stopped --database-archive "$work/database.pgdump" --blob-root "$work/files"
```

`arkism backup-archive encrypt` runs the command after `--` and encrypts what that command prints. It does not read standard input, so you cannot pipe a file into it. When the command fails, there is no archive.

`arkism backup-snapshot` stops the API and the worker, pins the database at that moment, copies the files, and starts both again after a few seconds. The dump then runs from the pinned moment while the server works. Add `--ready-url http://127.0.0.1:PORT/readyz` if the API does not answer on port 8091. `arkism backup-snapshot -h` lists the flags for other container names or another database user.

Then, at the end of the same script, delete the archives older than seven days (see [Old archives and finished deletions](#old-archives-and-finished-deletions)):

```bash
bin/arkism backup-retention --directory backups --execute --privacy-worker arkism-worker-1
```

### Back up a server without containers

Run it as the user that runs `memoryd`, in the folder with `backup-recipient.pem`, with `arkism` in `PATH`. `ADMIN_DATABASE_URL` is the server's database on the connection of the PostgreSQL administrator: a dump as `arkism_init` or `arkism_app` fails, because row security would keep rows from it. Leave the password out of it, because every user of the computer can see the command line of `pg_dump`: put the line `127.0.0.1:5432:*:postgres:PASSWORD` into `~/.pgpass` of the user that runs this (`chmod 600`). The API and the worker are stopped while it runs; put the names of your two services in.

```bash
set -eu
umask 077
archive="backups/arkism-prod-pg-$(date -u +%Y%m%dT%H%M%SZ).cms"
work=$(mktemp -d "${TMPDIR:-/var/tmp}/arkism-backup.XXXXXX")
trap 'sudo systemctl start arkism-api arkism-worker; rm -rf "$work"' EXIT   # also when a step fails
sudo systemctl stop arkism-worker arkism-api
pg_dump -Fc -f "$work/database.pgdump" "$ADMIN_DATABASE_URL"
mkdir -p backups
arkism backup-archive encrypt --cert backup-recipient.pem --output "$archive" -- \
  arkism backup-bundle create --writers-stopped --database-archive "$work/database.pgdump" --blob-root "$MEMORY_BLOB_DIRECTORY"
```

Then, in the same folder, delete the archives older than seven days. `MEMORY_DATABASE_URL` and `MEMORY_WORKER_TOKEN` are the ones of the worker:

```bash
arkism backup-retention --directory backups --execute > retention.json
oldest=$(sed -n 's/.*"oldest_retained": "\([^"]*\)".*/\1/p' retention.json)
if [ -n "$oldest" ]; then memoryd --privacy-backup-expiry "$oldest"; fi
```

### Old archives and finished deletions

`arkism backup-retention` deletes the archives of that folder that are older than seven days; `--keep N` also deletes the oldest ones beyond N, and without `--execute` it only lists what would go. Run it after the backup, so that a backup that fails deletes nothing.

It also completes deletions. What you erase is gone from the server at once, but an older archive still holds it. So the deletion of a source or a work record stays at `waiting_for_retention_or_backup` until the worker hears that the oldest archive left is newer than the deletion. The commands above tell it that time. Two things keep deletions waiting:

- **Other files in the folder.** One of them may be an older copy, so the command names no time while they are there. Keep only the archives in it.
- **No backups at all.** Nobody tells the worker anything then. If you keep no copy of the server, not even of its disk or volumes, set `MEMORY_PRIVACY_NO_BACKUPS=true` for the worker (in Docker: in `deploy/docker/server.env`), and it completes the waiting deletions within an hour.

Copies you make another way are not known to the command: disk snapshots, a copy of the Docker volumes, and the old database, files or volumes after a restore. Delete them after seven days too, or an erased text lives on in them.

### Object storage and upgrades

Attached files kept in object storage (`MEMORY_BLOB_S3_*`, `MEMORY_BLOB_SHAREDKEY_*` or `MEMORY_BLOB_SERVICE_ACCOUNT_*`, see [server.md](server.md#upgrade-to-the-memory-review-features)) are not copied into this backup. When those settings are in the environment of `arkism backup-bundle create`, the bundle lists every stored object's digest and size, and the restore checks the storage still holds each one. Back the bucket up separately (versioning or a scheduled copy), and restore it to the same time as the database, into a bucket of its own (step 3 of [Restore](#restore)).

A bundle made with object storage on carries an extra `objects` list in its manifest. Only `arkism` and `memoryd` binaries that include this change can read it; an older binary refuses the bundle as an unsupported manifest, so restore it with the same or a newer version. Bundles made without object storage have no `objects` list and still restore with older binaries, and the new binaries restore every older bundle.

Before an upgrade, run your backup script once more and see that a new archive appeared. If the script is a systemd service and works in `/srv/arkism`, `tools/pre_upgrade_backup.sh` does both: as root it starts `arkism-backup.service` (`ARKISM_BACKUP_UNIT` names another service) and exits non-zero when no new archive appeared (the unit exits 0 without one while another backup holds its lock), so the upgrade stops. It then deletes the archives older than seven days and keeps at most `ARKISM_BACKUP_KEEP` of the others (10 by default), so repeated upgrades cannot fill the disk. The desktop app takes a backup into `Documents/Arkism Backups` right before it installs an update and keeps the last seven automatic ones.

### Restore

A restore makes a **new** database and a new file folder; the old ones stay as they are. Keep every writer (API, worker, timers) stopped until step 6. You need the Arkism version that made the backup or a newer one, `psql` and `pg_restore` of PostgreSQL 17 or newer, and a copy of this repository: run the commands in its folder. An automated test runs them as they stand here. For the Docker stack there is a way of its own: [Restore into Docker](#restore-into-docker).

A backup brings back everything that was deleted after it was taken. If the old database still exists, keep it at least until step 4, which reads from it what to delete again.

Set these values first, with your own passwords. `NEW_DATABASE` must be a name that the old server did not use for its database. Step 2 gives the two passwords to the roles `arkism_init` (owns the data) and `arkism_app` (runs the server). If the PostgreSQL server already has these roles, use the passwords they have now, or the Arkism that uses them can no longer log in. `ADMIN_DATABASE_URL` and `INIT_DATABASE_URL` hold no password, because every user of the computer can see the command lines of `psql` and `pg_restore`: they take it from `PGPASSWORD`, and so does `memoryd`.

```bash
export ADMIN_DATABASE_URL='postgres://postgres@127.0.0.1:5432/postgres?sslmode=disable' ADMIN_PASSWORD='...'
export NEW_DATABASE=arkism_restored INIT_PASSWORD='...' APP_PASSWORD='...'
export INIT_DATABASE_URL="postgres://arkism_init@127.0.0.1:5432/$NEW_DATABASE?sslmode=disable" PGPASSWORD="$INIT_PASSWORD"
export APP_DATABASE_URL="postgres://arkism_app:$APP_PASSWORD@127.0.0.1:5432/$NEW_DATABASE?sslmode=disable"
export OLD_DATABASE_URL='postgres://arkism_init:PASSWORD@127.0.0.1:5432/arkism?sslmode=disable'   # the old database, for step 4
export MEMORY_WORKER_TOKEN="$(cat worker-token)"           # the worker's token of the old server
export MEMORY_SESSION_ARCHIVE_KEY="$(cat archive-key)"     # its archive key; set its other keys too, if it had any
```

1. Decrypt and unpack the archive:

   ```bash
   arkism backup-archive decrypt --cert backup-recipient.pem --key backup-recipient.key --input X.cms --output bundle.zip
   arkism backup-bundle extract --input bundle.zip --output restore
   ```

   This gives `restore/database.archive` and `restore/files`.

2. Create the new database with its roles, then load the backup into it. Do not run `memoryd --init-db` before the load.

   ```bash
   PGPASSWORD="$ADMIN_PASSWORD" psql "$ADMIN_DATABASE_URL" -v ON_ERROR_STOP=1 \
     -c '\getenv init_pw INIT_PASSWORD' -c '\getenv app_pw APP_PASSWORD' \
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

   With object storage on, give the restored server a bucket of its own: copy
   the objects of the old one, as they were at the time of the backup, into a new
   bucket, and set `MEMORY_BLOB_S3_*`, `MEMORY_BLOB_SHAREDKEY_*` or
   `MEMORY_BLOB_SERVICE_ACCOUNT_*` for that one here. **Never let two servers use
   one bucket.** Each deletes the objects that its own database no longer needs,
   and `memoryd --collect-blobs` all that it does not know, also those the other
   server needs. A new prefix in the same bucket is enough only when the old
   server has a prefix too and neither one begins with the other. You may go on
   with the old bucket only when the old server never runs again. Adoption then
   refuses unless the storage holds every object the bundle lists at its recorded
   size, uploads the files the bundle carried, and removes their local copies.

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

4. Delete again what was deleted after the backup was taken. Stop the old API and worker for good first: what is deleted there after the list was written is missing from it. The first command asks the old database for the list, as `arkism_init` on that database; on another computer, run it there and copy `deleted.json`. The other three delete those records from the restored database, with the owner's token from the time of the backup. If you renamed a space after the backup, repeat that before them, because the restored database still knows the space by its old name: `memoryd --space-rename execute --from WORKSPACE/OLD_NAME --to WORKSPACE/NEW_NAME`.

   ```bash
   MEMORY_DATABASE_URL="$OLD_DATABASE_URL" memoryd --export-recovery-snapshot > deleted.json
   MEMORY_DATABASE_URL="$APP_DATABASE_URL" memoryd --recovery --listen 127.0.0.1:8092 &
   arkism replay-deletions --input deleted.json --url http://127.0.0.1:8092 --token-file owner-token --execute
   kill $!
   ```

   `memoryd --recovery` listens on this computer only and serves just the deletion and expiry endpoints. It needs the keys of the old server: without them it cannot open an encrypted space. `arkism replay-deletions` waits for it, refuses the list of another database, skips what the backup does not hold, and also removes session originals whose time has run out. It may run again; without `--execute` it only counts. When it ends with an error it says what is left for you to do. A deletion on legal hold is such a case: only you can set or release a hold, and only when the API runs (`POST /v1/privacy/deletions/{id}/hold` and `.../hold/release`), so start the API before the worker then.

   The list names the memories, candidates, sources and work records of every space that were deleted for good, by id only. **Everything else deleted since the backup is back as well**: memories that you only moved to 지운 기억 (Removed memories), spaces you deleted or emptied, sessions, documents, skills and wiki pages, and also tokens, API keys and members you removed. Delete or revoke those again after step 6. That is also all you can do when the old database is gone; then skip this step.

   Without `arkism`: the old API returns the list of one scope, up to 1,000 deletions, on `POST /v1/deletions/export` with `{"scope": ..., "version": 2}`. (`arkism replay-deletions` takes such a list too, with `--no-identity-check`: it does not say which database it comes from, so make sure yourself.) The recovery API takes `DELETE /v1/memories/{id}` and `DELETE /v1/memory_candidates/{id}` with the revision that `GET` on the same path shows (a memory it does not know may still be a candidate there, with the same id: delete that one), `POST /v1/privacy/deletions` for a source (`source_event`) or a work record (`work_checkpoint`), and `POST /v1/session-archives/expire` for each scope.

   To see which deletions the restored database knows, write them to a file, as `arkism_init` again:

   ```bash
   memoryd --inspect-restored-recovery > restored-deletions.json
   ```

5. The normal API refuses to start until the restore is reviewed. After the replay, remove the review marker with the `arkism_init` connection:

   ```bash
   memoryd --release-restore-review
   ```

   It says whether the server can start now. It leaves the server closed in one case: the database holds native dynamics records, which exist only where the server ran with the experimental `--dynamics-runtime-config`. There is no command yet that reconciles those with the old database.

6. Start the API and the worker as usual: `MEMORY_DATABASE_URL` is now `$APP_DATABASE_URL`, `MEMORY_BLOB_DIRECTORY` is the restored folder, and `MEMORY_SESSION_ARCHIVE_KEY` and the other keys you had set are the ones of the old server. The folder may move to another place first; it must belong to the user that runs `memoryd` and be closed to everyone else (`chmod 700`).

While any of these steps is unfinished, `memoryd` stops with a message that
names the next command: `--adopt-restored-blobs --restored-dump` for a file
directory bound to another database, `--adopt-restored-blobs` for a written but
unadopted manifest, `--recovery-write-gate resume` for paused writes, and
`--release-restore-review` for a pending review.

### Restore into Docker

This puts an archive of [Back up a server in Docker](#back-up-a-server-in-docker) into a new stack. You need this repository in the version that made the backup or a newer one, with a `deploy/docker/.env` and the `deploy/docker/server.env` of the old server, if it had one (it may hold the `MEMORY_KEK`), and `openssl`. Work in a folder outside the repository that holds the archive (`X.cms`), `secrets.tar` and the two key files. In every block, a command that fails stops the ones after it: go on only when a block has ended without an error. First name the compose file of your copy of the repository. If the server is open to the internet, also run `export COMPOSE_PROFILES=public` (or `tunnel`), and at the very end `docker compose up -d`, which starts that service too. The `Docker server` check runs these commands as they stand here.

```bash
umask 077
export COMPOSE_FILE="$HOME/arkism/deploy/docker/compose.yaml"
docker compose build
```

1. Only where the old stack still exists: stop it, save the list of what was deleted since the backup, and give the new one a name of its own. The old data stays as it is. If the old stack is on another computer, run the block above and all commands but the last one there, and copy `deleted.json`. If the old database no longer starts, there is no list: run only the last two commands.

   ```bash
   docker compose stop &&
   docker compose up -d --wait --wait-timeout 1200 db embed &&
   docker compose run --rm -T --no-deps api memoryd --export-recovery-snapshot > deleted.json &&
   docker compose stop &&
   printf '\nCOMPOSE_PROJECT_NAME=arkism-restored\n' >> "$(dirname "$COMPOSE_FILE")/.env"
   ```

2. Unpack the archive, and put the keys and tokens into the new stack:

   ```bash
   docker run --rm --entrypoint cat arkism-server /usr/local/bin/arkism > arkism && chmod +x arkism &&
   ./arkism backup-archive decrypt --cert backup-recipient.pem --key backup-recipient.key --input X.cms --output bundle.zip &&
   ./arkism backup-bundle extract --input bundle.zip --output restore &&
   docker compose up -d --wait --wait-timeout 1200 db embed &&
   docker compose run --rm -T --no-deps --entrypoint tar api -C /var/lib/arkism -xkf - < secrets.tar
   ```

3. Load the database and the files, as steps 2 and 3 of [Restore](#restore) do:

   ```bash
   docker compose run --rm --no-deps setup roles &&
   docker compose exec -T db psql -q -v ON_ERROR_STOP=1 -U arkism_init -d arkism \
     -c "ALTER DEFAULT PRIVILEGES IN SCHEMA arkism REVOKE ALL ON TABLES FROM arkism_app" \
     -c "ALTER DEFAULT PRIVILEGES IN SCHEMA arkism REVOKE ALL ON SEQUENCES FROM arkism_app" &&
   docker compose exec -T db pg_restore --exit-on-error --single-transaction --no-owner -n arkism -U arkism_init -d arkism < restore/database.archive &&
   docker compose run --rm --no-deps setup &&
   tar -C restore/files -cf - . | docker compose run --rm -T --no-deps --entrypoint tar api -C /var/lib/arkism/blobs -xkf - &&
   docker compose run --rm --no-deps api memoryd --adopt-restored-blobs &&
   docker compose run --rm --no-deps api memoryd --check-indexes
   ```

4. Delete again what was deleted after the backup. Skip this without `deleted.json`. Step 4 of [Restore](#restore) says what the list does not hold, and what an error means. If you renamed a space after the backup, repeat that first: `docker compose run --rm --no-deps api memoryd --space-rename execute --from WORKSPACE/OLD_NAME --to WORKSPACE/NEW_NAME`.

   ```bash
   docker compose run --rm -T --no-deps --entrypoint sh api -c '
     arkism-entrypoint memoryd --recovery --listen 127.0.0.1:8092 &
     arkism replay-deletions --input /dev/stdin --url http://127.0.0.1:8092 --token-file secrets/owner.token --execute' < deleted.json
   ```

5. Open the server:

   ```bash
   docker compose run --rm --no-deps api memoryd --release-restore-review &&
   docker compose up -d --wait --wait-timeout 1200 api worker retention mcp
   ```

The server answers at the same address with the same tokens. It [replaces them before they end](../docs/guides/docker.md#renew-tokens), so your `secrets.tar` can be older than the archive: where `setup` warns about `owner.token` or `agent.token` in step 3, make a new one there with `docker compose run --rm --no-deps setup new-token owner` (or `agent`). After step 1 its containers and volumes are called `arkism-restored-…` and `arkism-restored_…`: change the names in your backup script. When you no longer need the old data, `docker compose -p arkism down --volumes` deletes it for good. Do that within seven days: until then the old volumes still hold what you delete on the new server.
