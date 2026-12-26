# Server mode

Most people only need the desktop app in built-in mode. Run a server when several PCs, or several people, should share one Arkism.

A server is the same Arkism API (`memoryd`) and worker, backed by Postgres with pgvector. The desktop app reaches it over SSH.

## Connect the desktop app over SSH

The app connects with one SSH address and nothing else. It runs `arkism connect-info` on the server over SSH, reads the API address, owner token and scope, and forwards the API port to the PC through the same SSH login. The forward restarts on its own if it drops.

Agents on the PC reach the server's Arkism tools over the same SSH login. When that connection ends because the PC slept, changed network or the server restarted, the client connects again by itself, so the agent need not be restarted. A tool called meanwhile waits about 20 seconds and then answers that Arkism is not connected. A call that was already on its way when the connection broke is not repeated: the answer says that it may have run, so check the result before you repeat it. When the server refuses the login or its host key changed, the client stops trying and the answer says so: connect to the server again in the app.

On the server:

1. Build and install the `arkism` tool:

   ```bash
   go build -o arkism ./cmd/arkism
   sudo install -d /srv/arkism/bin /srv/arkism/config
   sudo install -m 0755 arkism /srv/arkism/bin/arkism
   ```

2. Save the owner token where your SSH user can read it, and nobody else:

   ```bash
   printf '%s\n' 'OWNER-TOKEN' | sudo tee /srv/arkism/config/owner.token >/dev/null
   sudo chown "$USER" /srv/arkism/config/owner.token
   sudo chmod 0600 /srv/arkism/config/owner.token
   ```

3. Check it: `/srv/arkism/bin/arkism connect-info` prints the connection details as JSON.

The defaults are the API at `http://127.0.0.1:8091` and the token at `/srv/arkism/config/owner.token`. If yours differ, set `ARKISM_URL` and `ARKISM_TOKEN_FILE` for the SSH user, or write them once into `/srv/arkism/config/client.env`, which every `arkism` command reads when the variable is not set. This is the way for a Docker install whose API is published on another address: the app runs `/srv/arkism/bin/arkism` over SSH without your shell profile, so a variable in `~/.bashrc` does not reach it, and without the file the tool reports that the server could not be read.

```bash
printf '%s\n' 'ARKISM_URL=http://127.0.0.1:18091' | sudo tee /srv/arkism/config/client.env >/dev/null
```

The file holds `KEY=VALUE` lines (`#` comments, an optional `export ` and quotes are allowed); only `ARKISM_URL`, `ARKISM_TOKEN_FILE` and the server-side capture model settings (`ARKISM_CAPTURE_MODEL`, `ARKISM_REFLECT_MODEL`, `ARKISM_REVIEW_PROVIDER`, `ARKISM_REVIEW_PROTOCOL`, `ARKISM_REVIEW_BASE_URL`, `ARKISM_REVIEW_MODEL`, `ARKISM_REVIEW_API_KEY_FILE`, `ARKISM_REVIEW_FALLBACK_MODEL`; see [OpenCode Go](#opencode-go)) are read from it, and a variable set in the environment still wins. `ARKISM_CONFIG` names another file. It holds no secret (an API key itself is never read from it, only the path of a key file), so mode `0644` is fine.

The app looks for `arkism` in `/srv/arkism/bin` and on `PATH`; the connection form also has a field for another path.

On the PC:

1. Make sure `ssh me@my-server` works from a terminal on this PC. With an SSH key or agent there is no password prompt. A password works too: type it in the app, and after the login works it is kept in the OS credential store (Windows Credential Manager, macOS Keychain, Linux Secret Service), never in a file. Windows uses the built-in OpenSSH client.
2. In the app, open **Settings › 연결 (Connection)**, type `me@my-server` (or a `~/.ssh/config` alias, optionally with `:port`) and connect. The port, key file and password are under **자세히 (Details)**.
3. A server the app has not seen before shows its host key fingerprint first. Approve it only when it matches the one your server admin gave you; a password is sent only to an approved host.

### Keep the server at the app's version

`GET /healthz` (no token) reports `version`, `api_level` and `features`. When the server is older than the app, the app shows one banner and turns off only the features that server lacks.

The banner's **서버 업데이트** button installs the server bundle with the app's own version from the GitHub release (`arkism-server-<version>-linux-<amd64|arm64>.tar.gz`). The PC checks the bundle's signature with the same key it uses for app updates, then sends it over the same SSH login. On the server it:

1. finds the install folder (`/srv/arkism/bin`, the form's path, or `arkism` on `PATH`) and the running systemd services that start programs from it (not jobs a timer starts),
2. asks the new `memoryd` whether the database schema fits it, as the service's own user and with its database settings,
3. backs up `arkism`, `arkism-crew`, `memoryd` and `memory-principal` to `.backup-<time>` in that folder (the three newest are kept),
4. swaps in the new files, restarts those services, waits for `/healthz` to report the new version and checks that the API, and every service that ran steadily before, keeps running,
5. restores the backup and restarts again if that check fails. When the old `memoryd` cannot use the database any more (after a migration), the new files stay and the message is `health_failed_kept`: read the service's log (`journalctl -u <service>`), or install a newer version.

The SSH user needs to be root, or have passwordless sudo (`sudo -n`) for the copy and `systemctl restart`. If something is missing (write access, sudo, a systemd service), the app stops before changing anything and says what is needed. `disk_full` means the folder needs free space. `restart_needed` means the installed programs are not the ones that run, and no saved copy matches the running one: restart the services yourself, check that they work, then update again.

If the connection drops after the files have arrived, the server finishes the update, or the rollback, on its own; connect again to see the version. If the server itself went down in the middle, press the button again: the last good backup is remembered in `.update-pending` and stays the one to roll back to.

#### When the update needs a database migration

Migrations are never run by the button, because an older program cannot use a migrated database. The update stops before it changes anything, with `needs_migration` and the path of the new `memoryd`, which it leaves on the server. Then:

1. Back up the database ([backup-restore.md](backup-restore.md)).
2. Run the new program with the `arkism_init` connection. The `memoryd` that is already installed cannot do this; it only knows its own schema.

   ```bash
   sudo sh -c 'MEMORY_DATABASE_URL="$(cat /srv/arkism/config/init.url)" /srv/arkism/bin/.next-0.1.49/memoryd --init-db'
   ```

   Use the path from the message, and your own place for the `arkism_init` address if it is not `init.url`.
3. Press the update button again right away. The old programs cannot start on the new schema, so do not restart them in between.

### Open the screens in a browser

On Windows, start the installed desktop app in local mode. Open the address in the `url` field of `%LOCALAPPDATA%\dev.arkism.desktop\runtime\agents.json` with `/app/` appended in a browser on the same PC. Sign in using `owner.token` from your chosen storage folder. The loopback port can vary.

To serve the screens from a separate server on your private network, follow these steps.

1. Build the UI once: `npm ci --prefix desktop/frontend --no-audit --no-fund && node desktop/frontend/build.cjs` (output: `desktop/ui-dist`).
2. Copy that folder to the server and set `ARKISM_WEB_UI_DIR=/srv/arkism/web-ui` for `memoryd`, then restart it. `GET /` now redirects to `/app/`. `memoryd` refuses to start if the folder is not a build (it has no `.arkism-frontend-output` file), so the source folder with its tests is never served.
3. Make `memoryd` reachable from your network (`--listen`, or a reverse proxy with TLS). Expose it to the internet only in [public mode](public-mode.md), behind TLS; public mode never serves the screens to a public address.
4. Open `http://my-server:8091/app/` and paste an Arkism access token. The browser keeps it only for that tab (session storage) and sends it as a Bearer header; `/v1` authorization does not change.

SSH connection, the built-in Arkism, backups and agent setup stay in the desktop app; the browser shows a short note there instead.

## Install by hand

1. Prepare Postgres 17 with pgvector and two roles: `arkism_init` owns the schema, `arkism_app` is used by the API and the worker. The `vector` extension must live in the `extensions` schema. [`tools/roles.sql`](../tools/roles.sql) does all of it in the database `psql` is connected to. Run it once as the PostgreSQL administrator, with that one's password and two of your own. They stand before `psql` because every user of the computer can see its command line:

   ```bash
   PGPASSWORD='...' INIT_PASSWORD='...' APP_PASSWORD='...' \
     psql 'postgres://postgres@127.0.0.1:5432/postgres?sslmode=disable' -v ON_ERROR_STOP=1 \
     -c '\getenv init_pw INIT_PASSWORD' -c '\getenv app_pw APP_PASSWORD' \
     -c 'CREATE DATABASE arkism' -c '\connect arkism' -f tools/roles.sql
   ```

2. Create and check the schema with the `arkism_init` connection:

   ```bash
   export MEMORY_DATABASE_URL='postgres://arkism_init:PASSWORD@127.0.0.1:5432/arkism?sslmode=disable'
   go run ./cmd/memoryd --init-db
   go run ./cmd/memoryd --check-indexes
   ```

3. Register an owner token and a worker token, still with the `arkism_init` connection. The token is read only from `MEMORY_PRINCIPAL_TOKEN` and is never printed. `--actions '*'` grants every action in that project; list actions (for example `read:memories,search:memories,context:read`) to narrow it. [sso.md](sso.md#roles) has the list for a person who may only read. `--users '*'` lets the owner open every person's and agent's memories there; without it the owner sees only its own and cannot rename, clear or delete the space ([user scopes](principal-tokens.md#user-scopes)).

   ```bash
   install -d -m 700 "$HOME/.local/share/arkism-admin"
   go run ./cmd/memory-principal --generate-token-file "$HOME/.local/share/arkism-admin/owner-token"
   go run ./cmd/memory-principal --generate-token-file "$HOME/.local/share/arkism-admin/worker-token"
   MEMORY_PRINCIPAL_TOKEN="$(cat "$HOME/.local/share/arkism-admin/worker-token")" go run ./cmd/memory-principal \
     --principal worker --role service --organization default --project default --actions '*'
   MEMORY_PRINCIPAL_TOKEN="$(cat "$HOME/.local/share/arkism-admin/owner-token")" go run ./cmd/memory-principal \
     --principal management:owner --role human --organization default --project default --actions '*' --users '*'
   ```

   Tokens expire within 90 days, and then the API and the worker do not start.
   Existing grants do not extend that lifetime: `memory-principal
   --renew-token-file FILE` once a day replaces a token in time. See
   [token generation, rotation and upgrade](principal-tokens.md) for this, the
   Windows commands, a lost token and the legacy-token transition period. When a
   command fails it says what to change.

   For another project, run both registrations again with its `--project`. The worker
   reads only the projects it has a grant in: without one the project's memories are
   saved but never found by meaning, and its background jobs, the final erasure of
   deleted records among them, wait. `memory-principal` says so when it registers
   somebody in a project without a worker, `GET /metrics/health` answers
   `worker_access: missing` there, and a search names `memory_worker_not_granted` in
   `degraded`. The jobs that waited run once the worker has its grant.

4. Put the settings in an env file of your own, with `MEMORY_DATABASE_URL` set to the `arkism_app` connection, and start the API and the worker. `memoryd` does not read the file by itself.

   ```bash
   set -a; . ./arkism.env; set +a
   go run ./cmd/memoryd             # API, default 127.0.0.1:8091
   go run ./cmd/memoryd --worker    # embedding and index worker (needs MEMORY_EMBEDDER)
   ```

5. Delete old access records once a day. The server writes one for each request and
   cannot delete them, because only the `arkism_init` role may. Without this step the
   database keeps growing. On a server with systemd, put `memoryd` in place, keep that
   connection in a file that only root can read, and turn on the timer:

   ```bash
   go build -o memoryd ./cmd/memoryd        # not needed when /srv/arkism/bin has it
   sudo install -D -m 755 memoryd /srv/arkism/bin/memoryd
   sudo install -d /srv/arkism/config
   printf 'MEMORY_DATABASE_URL=%s\n' 'postgres://arkism_init:PASSWORD@127.0.0.1:5432/arkism?sslmode=disable' \
     | sudo install -m 600 /dev/stdin /srv/arkism/config/arkism-init.env
   sudo cp deploy/systemd/arkism-audit-retention.* /etc/systemd/system/
   sudo systemctl daemon-reload
   sudo systemctl enable --now arkism-audit-retention.timer
   sudo systemctl start arkism-audit-retention.service      # the first run, now
   journalctl -u arkism-audit-retention.service -n 5        # how many records it deleted
   ```

   Records are kept for 30 days. For another time add `MEMORY_AUDIT_RETENTION_DAYS`,
   `ARKISM_LLM_TRACE_RETENTION_DAYS` or `ARKISM_RETRIEVAL_TRACE_RETENTION_DAYS` (a number
   of days, `0` keeps them all) to the same file. Without systemd, let your scheduler run
   `memoryd --audit-expiry execute` with that connection; `preview` only counts. On a
   server that runs the image by hand, `tools/audit_retention.sh execute` does it in Docker.

`/healthz` and `/livez` say the process is alive, whatever the state of the database. `/readyz` says the schema, extensions and indexes are ready. Indexes are never created at startup.

## Use Supabase Cloud as the database

Arkism only needs Postgres with pgvector, so a Supabase project works as a managed database (backups and upgrades are done by Supabase). Arkism does not use Supabase Auth, Storage or Realtime.

1. Create a project. Supabase already keeps extensions in the `extensions` schema; enable `vector` there (Database › Extensions).
2. In the SQL editor, run [`tools/roles.sql`](../tools/roles.sql) with two changes: put `postgres`, the name of the database, in place of `:"DBNAME"`, and the two passwords, in single quotes, in place of `:'init_pw'` and `:'app_pw'`.
3. Use the **direct connection** or the **session pooler** (port 5432). The transaction pooler (port 6543) does not keep a session, which memoryd needs. Add `sslmode=require`:
   ```sh
   export MEMORY_DATABASE_URL='postgres://arkism_init.PROJECT_REF:PASSWORD@aws-0-REGION.pooler.supabase.com:5432/postgres?sslmode=require'
   go run ./cmd/memoryd --init-db
   ```
4. Run the API and worker with the same URL but the `arkism_app` role.

## `memoryd` flags

Choose exactly one execution mode per invocation. API is the default; worker,
initialization, reindex, snapshots and offline maintenance are mutually exclusive.
Combining them is rejected before connecting to the database. `--recovery` is
allowed only with the API or worker mode. Existing individual flags and defaults
remain supported.


| Flag | What it does |
|---|---|
| (none) | Run the HTTP API (`--listen`, default `127.0.0.1:8091`) |
| `--worker` | Run the embedding and index worker instead |
| `--init-db` | Apply pending [versioned migrations](database-migrations.md) with the migration owner |
| `--check-indexes` | Check migration history, schema, search indexes and row-level security |
| `--semantic-index create\|drop` | Create or drop the optional pgvector index (`MEMORY_SEMANTIC_RETRIEVAL=1`) |
| `--reindex` | Queue embedding jobs for records the current embedder has not indexed, then exit |
| `--space-repair preview\|execute --space workspace/project` | Repair one space's derived state, then print a JSON report: observations whose cited memories are gone or retired (execute marks them stale, as a live delete would), rules copied from a memory that was permanently deleted (execute deletes them), and bundle text older exports left on job rows (execute clears it). Run `preview` first; it changes nothing |
| `--space-rename preview\|execute --from workspace/project --to workspace/project2` | Move one space to a new project id of the same workspace in one transaction, then print a JSON report of what moved: records (scope columns, documents, and ids derived from the scope, recomputed with every reference to them), graph, traces, code index, memberships, permissions and decision counts. If anything stops it, nothing has changed and it exits non-zero without a report. The new name must be free (no rows, nobody else's grant), it must not start with `@`, and no job of the space may be running. Stop the server first. Run `preview` first; it counts the same rows and changes nothing. Kept conversations, webhook secrets and connector grants are encrypted for the name of their space and are sealed again, so run it with the server's `MEMORY_SESSION_ARCHIVE_KEY` and, where the server has them, `MEMORY_WEBHOOK_KEY` and `MEMORY_CONNECTOR_KEY`; a missing or wrong key refuses the rename. OAuth grants, unredeemed OAuth codes and API keys of the old name end. A big space takes long (roughly five minutes per million small records, more with many memories) and needs free disk space of about twice its size. Stored files are keyed by digest and do not move. Privacy deletion requests move with their id, request hash and report reference, and graph relations follow their evidence id. Knowledge sources and bindings, the receipts of sources, captures and consultations, and skill versions keep their ids, and other idempotent writes keep their request hash, because the row does not keep the key or request body the value was hashed from; reads by id still work, but repeating an old request under the new name is not recognized as a repeat. Messenger destinations stay under the old name |
| `--collect-blobs` | Check the whole file folder with the worker's settings, remove files nothing points to and the leftovers of broken uploads, then print the counts as JSON. The worker already removes, within an hour, the files of what was deleted, so this is only needed after a crash or a restore. With object storage it removes every object of the bucket (or prefix) that this database does not know, so [never let two servers use one](backup-restore.md#restore) |
| `--privacy-backup-expiry TIME` | Tell the server the time (RFC 3339) of the oldest backup you still keep: deletions that finished before it are completed. Prints how many as JSON and exits; uses `MEMORY_WORKER_TOKEN`. See [Old archives and finished deletions](backup-restore.md#old-archives-and-finished-deletions) |
| `--rewrap-keys` | Schema owner (the `arkism_init` connection; any other role is refused): re-wrap every encrypted space's data key under the current key-encryption key (`MEMORY_KEK`), then print a JSON report and exit. Keys it cannot open (no matching `MEMORY_KEK_PREVIOUS` or derived key) are counted as `failed` and make it exit non-zero. See [Encrypted spaces](#encrypted-spaces) for a rotation |
| `--adopt-restored-blobs` (`--restored-dump` for a copied file directory), `--recovery`, `--release-restore-review` | Restore steps, see [backup-restore.md](backup-restore.md) |

## Configuration

A minimal env file, with fake values:

```sh
MEMORY_STORE=postgres
MEMORY_DATABASE_URL=postgres://arkism_app:change-me@127.0.0.1:5432/arkism?sslmode=disable
# none, auto, tei, embed_texts, embed_passage, ollama or gemini; the worker needs this line
MEMORY_EMBEDDER=none
# the API listens on loopback only
MEMORY_LOCAL_STANDALONE=true
MEMORY_WORKER_TOKEN=example-worker-token
# memories written by AI a day; without this line all of them are refused
MEMORY_CANDIDATE_DAILY_LIMIT=50
```

Write comments on lines of their own: systemd makes a comment after a value part of
the value. Keep the file out of Git. Most mistakes in it do not stop the server. When a setting
holds a word it does not take or a number outside its range, or when a name is
misspelled, the log says so at each start and names what holds instead. For example:

- `MEMORY_DREAM_IDLE must be from 1m0s to 24h0m0s; the default is used`
- `MEMORY_DREEM is not a setting and has no effect; did you mean MEMORY_DREAM?`

The log never repeats the value. After you change a setting, look for lines with the
level `WARN`. All settings:

| Name | Meaning |
|---|---|
| `MEMORY_DATABASE_URL` | Postgres connection (required). API and worker use the `arkism_app` role |
| `MEMORY_EMBEDDER` | `none`, `auto`, `tei`, `embed_texts`, `embed_passage`, `ollama` or `gemini`. Required for the worker (see [Model providers](#model-providers)). `auto` finds a model at startup (see [Automatic embedder](#automatic-embedder)) |
| `GEMINI_API_KEY`, `GEMINI_EMBEDDING_REVISION`, `GEMINI_EMBEDDING_MODEL`, `GEMINI_EMBEDDING_BASE_URL` | For `MEMORY_EMBEDDER=gemini`. The key and the revision are required; the revision is a label you choose (for example `r1`). Change it when the vectors must be made again, then run `memoryd --reindex` |
| `OLLAMA_QUERY_PREFIX`, `OLLAMA_DOCUMENT_PREFIX` | Text put before a question or a stored text for `MEMORY_EMBEDDER=ollama` (default: the instruction of the Qwen3 embedding model). Set but empty means none; write a line break as `\n` |
| `TEI_MAX_BATCH` | Texts sent in one embedding request with `tei` (1–4, default 4). It must equal the limit of the embedding server (`TEI_SERVER_MAX_CLIENT_BATCH`); a mismatch stops startup |
| `MEMORY_VECTOR_MAX_DISTANCE` | Cosine distance (above 0, below 2, default 0.5) beyond which a match by meaning alone is left out of search |
| `MEMORY_TOPIC_DIGEST_MAX` | Most topic digests one space keeps (1–100, default 15) |
| `MEMORY_SKILL_SCOPE` | `workspace/project/user` where skill use reported from another space is looked up last. Any other form is ignored |
| `MEMORY_EMBEDDER_AUTO_TIMEOUT` | How long `auto` waits for each candidate's test embedding (Go duration, default `10s`, at most `2m`) |
| `MEMORY_VECTOR_MAX_DISTANCE` | How far in meaning a memory may be from the question to be found without a matching word: a cosine distance between 0 and 2. Lower returns fewer unrelated memories, higher misses fewer. Unset uses `0.55` with the default model `qwen3-embedding:0.6b` and `0.5` with any other. Models place text at different distances, so set it after checking a few questions |
| `ARKISM_MODEL_SIDECAR` | Optional local model server memoryd starts and stops itself, as a JSON argv array (for example `["/opt/models/server","--port","8089"]`). See [Local models](#local-models) |
| `MEMORY_GOOGLE_CLIENT_ID`, `MEMORY_GOOGLE_CLIENT_SECRET`, `MEMORY_GOOGLE_ALLOWED_EMAILS`, `MEMORY_DESKTOP_TOKEN` | Google sign-in for the desktop app (all four or none). See [Person sign-in (SSO)](sso.md) |
| `MEMORY_OIDC_*`, `MEMORY_SIGNIN_AUDIT_SCOPE` | Sign-in with any OpenID Connect provider (Okta, Entra ID, Keycloak, Google), mapped to owner, member and read-only principals. See [Person sign-in (SSO)](sso.md) |
| `MEMORY_LOCAL_STANDALONE` | `true` for single-owner mode. The API then listens on loopback only |
| `MEMORY_WORKER_TOKEN` | Service token for the worker and readiness checks |
| `MEMORY_CANDIDATE_DAILY_LIMIT` | Daily cap (1–100000) for AI-written memory candidates, counted from 00:00 UTC. Unset means none are accepted, assistant API `remember` included. What a person writes or fixes in the app is never counted. What a user ordered to be remembered (see `MEMORY_ACTIVATION`) may use as much again, so a day full of AI notes does not refuse it. The desktop app and the Docker stack set 50 |
| `MEMORY_MODEL_DAILY_LIMIT` | Daily cap (1–100000, default 40) for the calls one space makes to the server model, counted from 00:00 UTC. Files and texts read for memory, documents of connected services, images, scans and audio, wiki pages, topic summaries, observations, causal links, model name extraction and decision calls share it. A long document takes one call per part. Answers (`/v1/reflect`), search and the dream have caps of their own. When it is used up, uploads get `429 model_budget_exceeded`, and a connected service says so and goes on the next day. Give the API and the worker the same value; one outside the range stops the server at start |
| `MEMORY_CAPTURE_MERGE_SIMILARITY` | Cosine similarity (0–1, default 0.92) at which a captured claim gets a merge proposal toward the closest approved memory instead of a plain review entry. Needs an embedder; a person still decides |
| `MEMORY_CAPTURE_GATE_BUDGET` | How long one capture request may wait on the embedder for that merge check, over all its claims (Go duration, up to 40s, default 15s). Claims past the budget stay ordinary candidates, so a busy embedder no longer turns a capture into a request timeout; their check is queued (job kind `capture_merge_gate`, one per candidate revision) and the worker runs it later with its own credentials, opening the same proposal a person decides. A candidate decided before then is skipped. A worker registered with narrowed actions needs `search:memories`, `context:read` and `external:transfer` for it; without them the queued check ends with a warning in the log and the candidate stays on plain review |
| `ARKISM_REFLECT_REREAD` | `on` (or `1`) makes `POST /v1/reflect` reread the conversation before answering; off by default. One extra model call copies at most 25 lines from the conversation sources of up to 10 capture batches (those the retrieved memories came from, then those of the 5 turns the question matches best, then the other batches of the same sessions, found through the `session:` tag of their memories); only lines that are word for word in those sources are added to the answer prompt. `ARKISM_REFLECT_REREAD_MODEL` names a cheaper model on the server model's endpoint for that call (default: the server model). With `prompt_only` the lines are added to the returned prompt the same way. The call has its own daily cap, apart from the reflect cap (`ARKISM_REFLECT_REREAD_DAILY_LIMIT`), and needs `read:sources`; optional lookup/model failures or timeouts (45s) retain the baseline; a selected source or dependency changing during the operation rejects delivery |
| `ARKISM_REFLECT_REREAD_DAILY_LIMIT` | Daily cap per project (1–100000, default 1000) for the reread call of `ARKISM_REFLECT_REREAD`. The reflect cap of 100 a day is not changed by it; a value outside the range stops the server at start |
| `ARKISM_REFLECT_PASSAGES` | How many conversation passages (0–50, default 0 = off) `POST /v1/reflect` adds to the answer prompt next to the retrieved memories, without taking a place from them. A passage is a stored conversation turn batch the question matches (keyword, and vector when the question could be embedded) with the batch before and after it, word for word with its `[date] speaker:` lines; at most 40,000 characters in all. No generation model is called for passage selection; an initial vector search can make one additional metered query-embedding call. When enabled, ordinary follow-up `recall` also searches original conversation wording using keywords, sharing the tool token/chunk allowance with memory hits and retaining the same total passage/character limits. Fresh passages may replace older optional passages; all previously admitted source snapshots remain subject to delivery checks. Observation-only recall is unchanged. It needs `read:sources`; recorder/date/tag filters and source dependencies apply to matched turns and neighbors. Model-bound text also needs an explicit per-source transfer decision. Selected source snapshots are verified before and after model use and before prompt delivery; erasure or change rejects delivery. Whole optional blocks are dropped when the combined prompt budget is exhausted. With `prompt_only` the passages are in the returned prompt the same way; a value outside the range stops the server at start |
| `MEMORY_DREAM` | `auto` (default) or `manual`; any other word, `off` included, counts as `manual`. In `auto` the worker tidies a space's memory on its own once the space has been quiet for `MEMORY_DREAM_IDLE` (Go duration, 1m–24h, default 30m) after the last capture, review entry or cleanup proposal, and at the latest `MEMORY_DREAM_EVERY` (1h–30d, default 24h) after the first unprocessed one. A run applies what the AI already judged, without a person approving each item, in seven stages: open duplicate and newer-version cleanup proposals (the kept memory supersedes the other); open conflicts between two memories (the one the user stated wins over one inferred or observed for them, else the one that took effect, was observed or was written later, at least a minute apart); review entries of every kind, lessons and procedural ones included (except lessons learned from runs, which wait for skill promotion): the AI reviewer's verdict settles them whatever the risk call. `keep` is saved, `fix` is saved with the reviewer's wording (a rule the user stated keeps the user's own), `discard`, `merge` and a duplicate are rejected (and can be restored; a duplicate of a memory that is gone is judged on its own), a newer version supersedes the memory it replaces, and a contradiction is decided by the same two rules. An inferred claim is rejected when the reviewer found its meaning changed (`same_meaning`), when it contradicts something and neither rule separates the two, or when it would retire a memory a person wrote or stated, or a standing rule. A text that reads like an order to an AI and is not the user's own statement is rejected too. What is saved this way is a memory, a hint: it becomes a rule in force only when the user stated it with a rule; merging paraphrases (memories of one kind and one authority, never one a person wrote or stated or a standing rule, that say the same thing in other words or another language become one memory that cites every source of the group and supersedes its members); insights (a preference, recurring pattern or lesson at least three memories show together becomes an inferred memory citing all of them; one a person undid is not derived again); skill promotion (a lesson learned in at least three runs with confidence at least 0.7 is drafted into a skill version, updating the catalog skill the skill search finds for it, and made the active version; each lesson group is promoted once, a draft for a new skill without at least two numbered steps, or any draft without a stated case where it should not be used, is not activated (this applies to the dream's own drafts only, a draft a person asks for is not held to it), and a revision is not applied when it drops lines of the version it replaces without carrying their wording on, adds steps no lesson supports, or adds, removes or lets go of a prohibition (a negation word such as "not", "never" or "않는다" on a line it rewrites); the skip reason says which. Before promoting, the stage also takes back a version it made active earlier when the runs that used it say it does not help. It counts runs, not use reports: one run that reports many failures counts once, a cancelled use counts as neither, and only runs of the last 7 days count (for the version it replaced, from 7 days before the replacement). A version is taken back after at least five failed runs that are at least twice the runs that went well, or at least three failed runs that are the majority while the version it replaced failed less often over at least three runs. The skill returns to the version before when a person could still roll back to it (approved, not expired, its sources and relations intact); otherwise, or when there is none, it is left without an active version. A skill whose version was taken back is not drafted again in the same run, so the step stays undoable; a version is taken back at most once and this part needs no model, only `read:skills` and `apply:skills`); and memories whose expiry passed (status `expired`). Nothing is deleted. Only these entries wait for a person: a password or key written out, a one-time permission the user ordered to be remembered, a rule from an app or connector, a text that reads like an order to an AI and is said to be the user's own, two contradicting statements of the user whose order is not known, an entry in an open conflict, and one whose automatic decision a person undid. An order to remember that was held for one of these stays with the user even when the reviewer would discard it. An entry without a verdict waits for the AI reviewer unless its risk call reaches `MEMORY_DREAM_MIN_CONFIDENCE` (0.5–1, default 0.7: low risk 0.9, medium 0.7, high 0.3, a failed meaning check −0.2; merges and insights also need the model's own confidence of 0.8). What a version before this rule left waiting is looked at once more. Automation never retires a memory a person wrote or stated, or a standing rule, on a claim that is not the user's own statement (reason `needs_person`): a newer version or a contradiction won by time is rejected instead, an open conflict or cleanup proposal stays open, merging leaves it out and an insight only cites it; a newer version the user stated still supersedes it. `basis:explicit_user` counts as the user's own statement here, with one exception: on an agent's credential, and without the user's message as evidence, it does not retire what the person wrote themselves, a statement whose evidence is the user's message, or a standing rule. A correction in the user's own words that names the memory it corrects (`supersedes`) replaces it however soon it came, in one change that undo reverses; one still waiting for the reviewer leaves the memory in use and the conflict open. A review entry nobody classified (no `risk`, as every `remember` call writes it) is classified by fixed rules, with or without `MEMORY_DREAM_MODEL` (that model merges and derives, it does not classify): private, restricted or personal data (including a medicine's dose and another person's private life events), a private marker, a secret, a one-time permission (even in the user's own words), or a progress log is high risk and waits; the user's own words (`basis:explicit_user`: a hook capture of the user's literal words, or a `remember` call whose `basis` is `explicit_user`, which an agent may set only for what the user stated directly; `remember` sends `inferred` by default) are low risk and become active; anything else is medium, with a confidence kept below `MEMORY_AUTO_PROMOTE_CONFIDENCE`, so it waits (`awaiting_review`) for the AI reviewer. The change reason ends in `(heuristic)`; nothing is stored on the entry, so a later classification by the AI reviewer takes its place. An entry an earlier run left as `not_classified` is judged on the next run. The AI reviewer's verdict queues the next dream. Merging, insights and skill promotion need `MEMORY_DREAM_MODEL`: a model name on the server model (`SKILL_LLM_*`, for example `SKILL_LLM_PRESET=gateway` with a subscription model); without it those stages are skipped and the rest runs as before. A run makes at most `MEMORY_DREAM_MODEL_CALLS` model calls (0–100, default 12; 0 turns the three stages off) and ends with outcome `model_limit` when they are spent, looking at the same memories again after the next quiet window; dream calls also count toward a daily cap of 200 per space. Only memories that are active, unrestricted, not private and at most 2000 characters are sent to the model, and the transfer needs the worker to be allowed `generate:dream`. Each stage stops after `MEMORY_DREAM_ITEMS` changes (1–500, default 50) or its share of `MEMORY_DREAM_TIME` (1s–80s, default 60s), and the run continues after the next quiet window. Skipped items do not count toward that limit; the report lists the first `MEMORY_DREAM_ITEMS` and counts the rest, and a later run does not list an item again until it changes. `GET /v1/dream_runs` lists what each run changed (status before and after, reason, confidence: no memory text, so erased content never stays in a report) and skipped, keeping the newest 50 runs per space; `POST /v1/dream_runs/{id}/undo` undoes one change or the whole run (people only), as long as nobody changed the row since: a merge or insight is rejected and its members come back, a resolved conflict opens again, a promoted skill gets its earlier active version back, and a version taken back becomes active again. The worker token needs `transition:memory_candidates`, `transition:memories`, `read:maintenance_proposals`, `write:maintenance_proposals` and, for the model stages, `write:memory_candidates`, `generate:dream`, `analyze:skills`, `read:skills`, `write:skills`, `write:skill_versions`, `write:sources` and `apply:skills` in the space; without them the run (or the stage) is logged as `denied:<action>` and changes nothing. Its principal also needs the database permissions `db:read` and `db:write` there: without `db:read` the worker cannot see the rows it writes, so the run fails with a warning naming `db:read` in the log instead of reporting an empty run. The time-limited reviewer grant (`MEMORY_REVIEW_POLICIES`) does not apply to it: its kinds and its expiry neither allow nor block a dream. `manual` returns to a person approving every item |
| `MEMORY_RECONCILE` | `async` (default) or `sync`: when a captured claim (`POST /v1/capture`, the `remember` tool) is compared with the space's memories. `async` leaves it to the dream above. `sync` compares it right away with the five closest active memories and reports `reconcile {action, target_ids, reason}` on each item: `NOOP` rejects the new review entry as a duplicate and returns the existing memory, `UPDATE` and `INVALIDATE` approve it and supersede the memories it replaces, `ADD` leaves it for review as before. A capture request's `reconcile` field overrides this default. Without `MEMORY_DREAM_MODEL` only an exact or near-exact duplicate (90% of the distinct words in common) is decided and nothing is invalidated (a claim that carries a rule repeats only a memory whose rule is in force, else it is kept for review); with it, the model's answer must name only offered memories, and retiring a memory needs `MEMORY_AUTO_PROMOTE_CONFIDENCE` (default 0.85), dropping a duplicate `MEMORY_DREAM_MIN_CONFIDENCE`. Changes go through the dream's review path and are listed in `GET /v1/dream_runs` with trigger `sync`, undoable like any dream change. The caller needs `transition:memory_candidates` and `transition:memories` (and `generate:dream` for the model) and `MEMORY_DREAM` must be `auto`; an agent or service caller never retires a memory a person wrote or stated, or a standing rule, and leaves an invalidation proposal instead. `MEMORY_RECONCILE_TIMEOUT` (100ms–1m, default 5s, and never past the capture's merge-gate budget) bounds the search and the model call; on a timeout, a failure or anything refused the claim is added as before. `MEMORY_RECONCILE_SIMILARITY` (0.5–1, default 0.50 with the default embedding model and 0.75 with another) is the cosine similarity between the claim and a memory, both embedded as documents, that a memory needs to be compared; a memory found only by words needs 30% of the claim's words |
| `MEMORY_ACTIVATION`, `MEMORY_INSTANT_UNDO_WINDOW` | What the user orders to be remembered is active at capture whatever this says: event type `explicit_remember` with `basis:explicit_user`, which the `remember` tool sends for `user_request: true`, the assistant API for the same field, the hooks for a message such as "기억해 줘" or "remember this", the client libraries for `user_request` / `userRequest`, and `ark:remember`. A hook takes a message for an order only when a sentence the user typed says so: a refusal ("이거 기억해 두지 마"), a statement of fact, words in quotation marks and pasted text are none. A rule that forbids something ("개인정보는 arkism에 저장하지 마. 이거 기억해") is an order, and it covers nothing that stands before it; a message that begins with a refusal ("아니다, 방금 그거 기억하지 마") takes back the orders before it that were not sent yet. Pasted text is saved by an order only when nothing else to remember is typed or the order says where it stands ("다음 메일 기억해줘:"). The event of a hook up to 0.1.48 (`pipeline_version` ending in `-hook-v1`) or of the client libraries up to 0.2.1 (`sdk-v1`) is not an order, because the hook gave it to every batch in which a message held the word and those clients give it to every `remember()`: such a claim is decided like any other until the hooks on that computer (`-hook-v2`) or the client are updated. An order is compared with the closest memories first; without a model only the same statement (the same words in the same order, the same numbers) counts as a repetition; a memory a person wrote is not retired by it, a question about it waits in the review instead. Personal details, lessons and standing rules are kept, a rule as a rule in force. That holds too when the same words are already saved or waiting without the rule: that memory takes the rule over (`accepted`, undone together with it). An ordered rule that the server may not put in force itself (no `MEMORY_WORKER_TOKEN` for an agent's credential, or a person undid it before) waits for a person with its rule; it is never answered as said already. What looks like a credential, a permission for this one time and a text that reads like an order to the AI wait for a person (`review_required:credential`, `:one_time_permission`, `:instruction_like`). The credential check reads the text, summary, reasons, keywords and labels: a sentence that only says where a password is kept or how it is handled passes, one that may give it waits, also when the server cannot tell, and also in a space with activation `instant`. What was only noticed is decided by the AI reviewer; a person is left only a credential written out. A rule waits too when its caller may not write directives itself (an API key, an OAuth connector), and so does an automated capture (`automated: true`, the optional session processor). `MEMORY_DREAM=manual` turns this off too. For everything else: `dream` (default) or `instant`: the server default of the space setting `activation`, which says when a captured claim (`POST /v1/capture`, the `remember` tool) becomes active. `dream` leaves it to the dream above, after the space's quiet window. `instant` activates it at capture when the dream's fixed rules call it low risk and the user stated it: `basis:explicit_user`, nothing private, restricted or personal, no private marker, no secret or credential written out (the same check the heuristic classification uses), not a standing rule, a lesson or a progress log, not instruction-like, no extractor risk call above `low`, and no merge proposal from the capture's merge gate. The item answers `accepted` with reason `instant_activation` and the memory id, and recall finds it on the next turn. The approval goes through the dream's review path as a one-item dream run with trigger `instant` and reason `instant (undo window)`, listed in `GET /v1/dream_runs`, so the approval checks (secrets, defense rules, audit) are the same; `MEMORY_DREAM` must be `auto`. A caller that holds `transition:memory_candidates` and `transition:memories` makes the approval itself; a write-only caller (an API key `app:<id>` or an OAuth write grant `oauth:<id>`, which may only write candidates) has the service principal (`MEMORY_WORKER_TOKEN`, Postgres) make it, for that one claim only: the caller gains no transition or review grant. Without either the claim waits in review as before. Everything else follows the dream path unchanged. A person undoes it for `MEMORY_INSTANT_UNDO_WINDOW` (Go duration, 1m–720h, default 24h) after the capture with `POST /v1/memories/{id}/undo-activation` or `POST /v1/dream_runs/{id}/undo` (the run id is `dream-run-instant-<memory id>`, or `dream-run-sync-<memory id>` when an order replaced or updated an older memory, which the undo brings back): the memory becomes `rejected` and the claim waits in review again, tagged `dream-undone`. After the window both answer 409 `undo_window_closed`; the memory is then corrected or forgotten like any other (review edit, supersede, delete). A run inside its window is never dropped from the newest-50 run list |
| `MEMORY_DREAM_TRIPLES`, `MEMORY_DREAM_TRIPLE_CONFIDENCE` | A dream stage after insights reads relation triples (subject, relation, object) between named entities from approved memories that name at least two confirmed entities, and writes them to the knowledge graph as relations with provenance `auto` (weight = confidence, valid from the run, citing the memory). Relations are uses, depends_on, replaced_by, caused_by, part_of, owned_by, works_on and located_in. Without `MEMORY_DREAM_MODEL` only phrase rules (English and Korean) and approved causal links between memories that each name one entity are read; with it the model also reads each batch of 20 memories. A triple at or above `MEMORY_DREAM_TRIPLE_CONFIDENCE` (0.5–1, default 0.8) is applied; one below is skipped with reason `triple_needs_review` for a person to assert. At most `MEMORY_DREAM_TRIPLES` relations are applied per run (0–200, default 20; 0 turns the stage off). An auto relation never replaces a person's assertion, a person's assertion replaces an auto one, and when its memory changes or is erased it is removed like any assertion. Each is listed in the run report (op `relate`) and `POST /v1/dream_runs/{id}/undo` removes it. The worker needs `write:memory_relations`; recall reaches the relations with `include_graph` (lane `entity_graph`) and `POST /v1/knowledge-graph/expand` follows relations valid now up to 3 steps (default 2) |
| `MEMORY_DREAM_ARCHIVE_SCORE`, `MEMORY_DREAM_ARCHIVE_AGE`, `MEMORY_DREAM_ARCHIVE_RECENT`, `MEMORY_DREAM_ARCHIVE_MAX`, `MEMORY_DREAM_SKILLS` | The last dream stage archives old memories nobody uses; it needs no model. A memory is archived (status `archived`: out of default search, recall and context, listed with `include_inactive=true` and status `archived`) when it is active, older than `MEMORY_DREAM_ARCHIVE_AGE` (Go duration, 7d–10y, default 1440h = 60 days), not used for `MEMORY_DREAM_ARCHIVE_RECENT` (24h–365d, default 720h), and its score is below `MEMORY_DREAM_ARCHIVE_SCORE` (0–1, default 0.05; 0 turns the stage off). The score is confidence × 2^(−idle days ÷ the kind's half-life: episodic 14, semantic 30, decision 60, lesson 180 days) × (1 + ln(1 + uses)); kinds without a half-life (user, procedural, raw) are never archived, nor are pinned memories, rules, memories the user stated, ones a person undid from a dream, or ones in a conflict. A run archives at most `MEMORY_DREAM_ARCHIVE_MAX` (0–500, default 50). Each archive is listed in the run report, so `POST /v1/dream_runs/{id}/undo` brings it back, and a person can also restore one with `POST /v1/memories/{id}/restore` (the desktop app's 보관된 기억 view). That view also lists memories whose end date passed (status `expired`, still `active` until the next dream marks them); a restore clears the passed date, and `POST /v1/memories/{id}/expiry` with a later date brings one back too. Before merging paraphrases, the dream also groups episodic memories of the last 7 days whose stored vectors are close (cosine ≥ 0.85) and merges each group the same way. Only one dream runs per space at a time (a database advisory lock besides the job lease); a second runner skips. `MEMORY_DREAM_SKILLS=review` (or any word but `auto`) keeps every drafted skill version as an inactive candidate for a person to review instead of activating safe drafts. `memoryd -consolidate SCOPE` runs one dream now with `MEMORY_WORKER_TOKEN` and prints its report as JSON. SCOPE is `workspace/project` (the whole space: its own scope, then each user and agent scope holding memories, review entries or cleanup proposals that the worker may transition, reported under `sub_scopes`; one it may not or that another runner holds is listed under `skipped_scopes` with reason `access_denied` or `busy`), `workspace/project/user/agent` (one agent) or `workspace/project/user/` (the user's own scope with no agent: keep the trailing slash). The three-part form `workspace/project/user` is refused on purpose, so a user scope always states its agent, and memoryd exits with a message naming these forms; with `-dry-run` it prints what would be archived and expired and how many items wait, and writes nothing |
| `MEMORY_SKILL_CANARY_EVAL_EVERY` | How often the worker evaluates each running skill canary on its own (Go duration, 1m–30d, default 6h; `0` turns it off, an invalid value keeps the default). Starting a canary (`POST /v1/skills/{id}/canary`) queues its evaluation, and the first one runs this long after the start by the worker's own setting (the API process's value plays no part); the worker then runs the same check as `POST /v1/skills/{id}/canary/evaluate` with the default thresholds (at least 30 runs on each arm, success-rate margin 0.05, token margin 0.25). Until both arms have enough runs it does nothing and looks again after the interval. Then it promotes the canary through the ordinary apply path when it is not worse, with or without a comparison plan (a synced change has none), or else stops the canary trial, and the job ends. This is the only way the worker decides a canary without a person: only inside that job, for that job's own skill, trial and candidate, and only while this setting is on; the worker token needs `apply:skills` in the space, but no `MEMORY_SKILL_AUTOMATION_POLICIES` entry or trial evidence. Each decision is audited as `evaluate:skill_canary:promote` or `evaluate:skill_canary:rollback` with the actor `auto:canary`, plus a decision record (`skill_canary_promoted` or `skill_canary_rolled_back`) carrying both arms' runs, failures, success rates and injected tokens. A promotion can be undone with `POST /v1/skills/{id}/rollback`, a stop by starting a new canary. A person's evaluate call and the scheduled one share one lock per skill (a Postgres advisory lock), so a decision is applied once; a call while another evaluation runs gets 409 and the job looks again a minute later. Run counts come from the use events only Postgres keeps; on another store the job ends without a decision. While the setting is `0` the job keeps looking every 6h without deciding, so switching it on covers canaries already running |
| `MEMORY_PRIVACY_NO_AGENT_RUNTIME` | Unset or `true` (the default) the worker finishes a deletion on its own. Deleting a source hides it from every read at once; its stored text, search index rows and derived records are removed once the deletion's runtime step is recorded. A server that runs no separate agent runtime has nothing to purge in that step, so the worker records it itself within a minute; the deletion then moves from `quarantined` to `waiting_for_retention_or_backup` and its report shows `runtime_purged`, `derived_purged` and `artifacts_purged`. Set `false` only when a separate agent runtime keeps its own copies and records that step itself: the worker then waits for it, and until it is recorded a deleted source's text stays in the database, hidden. Check a deletion with `GET /v1/privacy/deletions/{id}` |
| `MEMORY_PRIVACY_NO_BACKUPS` | A deletion is complete when no backup can hold the erased text any more. Until the worker hears that, from `arkism backup-retention` or `memoryd --privacy-backup-expiry`, it stays at `waiting_for_retention_or_backup`. Set `true` for the worker only when you keep no copy of the server at all, not even of its disk: it then completes the waiting deletions itself, within an hour. See [Old archives and finished deletions](backup-restore.md#old-archives-and-finished-deletions) |
| `MEMORY_BLOB_DIRECTORY` | Folder for attached files. With object storage on, it keeps only the lock and upload staging |
| `MEMORY_BLOB_S3_ENDPOINT` | Optional S3-compatible object storage URL (https, or http on loopback). Set it with `_BUCKET`, `_REGION`, `_ACCESS_KEY_ID`, `_SECRET_ACCESS_KEY`, and optionally `_PREFIX` and `_SESSION_TOKEN` (all `MEMORY_BLOB_S3_*`) to keep attached files there. Deletion and erasure delete the objects. Backups list the stored objects (digest and size) without copying them; restore checks they are there |
| `MEMORY_BLOB_S3_ADDRESSING` | `path` (default) puts the bucket in the URL path; `virtual` puts it in the host name (`https://<bucket>.<endpoint host>/`), for providers that only serve that form. Other providers' S3-interoperable endpoints work with their endpoint URL, the region name they document (for example `auto`), and their HMAC access keys |
| `MEMORY_BLOB_SHAREDKEY_ENDPOINT` | Optional object storage that speaks the Shared Key blob protocol, instead of S3: the account's blob service URL (https). Set it with `_ACCOUNT`, `_CONTAINER`, `_KEY` (the base64 account key) and optionally `_PREFIX` (all `MEMORY_BLOB_SHAREDKEY_*`). Set only one object storage |
| `MEMORY_BLOB_SERVICE_ACCOUNT_ENDPOINT` | Optional object storage that speaks the JSON object API with OAuth service-account keys, instead of S3 HMAC keys: the API base URL (https). Set it with `_BUCKET`, `_KEY_FILE` (path of the service-account key file the provider issues; its token address must be https), `_SCOPE` (the read-write storage scope the provider documents) and optionally `_PREFIX` (all `MEMORY_BLOB_SERVICE_ACCOUNT_*`). The server signs a one-hour assertion with the key, trades it for an access token and reuses it until a minute before it expires. Set only one object storage |
| `MEMORY_DOCUMENT_CONVERTER` | Optional absolute path of a converter run as `<path> <file>` that prints text, for the extensions listed in `MEMORY_DOCUMENT_CONVERTER_EXTENSIONS` (for example `.epub,.rtf,.odt`). `.doc`, `.xls` and `.ppt` have built-in readers; listed there, the converter reads the files those readers cannot. It runs without a shell, with an empty environment, in its own temporary folder (removed afterwards) and process group (stopped as a whole on timeout), for at most 60 seconds, with 4 MiB of output. Other unsupported formats get 415 |
| `MEMORY_FILE_VISION` | `1` when the server model (`SKILL_LLM_*` with `ARKISM_WIKI=on`) takes image input: uploaded png/jpg/webp images, image blocks, and scanned PDFs (JPEG or 8-bit RGB/gray Flate page images, up to `MEMORY_FILE_VISION_MAX_PAGES` pages, default 8, at most 200) are read by it for memory extraction and knowledge uploads. Off by default; without it these uploads get 415 |
| `MEMORY_EXTRACT_BATCH` | `1` lets queued extraction jobs of more than 2 chunks send them to the server model as one provider batch (messages protocol only: `{endpoint}/batches`). Submitting reserves one usage-ledger row per chunk under the daily call cap (two batches cannot both pass it). The job waits as `retry` with `batch_pending` and is checked every minute for up to a day; after a restart the worker resumes waiting batches at start and then hourly with `MEMORY_WORKER_TOKEN` (it needs `write:memory_candidates` and `read:memory_candidates` in the job's space; without them the job waits for its owner), and the owner's next `GET` of the job (or its run route) also resumes the checks. Cancelling the job closes its reserved rows. Each answer settles its reserved row and becomes review candidates only; turning the setting off drops a waiting batch and the job goes on per chunk. Off by default |
| `MEMORY_FILE_MAX_BYTES` | Largest uploaded file for memory extraction and knowledge uploads, in bytes (default 100 MiB, the same as one whole default batch; at most 200 MiB). The JSON request may be that much in base64 plus 64 KiB, and the server holds such a request and its decoded file in memory at once, so set it lower on a small server. The multipart batch route reads one file at a time. A large upload may take longer than the 15 seconds another request body has, as long as its bytes keep coming at 16 KB a second or more on average; one that stops for 15 seconds is answered `408 upload_timeout`. A request body over 1 MiB is read only for a token the server knows, 16 at a time and 8 per token; the next one waits 3 seconds and is then answered `503 too_many_large_requests` with `Retry-After`. One that is still arriving after 15 seconds makes room for the others: it goes on beside the 16 when fewer than 4 such slow ones run, 2 per token. Otherwise it pauses until one of them is done, together with at most 12 others, 6 per token, for up to 4 minutes, or less when the rest would then come too late for 16 KB a second over the whole upload. When that is over it ends with the same `503`, before anything of it is stored, so send large files one after another over a slow connection |
| `MEMORY_FILE_BATCH_MAX_FILES`, `MEMORY_FILE_BATCH_MAX_BYTES` | Limits of one `POST /v1/files/memories/batch` request: files (default 10, at most 100) and their bytes together (default 100 MiB, at most 1 GiB). Files are read one at a time, so memory stays near one file. The files before a limit are stored and keep their results; each file after it is reported with `payload_too_large`. The same holds when a slow batch gets no room to go on (see above): the file that was cut off is reported with `too_many_large_requests` and nothing after it was read, so send those again |
| `MEMORY_FILE_PARSERS`, `MEMORY_FILE_PARSER_ALLOWLIST` | Comma-separated reader order used when a request names none (default `builtin,converter,vision,transcribe` plus configured external readers), and the readers a request may name in `parsers` (default all configured). A reader that cannot read a file hands it to the next; a limit, a refusal or the model budget stops the chain |
| `MEMORY_FILE_PARSER_JOB_URL` | Optional external reading service (reader `upload_job`) using the upload-and-poll protocol: `POST {url}/upload` (multipart `file`), `GET {url}/{id}` until done, `GET {url}/{id}?expand=markdown_full`. Key in `MEMORY_FILE_PARSER_JOB_API_KEY` |
| `MEMORY_FILE_PARSER_PRESIGNED_URL` | Optional external reading service (reader `presigned_job`) using the presigned-upload protocol under `{url}/org/{MEMORY_FILE_PARSER_PRESIGNED_ORG}`; token in `MEMORY_FILE_PARSER_PRESIGNED_TOKEN`. Each file needs a `transfer:model_input` decision for destination `external:file_parser`; the file name never leaves the server, a file holding a secret or a private part is never sent, and the upload address the service returns may not be a private address unless the service URL itself is on a private network |
| `MEMORY_FILE_BUNDLE_MAX_BYTES` | Largest attachment a space bundle carries (default `MEMORY_FILE_MAX_BYTES`, at most 200 MiB). Larger attachments are left out and counted as `too_large` in the bundle's `skipped` list |
| `MEMORY_FILE_KEEP_ORIGINALS` | `1` keeps each file uploaded for memory extraction as an attachment of its evidence (needs `MEMORY_BLOB_DIRECTORY` or object storage). Recall lists them with `include: ["attachments"]`, reflect with `include: {"attachments": true}`; download is `GET /v1/sources/{id}/artifacts/{artifact_id}`, under the name the file was uploaded with. Off by default. Files from agents and files whose text had private or secret parts removed are not kept |
| `MEMORY_TRANSCRIBE_ENDPOINT` | Optional speech-to-text URL (https, or http on loopback) that takes multipart `file` + `model` and answers `{"text": ...}`, the common `/audio/transcriptions` protocol. Set `MEMORY_TRANSCRIBE_MODEL` and, if needed, `MEMORY_TRANSCRIBE_API_KEY`. Uploaded mp3/wav/m4a/ogg/webm/flac files (at most `MEMORY_FILE_MAX_BYTES`) are then transcribed for memory extraction; without it they get 415 |
| `MEMORY_SESSION_ARCHIVE_KEY` | 32-byte hex key that encrypts archived session transcripts |
| `MEMORY_KEK` | Base64 32-byte key-encryption key for [encrypted spaces](#encrypted-spaces). Unset: a key derived (HKDF-SHA256, label `arkism/space-kek/v1`) from `MEMORY_SESSION_ARCHIVE_KEY` is used, and with neither set no space can turn encryption on |
| `MEMORY_KEK_PREVIOUS` | Base64 32-byte key-encryption key used before `MEMORY_KEK`. Kept only while `memoryd --rewrap-keys` moves every space key to `MEMORY_KEK`; needs `MEMORY_KEK` |

Values the `arkism` tools read:

| Name | Default | Meaning |
|---|---|---|
| `ARKISM_URL` | `http://127.0.0.1:8091` | Arkism API address |
| `ARKISM_TOKEN_FILE` | `/srv/arkism/config/owner.token` | Token file the tools use |
| `ARKISM_CONFIG` | `/srv/arkism/config/client.env` | Optional client settings file the tools read `ARKISM_URL`, `ARKISM_TOKEN_FILE` and the server-side capture model settings (`ARKISM_CAPTURE_MODEL`, `ARKISM_REFLECT_MODEL`, `ARKISM_REVIEW_*` except the key itself) from when those are not set in the environment |
| `ARKISM_WORKSPACE`, `ARKISM_PROJECT`, `ARKISM_USER` | `default`, `default`, `management:owner` | Scope the tools read and write. Skills are searched and routed in exactly this scope (workspace, project, user, agent): there is no inheritance between a project-level scope (empty user) and a user scope inside it, in either direction. `arkism import-skills` writes to user `management:owner` by default (`--user`), the router's default, so the router finds what it imports; a skill imported through the API at project level (`user_id` empty) is not routed to a router running with `ARKISM_USER=management:owner`. Import it into the scope the router uses, or run that router with an empty `ARKISM_USER`. A non-empty `ARKISM_USER` must be the token's own principal ID or a user it may act for (`memory-principal --users`, see [principal tokens](principal-tokens.md#user-scopes)); otherwise every call answers 403. |
| `ARKISM_SKILLS_ROOT` | `~/skills` | Shared skill folder (`SKILL.md` files) |
| `ARKISM_DATA_DIR` | `~/.local/share/arkism` | Skill catalog data. Keep it out of Git |
| `ARKISM_GIT_ORG` | none | GitHub user or organization the desktop TOOLS › 저장소 screen shows. The app runs `arkism git` over SSH, which does not load a systemd `EnvironmentFile`, so set it in the SSH user's shell (for example an `export` at the top of `~/.bashrc`). Unset, the screen reports `git_org_unset` |
| `ARKISM_SKILLS_REPO`, `ARKISM_SKILLS_REPO_BRANCH`, `ARKISM_SKILLS_REPO_DIR`, `ARKISM_GIT_WEBHOOK_SECRET`, `ARKISM_SKILLS_GITOPS_DRAFTS` | none, `main`, `skills`, none, unset | Skills in Git. `ARKISM_SKILLS_REPO` is `owner/name` on GitHub (gh's own login, no token is stored) or a local repository folder; unset, everything below is off. `arkism skill-gitops push` exports each drafted skill version (`GET /v1/skill-gitops/drafts`: candidates from lessons or the dream; with `ARKISM_SKILLS_GITOPS_DRAFTS=all` also those the dream activated) to a new branch `arkism/skill-<name>-<UTC time>` and opens a pull request describing its source and evidence; the pull request is recorded on the version, so a version never gets two. `arkism skill-gitops pull` fetches the branch and imports the changed `SKILL.md` folders under the directory with the `sync-skills` import: merging is the approval, so they become active with approver `git merge <sha>` (`POST /v1/skill-gitops/apply`, audited, reversible by rollback). A skill with a secret or a `requires` cycle is reported, not activated; a deleted folder retires its skill (availability switch restores it). The desktop app runs push every ten minutes and pull every minute; pull fetches only when the server's `POST /v1/webhooks/git` (GitHub push webhook, HMAC `X-Hub-Signature-256` with `ARKISM_GIT_WEBHOOK_SECRET` set on the server) queued a push, or every ten minutes |
| `ARKISM_SESSION_PROCESSOR` | unset (off) | `1` switches the capture hooks to session-processor mode: finished sessions are summarized by the harness models and memory candidates are proposed automatically. Needs `ARKISM_HARNESS_TOKEN_FILE` |
| `ARKISM_REVIEW_MODEL` | `haiku` | Claude CLI model (alias or full id) of the AI reviewer (`arkism capture review` / `drain`), which rates each memory candidate's risk and spots duplicates. With nothing set, Claude Sonnet (`sonnet`) answers a batch the default could not; a 설정 › 역할별 모델 반성·검토 pick also runs the review and falls back to Sonnet; a value set here runs alone. The desktop app sets it only when 반성·검토 is not at its default |
| `ARKISM_REVIEW_TIERS` | `rules,llm` | Which tiers the AI reviewer runs. `rules,clef,llm` asks the server's decision engine before the model. See [Review cost tiers](#review-cost-tiers) |
| `ARKISM_REVIEW_CLEF_MIN` | `0.9` | Probability every decision-engine answer needs before the reviewer takes its call (0.5 to 1) |
| `ARKISM_REVIEW_PROVIDER`, `ARKISM_REVIEW_PROTOCOL`, `ARKISM_REVIEW_BASE_URL`, `ARKISM_REVIEW_API_KEY`, `ARKISM_REVIEW_API_KEY_FILE`, `ARKISM_REVIEW_FALLBACK_MODEL` | CLI, chat completions, none, none, none, `sonnet` | `openai-compatible` runs the reviewer's model (`ARKISM_REVIEW_MODEL`, default `qwen3.8-flash` there) on an OpenAI-compatible endpoint instead of an agent CLI; `ARKISM_REVIEW_PROTOCOL=responses` speaks the Responses protocol (`POST {base}/responses`) instead of chat completions, any other value than empty, `chat` or `responses` fails each call with `review_api_bad_protocol`. The key comes from the variable, the key file, or a key stored in 설정 › 에이전트 with the same base URL. Every call sends `User-Agent: arkism/<version>` and an `x-opencode-session` id (a hash of the captured session's id, never the id itself). When the endpoint fails or answers outside the schema, `ARKISM_REVIEW_FALLBACK_MODEL` answers through the claude CLI; set it empty for no fallback (a server without the CLI). When it is set, it also answers for memory extraction and reflection that run on the endpoint, so a used-up limit there does not hold new memories back; left unset, those two wait instead. The same endpoint runs memory extraction when `ARKISM_CAPTURE_MODEL` is `openai-compatible:<model>`, see [OpenCode Go](#opencode-go) |
| `ARKISM_HARNESS_TOKEN_FILE` | none | Service token the session processor captures with, so automated capture never runs as the owner |
| `ARKISM_MEMORY_OUTCOME_SPOOL` | unset (off) | Directory for memory outcome receipts. See [Memory outcome spool](#memory-outcome-spool) |

### Encrypted spaces

A person can set `encryption: "on"` in a new, empty space's settings
(`PUT`/`PATCH /v1/spaces/{workspace}/{project}/config`). The server then makes a
random 32-byte data key for the space, wraps it with AES-256-GCM under the
key-encryption key (`MEMORY_KEK`, else the key derived from
`MEMORY_SESSION_ARCHIVE_KEY`) and keeps it in `namespace_keys`. From then on the
body of every memory, candidate, source, observation, reflection and work
checkpoint (handoff summary, decisions, open issues and the rest of the packet)
is stored as AES-256-GCM ciphertext under that key, bound to the record id. Only
an authorized read through the service opens it.

Rules and limits of v1:

- Only people can turn it on; agents, templates and imported bundles cannot. A
  space that already holds such rows answers 409: create a new space instead.
  Turning it off is refused.
- Keyword search (exact and full-text) is off in an encrypted space; recall uses
  the vector lane, so the space needs an embedder. Embeddings are computed from
  the plaintext before sealing and stored as usual: **a vector leaks some of
  what its text is about.** Ids, scope, kinds, statuses, dates, tags, trust,
  content hashes and the names of extracted entities in the entity graph are
  not encrypted either.
- Retrieval traces of an encrypted space keep no query text (`query_withheld`).
- Losing the key-encryption key loses the space's content. A backup holds the
  ciphertext and the wrapped keys; restore it with the same `MEMORY_KEK` (or the
  same `MEMORY_SESSION_ARCHIVE_KEY` when it is derived). The desktop app's
  backups carry the archive key, so they restore on their own.
- To rotate the key-encryption key:
  1. Set the new key (`openssl rand -base64 32`) as `MEMORY_KEK` and the old
     one as `MEMORY_KEK_PREVIOUS` for the API and the worker, and restart both.
     If `MEMORY_KEK` was unset until now, the old key is the derived one: keep
     `MEMORY_SESSION_ARCHIVE_KEY` and leave `MEMORY_KEK_PREVIOUS` out. In Docker
     both keys go into `deploy/docker/server.env`, and
     `docker compose -f deploy/docker/compose.yaml up -d` restarts the two.
  2. Run `memoryd --rewrap-keys` with the same keys and `MEMORY_DATABASE_URL` on
     the `arkism_init` connection. In Docker that is
     `docker compose -f deploy/docker/compose.yaml run --rm --no-deps api memoryd --rewrap-keys`.
     The server's own role, `arkism_app`, cannot see the keys and is refused.
     Every encrypted space must be counted under `rewrapped` or `current`, and
     `failed` must be 0.
  3. Remove `MEMORY_KEK_PREVIOUS`, restart the API and the worker, and open an
     encrypted space. Destroy the old key only after that, and keep it as long
     as you keep a backup made before the rotation: that backup opens only with
     the old key.

  Only the wrapped data keys change; the records are not rewritten.
- A write that races with turning encryption on cannot leave a plaintext row:
  both run in serializable transactions that read what the other writes, so one
  of them is retried. The write is then sealed (or refused, see below), or
  turning encryption on answers 409 because the space is no longer empty.
- Every `memoryd` process (API and worker) must hold the same key. A process
  started without one can neither read an encrypted space nor write to it: such
  writes answer 503 naming the missing `MEMORY_KEK`. Plain spaces work as
  before; on a schema without `namespace_keys`, or a role without access to it,
  the process treats every space as plain.

### Memory outcome spool

With `ARKISM_SESSION_PROCESSOR=1` and `ARKISM_MEMORY_OUTCOME_SPOOL=/srv/arkism/state/outcome-spool`
set for the capture hooks (and for `arkism-crew serve`, whose finished runs become traces the same way),
every recall writes the exact memory versions it delivered to a per-session ledger under the capture state
directory. Once a session has been idle for 30 minutes the next `arkism capture reflect` turns the ledger
into execution traces on the server and drops a receipt into the spool. The ledger and the receipts hold
references only (memory id, revision, scope), never memory text or transcript lines, so the spool adds no
new personal data to disk.

The spool stays off by default for two reasons that are about the install, not privacy:

- Nothing drains it on its own. `arkism capture outcomes --spool DIR --config FILE --evaluator-token-file F --producer-token-file G`
  consumes the receipts once per call and needs a second service credential plus a checker configuration;
  the repository ships no unit or timer for it. A spool nobody drains only grows.
- It is a side effect of the session processor, which is itself opt-in because it sends session text to
  the harness models.

Turn it on when you run the processor and want outcome evidence: add the two variables above to
`/srv/arkism/config/arkism.env` (the file the hook wrapper loads), create the directory with mode `0700`
for the hook user, and schedule `arkism capture outcomes` (a systemd timer or cron entry, daily is enough)
with the same `--spool` directory. `arkism capture reflect` reports `session_trace_recorded`,
`session_trace_pending` and `session_trace_dropped` in its metrics so you can see the ledger moving.

## Upgrade to the memory review features

This release adds observations, topic summaries, rules, answers from memory,
names, causal links, file extraction, webhooks, space bundles and the memory
wiki. What a person approves and how is described in
[reviewing model-written content](model-written-review.md).

1. **Migration.** Back up, stop the API and worker, and run the new binary's
   `memoryd --init-db` as `arkism_init` ([database migrations](database-migrations.md)).
   It applies `0006_named_entities`.
2. **Server model.** Answers (`/v1/reflect`), observation runs, topic summary
   refreshes, causal link proposals, file extraction, text extraction preview
   and model name extraction call the server model. Configure it on the API:

   | Name | Meaning |
   |---|---|
   | `SKILL_LLM_ENDPOINT_URL`, `SKILL_LLM_API_KEY`, `SKILL_LLM_MODEL` | Chat model the server calls |
   | `SKILL_LLM_API_KEY_FILE` | A file (mode `0600`, or a container secret) holding the key instead of `SKILL_LLM_API_KEY`. Setting both, or a missing, empty or multi-line file, stops startup |
   | `SKILL_LLM_PROTOCOL` | Empty for the common chat-completions protocol, `messages` for the messages protocol, `responses` for the responses protocol (see [Model providers](#model-providers)). Any other value stops startup |
   | `SKILL_LLM_BASE_URL` | Base URL instead of `SKILL_LLM_ENDPOINT_URL` (for example `https://api.example.com/v1`); the protocol's path (`/chat/completions`, `/messages`, `/responses`) is added. Setting both stops startup |
   | `SKILL_LLM_PRESET` | `local`, `runner`, `proxy` or `gateway`: a known kind of server, so no endpoint is needed (see [Server model presets](#server-model-presets)). Unset by default |
   | `ARKISM_WIKI` | `on` turns the server model on for the features above. Off by default; file extraction and the text extraction preview call the configured model without it (image, scanned PDF and batch extraction still need it) |
   | `ARKISM_LLM_TRACE_CONTENT` | `1` keeps redacted prompt text in model call traces. Off by default |
   | `ARKISM_AUDIT_BODIES` | `1` keeps the first 4 KiB of each JSON request body, redacted, on its audit events, and the response status and first 4 KiB of a JSON response in a `response:<action>` follow-up event (see [Audit events](#audit-events)). Off by default |

   Without it these routes answer `503 model_not_configured`; everything else
   keeps working. Calls are recorded in the usage ledger. Answers have a daily
   cap of their own (100); the other calls of a space share
   `MEMORY_MODEL_DAILY_LIMIT` (40 a day unless you set it).
3. **Optional settings.**

   | Name | Meaning |
   |---|---|
   | `MEMORY_WEBHOOK_KEY` | 32-byte hex key that seals webhook signing secrets and extra headers. Unset: a key derived (HKDF-SHA256, label `arkism/webhook-key/v1`) from `MEMORY_SESSION_ARCHIVE_KEY` is used, which the desktop app and the Docker image already set; with neither, webhooks cannot be created. Set later, it seals what is saved from then on and the derived key still opens the rest. The API and the worker need the same value; an invalid one stops startup |
   | `ARKISM_WEBHOOK_ALLOW_PRIVATE` | `1` lets webhooks reach loopback and private addresses (development only). Link-local and metadata addresses stay refused |
   | `ARKISM_URL_ALLOW_PRIVATE` | `1` lets URL import (`POST /v1/files/memories/url`) fetch loopback and private addresses (development only). Link-local and metadata addresses stay refused |
   | `MEMORY_CONNECTOR_KEY` | 32-byte hex key that seals connector OAuth grants. Unset, derived and changed later the same way as `MEMORY_WEBHOOK_KEY` (label `arkism/connector-key/v1`); an invalid one stops startup (see [Connectors](connectors.md)) |
   | `ARKISM_CONNECTOR_REDIRECT_URL` | The OAuth callback every connector app registers, ending in `/v1/connectors/oauth/callback` |
   | `ARKISM_GOOGLE_CLIENT_ID`, `ARKISM_GOOGLE_CLIENT_SECRET`, `ARKISM_NOTION_CLIENT_ID`, `ARKISM_NOTION_CLIENT_SECRET` | The OAuth clients of the connector apps you created. A provider without its client stays unavailable |
   | `MEMORY_CONNECTOR_SYNC` | `on` lets the worker run connectors whose owner turned their schedule on. It looks for due ones every five minutes; a large sync goes on in short turns between the worker's other jobs. Off by default |
   | `ARKISM_RERANK_URL`, `ARKISM_RERANK_TIMEOUT` | Base URL of a `POST /rerank` service and its timeout (Go duration, at most `1m`). On error or timeout recall keeps the fused order |
   | `ARKISM_RERANK_MODEL`, `ARKISM_RERANK_API_KEY` | Model name and bearer key of a hosted rerank API. Setting the model switches to the hosted request shape (see [Model providers](#model-providers)) |
   | `ARKISM_RERANK_PROTOCOL` | Empty, `passages` or `records`: two other hosted rerank shapes. With either, `ARKISM_RERANK_URL` is the full endpoint and `ARKISM_RERANK_MODEL` is required. Any other value stops startup |
   | `ARKISM_RERANK_API_KEY_FILE` | File holding the rerank bearer key, read on every call instead of `ARKISM_RERANK_API_KEY`, so a short-lived access token can be rotated on disk without a restart |
   | `ARKISM_RERANK_LOCAL` | `1` without `ARKISM_RERANK_URL` turns on an in-process lexical (BM25) reranker; with it, the lexical reranker becomes the last stage of the fallback chain (upgrade note: before, a URL made this setting ignored). It sends nothing off the server, so it does not need `external:transfer`; it is weaker than a cross-encoder. Off by default, so an upgrade does not change recall order. Calls are filed in the usage ledger as provider `local`, model `lexical` |
   | `ARKISM_RERANK_FALLBACK_URL` (with `_MODEL`, `_PROTOCOL`, `_API_KEY`, `_API_KEY_FILE`) | A second rerank service, tried when the first fails or times out; it takes the same settings as the first and shares `ARKISM_RERANK_TIMEOUT`. Needs `ARKISM_RERANK_URL`. Unset by default. Each stage checks `external:transfer` on its own (a local stage needs none); when every stage fails, recall keeps the fused order. `explain` lists every stage tried with its outcome in `rerank_chain` |
   | `ARKISM_OTLP_ENDPOINT`, `ARKISM_OTLP_SERVICE_NAME`, `ARKISM_OTLP_SAMPLE_RATIO` | Request tracing (see [Tracing](#tracing)). Off by default |
   | `ARKISM_OTLP_METRICS_ENDPOINT`, `ARKISM_OTLP_METRICS_INTERVAL` | Metrics export (see [Metrics](#metrics)). Off by default |
   | `ARKISM_PROMETHEUS`, `ARKISM_PROMETHEUS_TOKEN` | `GET /metrics/prometheus` (see [Metrics](#metrics)). Off by default |
   | `ARKISM_LLM_TRACE_OPERATIONS`, `ARKISM_LLM_TRACE_EXCLUDE_OPERATIONS` | Which model call operations get a trace row (see [Model call traces](#model-call-traces)). Empty records all |
   | `MEMORY_AUDIT_RETENTION_DAYS` | Days access records (audit events) are kept by `memoryd --audit-expiry execute` (default `30`, `0` keeps them all). The Docker install and the desktop app run it once a day; on a server [installed by hand](#install-by-hand) turn on the timer of step 5, or the database keeps growing. The daily counts behind **Settings › 더 보기 (More) › 통계 (Statistics)** stay: how many memories people saved, discarded, edited, deleted and restored, and what happened automatically. They hold numbers only, no memory text, and cover everybody in the space without telling people apart. Changes to a saved memory and skill approvals are counted from the version that added the page on; earlier ones cannot be counted afterwards |
   | `ARKISM_LLM_TRACE_RETENTION_DAYS`, `ARKISM_RETRIEVAL_TRACE_RETENTION_DAYS` | Days model call traces, and search traces (they hold the search questions), are kept by the same command (default `30`, `0` keeps them all) |
   | `MEMORY_MODEL_BUDGET_POLICY` | One line of JSON with a spending limit for service principals in one space (see `ModelBudgetPolicy` in `internal/memory/model_budget.go`). Unset means no limit of this kind |
   | `MEMORY_PRICING_REVISION` | A label for your price list. Required as soon as `SKILL_LLM_INPUT_USD_PER_MILLION_TOKENS`, `SKILL_LLM_OUTPUT_USD_PER_MILLION_TOKENS` or `JEV_USD_PER_REQUEST` is set |
   | `ARKISM_RANK_SIGNAL` | `off` makes recall ranking ignore which memories were judged useful before |
   | `ARKISM_SKILL_JUDGE`, `ARKISM_MODEL_JUDGE` | Who picks the skill and the model when a space does not choose: `fixed` (rules, or the fixed model), `clef` or `jev`. Unset takes the first one that is set up |
   | `ARKISM_ROUTING_PICKER_URL`, `ARKISM_ROUTING_PICKER_MODEL`, `ARKISM_ROUTING_PICKER_KEY` | Your own chat model picks the model for each request instead. URL and model are both needed |
   | `MEMORY_AUDIT_EXPIRY_BATCH` | Rows one `memoryd --audit-expiry execute` delete statement removes, each in its own transaction (default `50000`, at most `500000`). The run has no overall time limit; an interrupted run resumes where it stopped when started again |
   | `ARKISM_RECALL_GRAPH` | `1` adds the relations-graph recall lane. Off by default |
   | `ARKISM_RECALL_LANE_WEIGHTS` | Server default fusion weight per recall lane, e.g. `graph=2,temporal=4` (lanes `exact keyword vector relation temporal graph causal semantic`, weights 0.25-8; entries it cannot read are skipped). A space's `recall_lane_weights` and a request's `lane_weights` lay over it. Unset keeps every lane at 1, so recall order does not change |
   | `ARKISM_SPACE_DEFAULT_TEMPLATE` | Path to a space template bundle (`POST /v1/spaces/{workspace}/{project}/export` with `template: true`). Every space inherits the settings it leaves empty from the template's config, the template's defense rules apply to every space, and `POST .../import` with `default_template: true` copies its directives (switched off) and mental model definitions into a space without settings. An unreadable file stops startup |
   | `ARKISM_SPACE_TEMPLATE_AUTO` | `1` applies the default template's directives and mental model definitions to a space by itself: when a person saves the space's first settings (their settings win), or on a person's first stored memory in a space without settings (the template's settings are stored too). The definitions arrive switched off (directives inactive, mental models on manual refresh) until a person turns them on in that space. Each space gets it once per server run; agent writes never apply it, since the definitions are human-only. Off by default. `GET /v1/spaces/template-schema?workspace_id=…&project_id=…` (`read:space_configs`) returns the JSON schema of a template bundle line |
   | `MEMORY_AUTO_DERIVE` | `on` lets the worker run observation, causal link and model name proposals by itself after approvals. Off by default, so an upgrade does not start spending the daily model calls. Needs the server model; results stay proposals for a person. This is the server default: a space's `auto_derive` setting (`PUT/PATCH /v1/spaces/{workspace}/{project}/config`, or the default template) overrides each field |
   | `ARKISM_EXTENSIONS_FILE` | Path to a JSON file of out-of-process extensions (see item 12). Unset means none. An unreadable file, a bad entry or an extension that does not answer `describe` stops startup |
   | `ARKISM_MCP_TOOLS` | Comma-separated MCP tool names the server allows in every space (a tool must also pass the space's `mcp_tools`). Empty allows every tool, and so does a list that names only `add_document`. Shown as `server_mcp_tools` in `GET /v1/spaces/{workspace}/{project}/config/effective`. A list that is not made of lower-case tool names stops startup; a name that no tool has is only reported in the log |
   | `ARKISM_EXT_DATA_MAX_KEYS`, `ARKISM_EXT_DATA_VALUE_BYTES` | Per-space limits of each extension's data store: keys (default 200, at most 5000) and one JSON value's size (default 4096 bytes, 64 to 262144). Keys × value size may not pass 16 MiB. A bad value stops startup |
   | `MEMORY_AUTO_DERIVE_THRESHOLD`, `MEMORY_AUTO_DERIVE_INTERVAL` | Approvals that start a run at once (1-1000, default `10`) and the longest wait after the first counted approval (Go duration, `1m` to `720h`, default `6h`) |
   | `MEMORY_DERIVE_SCHEDULE` | `on` lets the worker run mental-model triggers (`daily`, `cron`, `full_refresh_cron`, `on_change`, `after_consolidation`) and a space's `consolidation_schedule` without anyone calling consolidate. The schedule covers the space's shared memories and each person's own, not what an agent keeps for itself. One job per scope waits for the earliest due time; a model's `min_interval` (or the space's `mental_model_defaults.min_interval`) folds a burst of triggers into one refresh, and an attempt that wrote nothing waits an hour. Off by default, so an upgrade does not start spending the daily model calls. Results stay drafts and proposals for a person |

4. **Permissions.** Principals registered with `--actions '*'` (the examples
   above and the desktop app) need nothing. If you list actions, add these to the
   list you have; registering again replaces the whole list:

   | Principal | Actions to add |
   |---|---|
   | Owner (person) | `read:directives`, `write:directives`, `read:observations`, `write:observations`, `read:mental_models`, `write:mental_models`, `read:entities`, `write:entities`, `read:memory_relations`, `write:memory_relations`, `read:wiki_pages`, `write:wiki_pages`, `read:space_configs`, `write:space_configs`, `write:webhooks`, `read:jobs`, `transition:jobs`, `delete:jobs`, `ops:metrics`, `read:audit_events`, `generate:memory_candidates`, `delete:spaces` and `delete:memories` (deleting or clearing a space) |
   | Agent (MCP router) | `search:memories`, `generate:reflect`, `read:directives`, `read:observations`, `read:mental_models`, `read:entities`, `read:memory_relations`, `read:memory_candidates`, `read:wiki_pages`, and for the proposal tools `write:directives`, `write:mental_models`, `write:maintenance_proposals`, `read:jobs`, `transition:jobs`, `read:knowledge_sources`, `read:knowledge_documents`; `add_document` also needs `write:memory_candidates`, `generate:memory_candidates` and `external:transfer` |
   | Service that runs model jobs | the job's write action (`write:observations`, `write:mental_models`, `write:memory_relations`, `write:entities`, `generate:entities`, `generate:wiki_pages`) plus `search:memories` and `context:read` |
   | Worker (`MEMORY_WORKER_TOKEN`), only with `MEMORY_AUTO_DERIVE=on` or `MEMORY_DERIVE_SCHEDULE=on` | `write:observations`, `write:mental_models`, `write:memory_relations`, `write:entities`, `generate:entities`, `search:memories`, `read:memories`, `context:read`, `external:transfer`. Without them a run ends as `denied`; a scheduled run names the missing action (job outcome `denied:<action>`, and a warning in the worker log) and waits an hour |
   | Worker (`MEMORY_WORKER_TOKEN`), only with `ARKISM_WIKI=on` | `write:wiki_pages`, `generate:wiki_pages`, `search:memories`, `context:read` and `external:transfer` in every space where people ask for wiki pages. Where it may not write them, the build waits, the worker log says so, and it looks again after an hour; a person can still run the build with `POST /v1/wiki/jobs/{id}/run` |
   | Worker (`MEMORY_WORKER_TOKEN`), only with `MEMORY_EXTRACT_BATCH=1` | `write:memory_candidates`, `read:memory_candidates` in every space whose extraction batches it should resume after a restart. Candidates it reads from a batch are filed under the worker's name and still wait for a person's review |

   Anything that sends memory text to the server model or out of the server
   also needs `external:transfer`. The audit log names the destination:
   `external:wiki-llm` for server model calls and `external:space_bundle` for a
   space export. These are destinations, not actions you grant.
5. **Delta refresh of topic summaries (optional).** A mental model with
   `refresh.strategy: "delta"` sends the server model only the approved summary,
   the records it cites and the recalled records changed since the approval,
   instead of the whole recall. Every record sent passes the transfer check again;
   if a cited record no longer stands or may not leave the server, the refresh
   falls back to a full rewrite and the approved text is not sent. With nothing
   new the refresh answers `404`. The draft still waits for a person. Existing
   models keep `full`.
6. **Images, scanned PDFs and audio in file extraction (optional).**
   `MEMORY_FILE_VISION=1` and `MEMORY_TRANSCRIBE_*` are off by default because
   each file is a model call. The raw file leaves the server only after a
   `transfer:model_input` decision for destination `external:wiki-llm`
   (images) or `external:transcription` (audio); grant it with
   `external:transfer` like other model input. The calls count against the
   daily model call cap and appear in usage as `wiki_file_vision` and
   `wiki_file_transcribe`. What the model returns goes through the same
   privacy filters and becomes review candidates only. A `dry_run` upload
   never calls these models; it answers with the skip reason `dry_run_media`.
   Knowledge uploads now read images and audio the same way, and an upload may
   send text with images in place (`blocks`). External reading services
   (`MEMORY_FILE_PARSER_*`) are off until set, and each file sent to one needs
   a `transfer:model_input` decision for `external:file_parser`. The per-file
   limit (`MEMORY_FILE_MAX_BYTES`) and the scanned-PDF page bound
   (`MEMORY_FILE_VISION_MAX_PAGES`) keep their old defaults.
7. **File extraction jobs and documents.** Cancel a running extraction with
   `POST /v1/operations/{id}/cancel`. Operator retry is refused; the uploader
   resumes a failed job with `POST /v1/files/memories/jobs/{id}/run`.
   `GET /v1/files/memories/documents` lists extraction documents.
   `PATCH /v1/files/memories/documents/{id}` (people only) edits a document's
   tags and passes the edit to its waiting candidates and, one audited
   revision each, to the memories its approved candidates became. Observation
   scopes (the space's `consolidation` block) are cut from memory tags, so the
   edit also moves those memories to the matching scopes on the next run.
   `POST /v1/files/memories/documents/{id}/reprocess` (the uploader) reads a
   finished document again from its stored evidence; it spends model calls
   like an upload and only creates candidates.
   When a document is uploaded again or its text is edited, a fact it already
   gave does not come back for review, whether it was approved, rejected or
   still waits. A reprocess offers a rejected or deleted fact once more.
   The same text under another file name or document id is accepted as its own
   document; facts the other document already gave are not made again
   (`merged:duplicate_claim` in `skipped`).
   `DELETE /v1/files/memories/documents/{id}` (people only) removes a document
   and its upload jobs, rejects the waiting candidates of all its versions
   (audited) and leaves
   approved memories and their evidence in place. An agent's document list
   shows only the documents it uploaded.
   The list takes `from` and `to` (RFC 3339) to keep documents first added
   in that period; `time_field=updated` bounds when a document last changed
   instead (a new upload or reprocess of it, a text or tag edit). `GET /v1/files/memories/documents/{id}/text` (people only)
   shows a document's text; `PUT` on the same path (the uploader) replaces it
   and extracts only the chunks that changed, spending model calls like an
   upload and only creating candidates. `POST /v1/files/memories/documents/export`
   (people with the space export permission) zips up to 200 picked documents
   (8 MiB at most) and `POST /v1/files/memories/documents/import` restores such
   a zip without a model call. A space export takes `document_ids` to carry
   only some documents, and an import's `document_conflict` (zip import:
   `conflict`) says what a document of the same name does: `replace` (the
   default, as before), `skip`, or `new_id` (keep both).
8. **Object storage for attached files (optional).** With `MEMORY_BLOB_S3_*`,
   `MEMORY_BLOB_SHAREDKEY_*` or `MEMORY_BLOB_SERVICE_ACCOUNT_*` set, attached files live in the bucket, not in
   `MEMORY_BLOB_DIRECTORY`. The server backup does not copy the bucket; with the
   same settings in its environment it lists each object's digest and size, and
   `memoryd --adopt-restored-blobs` now runs with object storage on: it checks
   every listed object is present at its size and uploads the files the bundle
   carried. Back the bucket up yourself
   (bucket versioning or a scheduled copy) at least as often as the database
   backup, and restore it to the same time as the database, into a bucket of
   its own: two servers must never use the same one. Switch storage
   only on an empty blob folder: blob garbage collection stops with an error
   while digest files are still in the folder.
9. **Model rerank (optional, off by default).** A search or context build
   that sends `"rerank": "model"`, or any search in a space whose config sets
   `rerank_model: true`, lets the server model reorder the top 20 results.
   `"rerank": false` still turns every reranker off. Each call spends the
   server model under operation `recall_rerank` (usage ledger and
   `GET /v1/llm-requests`), at most 200 calls per project a day. The caller
   needs `generate:recall_rerank`, and only memories cleared for
   `external:wiki-llm` (classified, not private or restricted, sources
   classified) are
   sent. When anything fails the order stays as it was, and
   `explain.model_rerank` names why. Search, context build and the MCP
   `recall` tool now accept the `rerank` string `"model"` as well as a boolean.
10. **Time words in more languages.** Recall now reads time words ("yesterday",
   "3 months ago", "fin octobre", "Ekim'de") from per-language tables, plus
   ISO weeks (`2026-W44`) and a year alone (`2025년`). Numeric dates with dots
   or dashes are read day first: `03-04-2026` is 3 April, never March 4.
   Dates with slashes are not read, since both orders are common there.
   Korean and English questions can also name the last N days, weeks, months or
   years ("지난 3개월", "past 7 days"), a few days ago ("며칠 전", "엊그제"), what is
   ahead ("다음 주", "tomorrow"), quarters and half-years ("Q3", "작년 하반기"),
   seasons ("last summer", "내년 여름") and a range ("10월부터 11월까지", "from
   October to November").
   A Korean or English question about a whole period ("어제 뭐 했지", "summarize
   last week") lists it, newest first. A question about something in a period
   ("이번 주 배포") only gets that period's memories about it: the ones with its
   words first, then the ones close in meaning. A period the request sets itself
   (`temporal_window`) still lists everything in it.
11. **Recall tuning (all optional; defaults keep the old order).**
    - `lane_weights` on a search, the space setting `recall_lane_weights` and
      `ARKISM_RECALL_LANE_WEIGHTS` weigh lanes in fusion; `explain.lane_weights`
      shows the weights used.
    - `temporal_window {from, to}` ranks memories in that span higher instead of
      time words from the query. It never filters. A period, from the query
      or from `temporal_window`, only raises scores; the two best-ranked
      memories of the period stay in the result (at most half of it) even
      when reranking would cut them. Use `created_from`/`created_to` to filter.
    - `min_scores {semantic, keyword, reranker, final}` set per-stage floors;
      `rerank_options {prune, dedup}` let the model rerank drop off-topic or
      repeated snippets in the same model call (no extra call), and the
      space's recall decision engine (`decision_models.recall`, opt-in) do the
      same in its own call.
      `explain.dropped` counts what each stage removed.
    - The space lane `lanes.semantic` (off by default) adds memories whose
      stored embedding is a near neighbour of a top hit.
    - Tag filters: `tag_groups` tests now nest `and`/`or`/`not` (5 levels, 64
      tests in all), a leaf with `resolve: "fuzzy"` also matches the space's
      tags spelled alike, and reflect accepts `tags_match` and `tag_groups`.
      A `meta` test compares a stored metadata value instead of naming tags:
      `{"meta": {"key": "priority", "op": "gte", "value": "5"}}` with `op` one
      of `eq` (default), `ne`, `in`, `gt`, `gte`, `lt`, `lte`, `contains`,
      `exists`. Range ops compare as numbers when `value` is a decimal and as
      text otherwise (ISO dates order correctly). It nests under `and`/`or`/`not`
      like any other test.
    - `include` gains `source_facts` (an observation's source memories, default
      4096 tokens), and `include_options` sets token budgets: `sources` allows
      longer excerpts, `entities` adds approved summaries and observations
      (needs `read:observations`).
    - Time words for about 380 more CLDR locales (month names with a day or
      year, yesterday/last week words, "N days ago", last/this weekday) are read
      after the hand-tuned languages, which still decide first. A month name a
      hand-tuned language also uses now reads there too when it names the same
      month ("enero 15, 2026" in Tagalog). Month names with a case ending
      and numbers with a suffix read too when a year or a suffixed day is next
      to them ("2026ko urtarrilaren 15a", "2026. gada 15. janvārī").
    - Slash dates: `15/01/2026` and `01/15/2026` read the only way they can;
      `03/04/2026` reads in the CLDR short date order of the request's
      `locale` body field (for callers such as the MCP `recall` tool that
      cannot set headers), else of its `Accept-Language` (en-GB day first,
      en-US month first), else of the
      query's language when all its CLDR locales agree (German, French), and
      is not read at all otherwise (English or Spanish without a region).
    - "Last weekend" and "this weekend" (Saturday and Sunday of the previous
      or current Monday-first week) in every hand-tuned language. CLDR has no
      weekend term, so the CLDR-only locales do not read weekend words.
12. **Agent proposal tools.** Agents can now propose directives, mental
    models and invalidations, list and cancel their own jobs, and read
    documents. What an agent creates stays `proposed` until a person saves or
    decides it; open proposals are capped at 20 per scope and kind. Agent file
    uploads (`add_document`) spend the daily model calls, so they are off
    until a person lists `add_document` in the space's `mcp_tools`
    (`PATCH /v1/spaces/{workspace}/{project}/config`). `mcp_tools` is an
    allowlist, but a list that names only `add_document` turns uploads on and
    leaves every other tool on; any other name in it limits agents to the
    tools listed. Space bundle import is
    now refused for non-human principals.
13. **Entity names, labels and graph filters.** Extraction now compares a new
    name with the space's entities by trigram similarity. With the new space
    setting `entity_resolution` at its default `propose`, a similar name still
    becomes its own entity and carries `similar` merge proposals that only
    people see (`GET /v1/entities?similar=true`); merge with
    `POST /v1/entities/{id}/merge` or close them with `PATCH` `dismiss_similar`.
    `similar` also links names that differ only in case, punctuation or word
    order; `exact` turns the comparison off. No model is called for this.
    `entity_labels` gives a space a classification schema (groups of
    `value`, `multi-values`, `text` or `multi-text` labels); labels become
    entities of type `label` named `key:value`, and groups with `tag: true`
    copy stated labels into the candidate's tags. Captures and candidates
    accept `entities` [{name, type}] that are applied as written when the
    memory is approved. `entities_allow_free_form: false` keeps only labels,
    and `entity_free_types: true` allows types outside the built-in list; both
    are off the defaults only when set. The entity graph accepts `tags`,
    `tags_match`, `tag_groups` and `min_count`. No migration is needed.
14. **Text ingest and extraction settings.** `POST /v1/memories/ingest` takes
    1-16 text items (context, timestamp, tags, metadata, entities, strategy,
    `document_id`, `update_mode` replace or append) and turns them into review
    candidates through the same extraction as file uploads; `async: true`
    queues every item as a job. Each item reports its own `status` (`failed`
    with `error`, and `job_id` when its text was stored); a failed item never
    undoes earlier ones. Items may send ordered `blocks` (text and png/jpeg/webp
    images) instead of `content`; images are read by the server model only with
    `MEMORY_FILE_VISION=1`. Agents may call it only where the space lists
    `add_document` in `mcp_tools`, as for uploads. New space settings, all
    inherited and off or unchanged by default: `extraction_mode: "chunks"`
    (each chunk of at most 1000 characters becomes a candidate, no model
    call), `extraction_mission` (sent apart from `extraction_instructions`),
    `extraction_chunk_size` (500-12000, default 6000), named
    `extraction_strategies` with `extraction_default_strategy`, and
    `default_timezone` (relative dates of extracted text and time words in a
    search are read in it; when unset, in the server's `TZ`, else Asia/Seoul). `extract_causal: true` is opt-in because
    the model returns more: causes between claims of one chunk become causal
    link candidates, reviewable after a person approved both claims. Extracted
    claims now show `fact_type` (`experience` for kind `episodic`, else
    `world`). `POST /v1/extract/preview` accepts `strategy`, `overrides`,
    `context`, `timestamp`, and `prompt_only` (renders the prompt, no model
    call); `text` is optional with `prompt_only`. Capture claims and the MCP
    `remember` tool accept `tags` (no `:`), `metadata` (stored as
    `meta:<key>=<value>`) and `entities` (names stated on the candidate, linked
    on approval). Jobs queued before this upgrade run with the space's current
    settings.
15. **Extensions without rebuilding (optional, off by default).**
    `ARKISM_EXTENSIONS_FILE` lists programs as
    `{"extensions":[{"name":"house","command":["/opt/house/bin/ext"],"env":{},"timeout":"2s","fail":"closed"},{"name":"corp","url":"https://ext.example.com/rpc","token_file":"/etc/arkism/corp.token"}]}`.
    A `command` (absolute path) is started once and spoken to over
    stdin/stdout, one JSON-RPC 2.0 message per line, with only `PATH` and the
    listed `env` (a name containing KEY, TOKEN, SECRET, PASS, AUTH, DATABASE or
    CREDENTIAL is refused unless `secret_env` also lists it). It runs in its
    own process group, which is stopped when a call fails or times out and
    when the daemon shuts down; answers over 1 MiB are refused. A `url` gets one JSON-RPC
    POST per call (https, or loopback http with `"allow_private": true`) with
    the bearer token read from `token_file`. Arkism calls `describe` at start,
    then `operation` before and after capture, recall, reflect, consolidate and
    mental model refresh and update (`before` can refuse, `after` only
    observes; results are sent only with `"send_results": true`), `tenant` for
    each authorized action (answers cached 30 seconds), `route` and `tool`.
    An extension whose `describe` answers `"llm_request": true` is asked
    `llm_request` before every server-side model call with `{scope, operation,
    kind, provider, model, prompt_chars, prompt_sha256, rewritable}` (never the
    prompt) and answers `{allow, model?}`: a refusal means the call is not made
    and the feature takes its fallback; a `model` moves a chat call (`rewritable`
    true: kinds complete, image, analyze, draft, route) to that model on the
    same endpoint and is ignored for other kinds. `"model_call": true` hears
    `model_call` after each call with `{call, result}` (ok, error code, model,
    input, output and cached tokens, latency); it only observes. Both run in
    the caller's request or job, so keep them fast.
    Each call has `timeout` (default 2s, at most 30s), counted from when it is
    sent; on failure `fail:"closed"` (the default) refuses and `fail:"open"`
    lets operations and tenant checks pass. A `command` answers one call at a
    time and the others wait in line, checks and hooks first. A route or tool
    call that is not sent within 10 seconds, or finds 32 others waiting, answers
    `429 extension_busy` with `Retry-After`; a check that waits longer than
    `timeout` follows `fail`. A `url` gets parallel calls. Declared routes are served at
    `GET|POST /v1/extensions/{name}/routes/{path}` (POST body `{scope, input}`)
    and tools at `GET /v1/extension-tools` and
    `POST /v1/extension-tools/call`, named `ext_<name>_<tool>` in the MCP
    router. Arkism checks the token, the scope and the action and roles each
    route or tool declares (default action for tools `search:memories`,
    default roles human, agent and service); a route or tool nobody may see
    answers `403` before `404`. Extension tools also pass both tool allowlists.
    An extension failure answers `503 dependency_unavailable`. Nothing an
    extension answers approves a memory, and its answers are returned as data
    (`authority: data_only_untrusted`; route answers carry the header
    `X-Arkism-Authority: data_only_untrusted`). Instead of their own tables,
    extensions get a small store per space in the existing records table
    (collection `ext_data`, so backup, restore, row security and space
    deletion cover it): at most 200 keys per extension and space, JSON values
    up to 4 KiB, secrets and private spans refused. `ARKISM_EXT_DATA_MAX_KEYS`
    (1–5000) and `ARKISM_EXT_DATA_VALUE_BYTES` (64 B–256 KiB) raise these;
    keys × value size may not pass 16 MiB, because a data call carries every
    entry of the space, and memoryd refuses to start on a bad value. The
    change request limit grows with the value size (4 × value + 16 KiB, at
    least 64 KiB). A route or tool that
    declares `"data": true` receives the entries as `data` and may answer
    `data` changes (`[{"op":"put","key","value"},{"op":"delete","key"}]`),
    applied with the caller's `read:ext_data` and `write:ext_data`. People and
    services read and change entries at `GET /v1/extensions/{name}/data`
    (`?cursor`, `limit`), `GET /v1/extensions/{name}/data/{key}` and
    `POST /v1/extensions/{name}/data` (`{scope, changes}`, all or none, optional
    `expected_revision`); deleting a key is how its data is erased. Principals
    with listed actions need `read:ext_data` and `write:ext_data` for these.
16. **MCP tool allowlists now fail closed.** The router reads the space's
    `mcp_tools` and the server's `ARKISM_MCP_TOOLS` and keeps them for a minute.
    Before this release a router that could not read the space settings
    offered every tool; now it offers none until it can (it asks again after
    10 seconds). `ARKISM_MCP_TOOLS_ON_ERROR=open` in the router's environment
    keeps the old behaviour. The settings are read with `search:memories`, which the router already holds.
    A name in `mcp_tools` that no tool has is saved but allows nothing: the
    settings screen points it out, and `config/effective` returns it in
    `unknown_mcp_tools`. A tool that would refuse every call of a connection is
    left out of its list: `add_document` for an agent until the space names it,
    and `search_knowledge` for a connection without an agent name
    (`ARKISM_AGENT`) or on a server without knowledge files. Knowledge files
    need `MEMORY_SYNTHETIC_HANDOFF=1`, which `memoryd` accepts only with a
    loopback listen address, a loopback PostgreSQL, no remote embedder and none of
    the `SKILL_LLM_*` model settings, so most servers run without them. A file
    belongs to one agent name: the app keeps what a person uploads under
    `default`, so a connection with `ARKISM_AGENT=default` finds it. When the
    lists change, a local router tells its client with
    `notifications/tools/list_changed` after the next tool call; a remote
    client (`--http`) sees the change the next time it lists the tools.
17. **More agent read and proposal tools.** `browse_memory` now lists
    `memories` (active, paged, with `query`), `documents` (extraction documents,
    `GET /v1/files/memories/documents`, `read:memory_candidates`; an agent
    sees only the documents whose last upload it started), `spaces`,
    `tags` and `stats`. `GET /v1/stats` now asks `read:memories`, and agents
    may read it without `ops:metrics`; people and services still need
    `ops:metrics` as well, so principals with listed actions need
    `read:memories` added. The new `propose_change` tool files a maintenance
    proposal of type `change` for knowledge folder and page create, edit and
    delete, document delete, mental model refresh, clear and delete, directive
    delete, a space settings change, or clearing the space's memories. The
    target must exist at the revision the agent saw, secrets and private spans
    are refused, and only a person accepts or dismisses it. Deciding changes
    nothing: the person makes the change through its own screen or route.
18. **Space bundles stream, and hold every level of the space.** Export
    downloads are now format version 3: the manifest line, the body, then a
    trailer line `{"end": {sha256, sections, skipped}}`. They stream fresh from
    the database, with no 8 MB or 5,000 record cap, so a record erased after the
    export is left out instead of failing the download with 409. Older servers
    cannot import version 3 bundles; this server still imports versions 1 and 2.
    A space is a project with every level in it: what everyone in the project
    shares (no user), each person's own memories and those of their agents. The
    app, the hooks and the MCP tools store in the person's own level, which
    versions 1 and 2 left out: **a bundle exported by an older server holds only
    the shared level, so export again before you delete a space.** Export and
    clone read the shared level and the caller's own, and everyone's for an
    administrator of the space (`--users '*'`, see
    [principal-tokens.md](principal-tokens.md#user-scopes)). Each line names its
    level and returns to it: the exporter's own lines go to the person who
    imports, other people's lines back to them, which again only an
    administrator may do. The manifest says whose levels were read (`covers`)
    and counts what stayed out (`skipped`), such as records marked private.
    `POST /v1/spaces/{workspace}/{project}/import` also takes the bundle itself
    as an `application/x-ndjson` body, or any body with `raw=true` in the query
    (up to 1 GiB, spooled to a temp file and checked before anything is
    written), with `import_as` and `as_template=true` in the query. Export and
    clone take `parts` (`config`, `data`, `observations`, `history`,
    `knowledge`, `attachments`, `documents`; default `config` and `data`, as
    before). Observations arrive as
    memory candidates. The app's review list shows a person what arrived for
    everyone, for them and for their agents; `others` in the job's `report`
    counts what other people have to review themselves, and `unknown_users`
    names those who have no access to the space yet: their memories are stored
    and wait until they are registered under that name. History (the shared level's audit rows and model-call
    traces without their text) is only for people; an uploaded bundle's history
    is never written, and only a clone inside the server copies it. A clone
    reads the whole space once before it writes, so one that cannot read it
    leaves nothing behind. An administrator of the space can copy it to a
    project name that nobody uses: the copy starts that space with their own
    grants and those of the server's workers (`new_target` in the job), and
    other people and agents get theirs from
    [`memory-principal`](principal-tokens.md). An import or a clone that stops later keeps what it
    stored, says how much in the job's `report`, and the same one again adds
    only the rest; with `import_as=approved` it also approves what the first one
    left waiting (`approval_failed` counts what was refused). A memory of the
    same text, kind, repository and date that its level holds already is not
    stored again, whoever made it, so a space can take its own export. A bundle also
    brings back memories that were erased after it was imported. A candidate or
    memory that waits in a conflict arrives as a candidate. `as_template` takes the
    settings and definitions of any bundle into a space without settings. A
    template holds and gives only the shared level, never a person's own mental
    models.
    Rules (directives) arrive switched off in every import and clone: they bind
    every agent, so a person reads them and turns them on. Only
    `import_as=approved`, a person's own request, keeps a rule that was active
    in the bundle active. A rule or mental model with the same title and text
    is not added a second time.
    The `knowledge` part carries knowledge files as their stored text and the
    `attachments` part carries source attachments of any format (base64, up
    to `MEMORY_FILE_BUNDLE_MAX_BYTES`, default `MEMORY_FILE_MAX_BYTES`; a file
    over 2 MiB goes as consecutive pieces that import joins again). The
    `documents` part carries each
    extracted document with its chunks' text read back from its evidence;
    import stores the chunks as new evidence and records the document as done
    without calling a model (reprocess it to extract again). It belongs to the
    person whose level it is in, and to the importing person at the shared
    level; there two people's documents of one name stay two. Every line left out is counted in `manifest.skipped` with
    its reason (`too_large`, `private`, `not_live`, `incomplete_file`, ...). Only a person
    gets them, and only their own: knowledge files the caller supplied,
    private attachments the caller created; restricted attachments never
    leave. Knowledge arrives as a draft source, and importing again adds
    nothing.
    Old bundle text on export job rows is cleared on the next download
    or by `memoryd --space-repair execute`.
19. **Webhooks.** A webhook can set its `method` (POST, PUT or PATCH),
    `timeout_seconds` (up to 30), and extra `headers` and `query_params` (16
    each). Their values are sealed with the webhook key and never shown again:
    reads return only `header_names` and `query_param_names`. The outbound
    address check is unchanged. New events: `consolidation.completed`,
    `ingest.completed` (knowledge and file ingest) and `defense.triggered`
    (a space defense rule redacted or blocked a write). Existing webhooks keep
    their events; subscribe to the new ones to receive them. Changing a
    webhook's URL to another scheme, host or port drops its sealed headers and
    query values unless the same update sends them again.
    The worker sends deliveries beside its other jobs, up to four at once and
    one at a time to each receiver, so a slow receiver delays only its own.
20. **Wiki folders and query pages.** `PATCH /v1/wiki/folders` renames or
    moves a folder with everything in it, `DELETE /v1/wiki/folders` deletes an
    empty folder (or, with `recursive=true`, its pages too), and `DELETE
    /v1/wiki/pages/{id}` deletes one page. All three are for people only, and
    moving or deleting a folder that holds query pages also needs the
    mental model write permission.
    Mental models take a `folder` and show in the wiki tree as query pages;
    an update with `no_folder: true` takes one out of the tree again. A
    query page refreshes only on the refresh mode a person chose, and every
    refresh is a draft a person approves; nothing new spends model budget by
    itself.
21. **Tags and stats.** `GET /v1/tags` takes `q` (`*` wildcards), `source`
    (`memories` or `mental_models`), `limit` and `offset`, and returns
    `total`. Stats count links by kind, and the timeseries takes `time_field`
    (`created`, `occurred` or `mentioned`).
22. **Space rename.** `memoryd --space-rename preview|execute --from
    workspace/project --to workspace/project2` moves a space to a new project
    id offline (see the command table). Nothing changes until an administrator
    runs it. An administrator of the space (`--users '*'`) can also rename it in
    the app (`POST /v1/spaces/{workspace}/{project}/rename`, preview first):
    the same move, with everyone's grants. The new name needs no grant, and a
    name that is in use is refused. A deleted space holds its name until the
    audit retention removes the entry that says who deleted it
    (`MEMORY_AUDIT_RETENTION_DAYS`, 0 keeps it). Its decision counts stay longer
    but do not hold the name: the space that takes it starts counting anew. Every write of the server waits for the move, so the app moves up
    to 30,000 rows (records, code index, traces and graph; a memory counts ten)
    and 64 MiB of records; use the command for more. It is refused while an
    import, export or copy of the space runs, and when other work holds the
    tables for more than three seconds. What was deleted stays deleted: a
    conversation turn or file that was erased under the old name cannot be saved
    again under the new one. What the space already took is recognized under
    every name it had: the same import, conversation or knowledge file adds
    nothing twice. The old name is free then, also for a copy of the same
    space. Afterwards set `ARKISM_PROJECT` and every agent and device to the new
    id.
24. **Space delete.** A person (never an agent) can delete a space with
    everything in it (`DELETE /v1/spaces/{workspace}/{project}?confirm=<project>`,
    or several at once with `POST /v1/spaces/delete`), or clear only its
    memories (`DELETE /v1/spaces/{workspace}/{project}/memories`). The typed
    confirm must repeat the project id. A space with a running job or a privacy
    deletion on legal hold is refused, and so is one that is being exported,
    imported into or copied, from it or to it; clearing its memories, too. Accepting an agent's `space_delete` or
    `memories_clear` proposal with the same confirm now runs it. Grant
    `delete:spaces` to owners who list actions.
23. **Unnamed keys.** The secret check now also catches long random tokens
    no named rule knows (32 characters or more, mixed letters and digits),
    and lets a reference through (`token: ~/.config/x/token`, `$API_KEY`,
    `<your-key>`, `***`) while a value after the same marks is still caught.
    Hashes, commit ids, uuids, record ids and image data are not flagged.
    Inspection reports say `101-ingest-v2`. Stored records are not inspected
    again on upgrade, but checks made when old text is read again (archive
    search, merge proposals, webhook content, wiki sources, transfers and
    exports) now withhold text that holds such a token, and importing an old
    bundle refuses those items. A webhook address that carries a key (a
    token in its path) is now accepted: it is sealed like the headers, and
    reads show it with the key as `[REDACTED]`.
25. **Bigger uploaded files by default.** `MEMORY_FILE_MAX_BYTES` now
    defaults to 100 MiB (was 4 MiB), so one file may be as large as a whole
    default batch; space bundles carry attachments up to the same size unless
    `MEMORY_FILE_BUNDLE_MAX_BYTES` says otherwise. A JSON upload of that size
    is held in memory with its decoded file, so a small server should set
    `MEMORY_FILE_MAX_BYTES=4194304` to keep the old limit. The desktop app no
    longer stops files above 4 MB itself; the server's limit decides.
26. **Erase personal data.** Under 설정 › 데이터와 개인정보 a person enters a
    name or an address and sees, by kind, how many records of the space say it,
    in any letter case: memories, candidates and their sources, uploaded
    documents, rules, digests, observations, lessons, wiki pages, kept
    conversations, saved work, agent runs, names and past searches. Each kind
    opens to its records with the words around the phrase, and they choose kinds
    or single records to erase. Records of other people and records with the
    phrase only inside a longer word are not chosen from the start; a Latin word
    of up to four letters counts only where it stands alone. A memory goes
    together with its sources and what else came from them, a skill or a lesson
    included, and with what was written from it: the rule it became, which
    everyone shares, digests, observations, summaries that cite it and memories
    a dream made of it. A conversation or a document goes as a whole. The last
    question says how many of which kind (`dry_run`). Skills, knowledge, crew work, settings,
    wiki folders and relations between names are counted but must be changed
    where they are; a relation goes with the memory it rests on. A record on
    legal hold stays and is named as such. The activity log is not searched: it
    keeps the reason a person gave when they rejected or decided something and,
    with `ARKISM_AUDIT_BODIES=1`, the start of request bodies, until
    `MEMORY_AUDIT_RETENTION_DAYS` removes them (`0` keeps them for ever).
    Original attachments, code outlines, accounts and keys, backups and the
    conversation files on each computer are not searched either. A search that
    is stopped keeps what it found and can go on.
    An administrator of the space (`--users '*'`) finds everyone's records,
    anyone else the shared ones and their own. API: `POST /v1/privacy/search`
    names the records and hands over a cursor, `POST /v1/privacy/erase` takes at
    most 100 of them, looks at each once more and says which ones it left and
    why (`privacy_search: true` in `/v1/capabilities`). Both need a person with
    `delete:sources`; a store its account may not read is named in `denied`.

### Extraction labels and opt-ins

Extracted claims may now carry a `rule` (`always`, `never`), a `decision_status` (`proposed`, `confirmed`, `dropped`), a `temporary` flag and `relations` between the entities they name. They only mark the candidate. A person's approval acts on them: a rule memory also becomes an active directive, which SessionStart shows first; a correction that replaces a rule (a review's `replace_old`, a conflict resolved for it, or the dream's newer version) stays a rule even when it was extracted as a decision or a fact, so it takes the procedural kind and the old rule's `always`/`never` and becomes the directive in the old one's place; a correction a person approves, and a direct replacement with new text, also keep the old memory's reach, sensitivity, labels, end and review dates that have not passed, event date, entities and conditions unless it states its own, so a corrected project-only memory stays out of other projects; stated relations become knowledge graph edges; a temporary request expires after 7 days (the extractor's flag, or "this time only" wording in a preference or procedure; a lesson, decision or event that only describes one time keeps no expiry; a one-time permission such as "this time it's OK to skip the tests" or "이번 배포에서는 리뷰 없이 진행해도 된다" expires the same way whatever its kind, except a lesson or event). The review screen marks a rule candidate, starts it as "drop" in batch review, and marks a temporary one with its expiry. A recalled procedure that names a file of the current repository that no longer exists gets an invalidation proposal with reason `path_missing`, for a person to decide; paths outside the repository (another machine's or home folder), and relative paths of a memory not bound to this project, are only flagged.

Space settings (`PUT/PATCH /v1/spaces/{workspace}/{project}/config`, or the default template) for extraction; every default except `capture_density` leaves an upgrade's behaviour as it was:

- `memory_language`: `auto` (default, the language the person wrote in) or a language tag such as `ko` or `en`. The capture hook, lesson extraction and server-side file extraction write memory texts in it; evidence quotes stay in the source's own words.
- `work_state_candidates` (default off, `null` inherits): a fresh work checkpoint or handoff save also proposes its decisions (`decision_status: proposed`) and one current-state line as decision candidates. They go through the normal capture gate and stay candidates until a person reviews them. It makes no model call, but it stays opt-in: turned on it adds review work and extra candidate rows to every checkpoint and handoff save.
- `recall_session_archives` (default off, `null` inherits): search (purpose `answer` or none) adds up to 3 raw past session messages as a separate `sessions` lane. That text is not reviewed memory; a principal without session archive access gets no lane. It stays opt-in because it puts unreviewed text in front of agents.
- `capture_mode` (`user`, the default, or `assistant_results`) and `capture_density` (`durable`, `balanced`, the default, `dense`, or `conversation`) shape the capture hook. `user` with `durable` keeps only the user's own lasting statements, from turns with a memory cue. `assistant_results` (opt-in) also reads the agent's last reply of the turn (its last 2000 characters) and keeps facts the agent confirmed (a test or command outcome, a value read from a tool) and facts another person is quoted as saying. Those candidates carry basis `assistant_result` (an inference when the quote is not literally in that text), are never low risk, and stay candidates until a person approves them; the agent's plans, guesses and promises are not kept. `balanced` and `dense` also keep specific facts about people, events, dates and numbers. `assistant_results`, `balanced` and `dense` read every turn instead of cued turns only, so they spend a capture model call per batch where `user`/`durable` spent none. Session imports and the session processor keep their own prompts. `conversation` (opt-in) is for spaces that hold conversations between people (or people and an assistant) rather than instructions to a coding agent. Its rules replace the coding rules instead of adding to them: every concrete fact any speaker states (events with absolute dates resolved against the session date, things people own or make, names, numbers, places, preferences, reasons and feelings, plans) becomes its own candidate, written about the named person. A long batch is read in windows of 10 turns that overlap by 2, so nothing past the first claims is cut, and each window is one model call: this profile spends noticeably more model calls than `dense`. It also keeps each batch's turns, dated and speaker-labelled, as sources of kind `conversation` (privacy markers wait for the batch, secrets are redacted, at most 600 characters a source); a recall that includes sources (`include: ["sources"]` or the space's `recall_quality.include_chunks`) returns up to 5 matching turns in a separate `conversation` list, never mixed with memories, only to callers that may read sources and never to an external destination. With an embedder running, those turns are embedded so the vector lane finds them. Extracted claims stay candidates for a person to review, as in every profile.
- `activation` (`dream`, the default, or `instant`; server default `MEMORY_ACTIVATION`) is when a captured claim becomes active that the user did not order to be remembered (an order is active at capture in every space, with the exceptions above). `instant` (opt-in, for assistant-style apps that need what the user just said in the next turn) activates a low-risk claim the user stated at capture, undoable by a person for `MEMORY_INSTANT_UNDO_WINDOW` (default 24h) with `POST /v1/memories/{id}/undo-activation`; everything else waits for the dream as before. See `MEMORY_ACTIVATION` above for the exact rules.
  Upgrade note: the server default for `capture_density` changed from `durable` to `balanced`. A space (or default template) that never set it now captures every turn, not only cued ones, so each session makes more capture model calls (about one per captured batch) and produces more candidates to review. Approval rules do not change: every candidate still waits for a person. A space that stored `durable` keeps it. To go back, set it per space (`PATCH /v1/spaces/{workspace}/{project}/config` with `{"capture_density": "durable"}`, or 「얼마나 촘촘히 뽑을지」 → 「오래 쓸 것만」 in the app's space settings), or put `"capture_density": "durable"` in the default template so every space inherits it.
- `decision_models` (`{task: off|clef|jev}`, every task `off` by default; a sent map replaces the stored one): a small typed decision engine of the server (the skill-routing engines, configured by the server's environment, never by the space) settles easy cases of a task before the server model is asked. The tasks:
  - `consolidation`: a note group that an existing observation already states, or passing chatter, is dropped from the run (listed in `rejected` with code `decision_restates` or `decision_chatter`) without an observation call.
  - `mental_model_refresh`: before a mental model's summary is written, recalled records that do not bear on its title and query are left out of the prompt; when none bear on it, the refresh ends with `content_preserved_no_new_facts` and no summary call.
  - `mental_model_delta`: a delta refresh (`refresh.strategy` `delta`) asks, for each record that changed after the approval, whether it could change the approved text; only those go to the edit call, and none means no edit call (`content_preserved_no_new_facts`). The approved text is only sent when every record it cites passes the transfer check for the engine.
  - `reflect`: the records the first search found that do not bear on the question are dropped before the answer, and when the engine says the rest already answers it, the first model call is the last one (no tool rounds). `prompt_only` never asks the engine.
  - `recall`: a search's results are checked as its `rerank_options` ask (a request's own, else the space's `recall_quality.rerank_options`): `prune` drops results that do not bear on the query, `dedup` drops results that only repeat one ranked above them (the top result is never a repeat). It runs before the model rerank, in one decision call per search; without `prune` or `dedup` it asks nothing. Private results and a query that may not leave the host are never sent; `explain.dropped` counts `decision_prune` and `decision_dedup`.

  One decision call per task run asks about at most 40 records; records past that, records that may not leave, and every record of a failed call stay, so anything the engine does not settle goes to the model as before. The result is still a draft or an answer a person reads; the engine never writes. Each decision call is recorded as a model call (operation `wiki_decision_<task>`) and counts against the server model's daily limit, and every record passes the external transfer check first.

The approval-driven automatic derivation (`auto_derive`, server default `MEMORY_AUTO_DERIVE`, off) gains a `summaries` pass: when a person approves a memory that names a person (a person entity or a relation to one), that person is queued and, after the observation, causal and entity passes, the run drafts a refreshed summary for at most 16 queued people. Each draft is a model call and waits for a person to approve it like a drafted summary from the entity screen; a person with a draft already waiting is skipped.

### Reflect, consolidation and mental-model settings

Three space settings blocks (`PUT/PATCH /v1/spaces/{workspace}/{project}/config`, or the default template) are empty by default, so an upgrade keeps today's behaviour. Each block is inherited whole; sending an empty block clears it.

- `reflect_default_options`: `budget` (`low`, `mid`, `high`), `fact_types`, `exclude_mental_models` and `tools` (token caps per reflect tool) for requests that leave them unset. `tag_scoped_directives: true` (opt-in) applies a tagged directive only to a reflect whose tags share one of its tags; a request's `apply_all_directives` turns that off.
- `mental_model_defaults`: the `trigger` a mental model created without a refresh mode takes, and a space-wide `min_interval`.
- `recall_budget`: how many records reflect and mental-model refreshes recall for each budget level when the call sets no limit. `function: fixed` (the default) takes `fixed_low`/`fixed_mid`/`fixed_high` (0-50; 0 keeps the shipped count: low 5, mid 20 and high 20 for reflect, 10/20/40 for mental models); `adaptive` takes `round(max_tokens x adaptive_<level>)` (ratios 0-1) clamped to `min`..`max` (0-50; defaults 1 and 50). Reflect reads at most 20. Unset keeps today's behaviour.
- `consolidation`: `observations_mission`, `default_scope_mode` (`shared`, `combined`, `per_tag`, `all_combinations`) or `default_scopes`, `strategies` (tag-glob rules, each with its own mission, cap and source token budget; the first claiming strategy wins), `scope_limits`, `max_observations_per_scope`, `batch_size`, `parallel` (1-4) and `max_memories_per_round` (0-100000, 0 = no cap: a run takes no further group once its groups hold that many memories; the group that reaches it still runs, the stop is listed in `rejected` as `round_limit`). More scopes mean more model calls per consolidation run, all counted against the daily limit; one run or preview builds at most 1000 scopes.

Three extraction settings (plain fields, inherited one by one; the first two also go in `extraction_strategies`) keep today's behaviour unless set:

- `extraction_batch_size` (0-1000, 0 = all chunks): with `MEMORY_EXTRACT_BATCH=1`, how many chunks one provider batch sends; the next batch goes out when the answers of the last one are in.
- `extraction_images_per_chunk` (0-64, 0 = no cap): a chunk holding that many image readings ends there and the next image starts a new chunk.
- `store_document_text` (default `true`, `null` inherits): `false` keeps only each chunk's locator as evidence and does not keep the uploaded original. Candidates are still extracted, but the document's text can no longer be shown, reprocessed or exported (409 or skipped `not_live`); editing the text with new text still works.

The server cannot grant its own worker these actions (principals are registered with the schema owner's connection). A worker registered with `--actions '*'` needs nothing; a narrowed one is registered again with the scheduler's actions added to the ones it has (the list replaces the old one). These are the scheduler's:

```sh
MEMORY_PRINCIPAL_TOKEN="$(cat "$HOME/.local/share/arkism-admin/worker-token")" go run ./cmd/memory-principal \
  --principal worker --role service --organization default --project default \
  --actions 'db:read,db:write,embed:document,write:observations,write:mental_models,search:memories,read:memories,context:read,external:transfer'
```

Parallel consolidation (`parallel` above 1) reserves each call against the daily model call limit before it starts, so a run never passes it.

Routes added with them, none of which calls a model: `POST /v1/mental-models/{id}/clear` (people only), `POST /v1/mental-models/cron-preview`, `GET /v1/observations/scopes`, `POST /v1/observations/strategies/preview`, `DELETE /v1/observations` (people only; bulk, audited; rows keep their history with status `deleted`) and `POST /v1/prompts/preview`.

### Recall quality settings

The `recall_quality` space block (inherited whole, like the blocks above) changes what memory search returns. Upgrading changes four things by default; the rest is opt-in.

- `relevance_gate` (default **on**; `false` turns it off): an exact-keyword or keyword-search hit stays only when its text, summary and keywords share the query's topic words (one, or two once the query has three or more) or the vector lane found it too. A keyword equal to the whole query always passes. When every hit is removed the result is empty with `empty_reason: below_relevance_floor`. On the fixed no-answer set in `internal/memory/testdata/recall_no_answer_v1.json` this cut off-topic results from 14 of 14 no-answer queries to 2 of 14 with no answer lost (11 of 11). Korean question words (언제, 어디, 누가, 무엇, 왜, 어떻게, …) now count as question scaffolding, as English ones already did.
- Korean particles in the query (always on, no setting): keyword search also tries a query word without its particle or request ending (`김철수랑` → `김철수`, `다온물류라는` → `다온물류`, `정리해` → `정리`), as one concept with the word as typed. Stored text is unchanged, so a memory that itself writes a name with a rarer particle is still found only by that form. The fixed Korean set in `internal/memory/testdata/korean_recall_v1.json` (24 memory and 20 skill queries, keyword search only) went from 4 to 10 of 10 memory queries and 1 to 6 of 6 skill queries with rarer particles, and from 5 to 8 of 8 skill queries with common ones; its 6 unrelated queries still return nothing. Four reworded skill queries share no word with the skill and stay with the meaning search.
- Keyword coverage in fusion (always on, no setting): in memory recall a keyword-search hit's lane credit is multiplied by the share of the query's topic concepts it holds, so a hit that matches only a word much of the space shares (a person's or project's name) no longer ties a semantic match of the whole question, while a hit holding every concept counts as before. Upgrade note: result order changes in every space. On the three-conversation store at limit 10, evidence recall rose from 0.8288 to 0.8433 with every category higher (multi-step 0.5633 to 0.5833, time 0.9013 to 0.9109, open 0.5469 to 0.5885, single-step 0.9435 to 0.9540) and no model calls.
- `conflict_pending` (default **attach**): a memory a correction is waiting on comes back with `pending_correction` (the correction's text only for callers with `read:memory_candidates`). `exclude` leaves such memories out until a person decides.
- `provisional` (default **on** since this release; `false` turns it off): pending candidates that match the query come back in a separate `provisional` list (at most 3) with a `provisional_notice`, only to callers with `read:memory_candidates` (people and owner tokens; an agent without that scope never sees them). They are never mixed into `items`, never sent to an external destination (`destination: external:…`), never part of an export or a frozen context view. Each passes the same read check as `items`, and with a context budget they are packed into `context_data` after the approved items, within what the budget leaves. Candidates are found by the recall's own exact and keyword lanes over the candidate table, no longer by a scan of the 100 newest candidates.
- `provisional_vectors` (default off; spends embedding calls on candidates a person may reject): new candidates are queued for embedding so the vector lane finds them too. Approving a candidate unchanged hands its vector to the memory, so an approved fact is still embedded once. Candidates made before it was turned on are not back-filled.
- `auto_close_on_correction` (default off): when a person approves a correction and keeps the old memory (`keep_both`), the old memory gets a `valid_to_proposal`; a person accepts it by setting `expires_at` to that time (`POST /v1/memories/{id}/expiry` now accepts that one past time). With this on, the approval ends the old memory at once.

- `diversity` (default **on** since this release; `false` keeps the old plain score order): each recall lane reads twice the request's limit (at most 50), and memory recall then picks its `limit` rows one at a time, lowering each candidate's score by half of how far its highest embedding similarity to a row already picked sits into the near-duplicate band (0 below the capture merge bar of 0.92 cosine, 1 at identical). A memory that rewords one already returned gives way to the next distinct fact, while memories that only share a topic (every memory about one person) keep their score order; rows without a stored vector in the query's space are not penalised, scores keep their real values (so score floors still apply) and the count never exceeds `limit`. Upgrade note: result order changes for every space that does not set it. It is on by default because extraction stores the same fact several times when a capture's merge check is skipped or misses, and those copies filled the head of a limited result: on a fixed three-conversation recall test at limit 10, answers went from 362 to 366 of 453 with the same store and no extra model calls: multi-step questions 59 to 63 of 93, single-step questions unchanged at 219 of 239, time questions 63 to 64 of 87 and open questions 21 to 20 of 34. The gain is small: two runs with diversity off on separately built stores scored 364 and 362, so read it as a modest lift on questions that need several facts, not a general one. The first row of a result is never moved (the best match is always picked first); a fact worded almost like a higher one can drop out of a full result. Since the near-duplicate band replaced the earlier penalty on any similarity, the same three-conversation store scores higher on evidence recall at limit 10 (the share of a question's evidence turns the returned memories and conversation turns cover, no model calls): 0.8433 to 0.8466 overall with every category equal or higher; the earlier penalty had pushed same-topic evidence out of the result. To go back, `PATCH /v1/spaces/{workspace}/{project}/config` with `{"recall_quality": {"diversity": false}}` (the block is inherited whole, so send the other fields you keep with it).

- `expand` (default **off**; opt-in because it spends one server-model call per memory recall): before fusion the server model (`ARKISM_WIKI=on` with `SKILL_LLM_*`) is asked once for up to 4 short sub-queries that together find the facts a question needs (one per person, thing or event it involves; one per item for a list question). Each sub-query runs through the same lanes, checks, floors and relevance gate as the question (judged against its own wording), and its lanes join the question's fusion, so rerank, recency and `diversity` pick the `limit` rows from one pool; the result never holds more than `limit`. A search or context build can also send `expand: true` (or `false` to skip it in a space that has it on), and the MCP `recall` tool accepts `expand`. Only the query is sent, never one with a private marker or a secret; the caller needs `generate:recall_expand`; calls are recorded under operation `recall_expand` (usage ledger and `GET /v1/llm-requests`), capped at 500 per project a day and bounded by a 10 second timeout; the sub-queries' embeddings are one extra embedding call. Any refusal or failure runs plain recall, and `explain.expand` names the outcome (`explain.expand_queries` lists the sub-queries). Upgrade note: nothing changes until a space or request turns it on.

- Recall defaults a request leaves unset: `rerank_options` `{prune, dedup}` for the model rerank, `prefer_observations`, `include_chunks` (adds `include: ["sources"]`) and `chunks_max_tokens` (1-16384 token budget for those excerpts, `include_options.sources.max_tokens`). A request that sends its own value keeps it; `prefer_observations: false` now turns a space default off.

Notices the server writes (`provisional_notice`, `pending_correction.notice`, the capture hook's `risk_reasons` and review reasons) follow the space's `memory_language`; with `auto` they follow the request's `Accept-Language`, else the script of the query (Korean, Japanese, Chinese, else English). Built-in notice texts exist for ko, en, ja, zh, es, de and fr; other languages get English.

### User profile

`GET /v1/profile` (MCP `get_profile`, SDK `get_profile` / `getProfile`) returns a short summary of the user built from active memories, for an assistant app to put in its system prompt. It is put together by fixed rules, with no model call. The sections come in this order:

- `rules`: a standing always/never rule, of any kind.
- `preferences`: the memory context says `semantic_kind` `preference`, or the memory is tagged `preference`.
- `facts`: other memories of kind `user`.
- `projects`: decisions and memories tied to a `repo:<name>` tag or a `project` entity, grouped by that name. A dropped decision is left out.
- `procedures`: memories of kind `procedural`.

Lessons, progress logs and general knowledge are left to recall. Within a section, the user's own statements come first, then the newest change.

`text` is a markdown block that fits `max_tokens` (50 to 8000, default 800):

- Every section first gets up to 3 items. The rest are then filled in section order.
- `omitted` counts what did not fit.
- `memory_ids` names the memory behind each line of `text`, in the same order.
- `sections` holds the same entries, each with its memory `id`, `revision`, `reach` and `scope`. They make the reply several times larger; `include_sections=false` leaves them out. The MCP tool never returns them.
- `revision` is a hash of the included ids and revisions. It changes whenever an included memory changes, so a client can cache the block by it.

Memories are read the way `GET /v1/memories` reads them:

- `read:memories` is checked per item.
- Only live rows are read, at most 500 per scope. `truncated` says the limit was reached.
- Reach follows `project_key` (`owner/name`; a repository address is read as its `owner/name`). Without it, only personal and general memories are read.
- With `agent_id` set, the user's own scope without the agent is also read, where the caller may read it. That is where the user's statements land.

Restricted memories never appear. Private ones appear only for a person who asks with `include_private=true`. The result has `authority` `data_only_untrusted`: it is data, not instructions.

`POST /v1/memories/at` takes an optional `valid_at` next to `as_of`: `as_of` is record time (what was known then), `valid_at` keeps only memories in effect at that time. The `recall_at` MCP tool passes it through.

## Model providers

The server reaches models through a few plain HTTP protocols, so most hosted
APIs and self-hosted inference servers work without new code:

| Need | Setting | Protocol |
|---|---|---|
| Chat (server model) | `SKILL_LLM_ENDPOINT_URL`, `SKILL_LLM_API_KEY`, `SKILL_LLM_MODEL` | the common `/chat/completions` protocol |
| Chat (server model) | the same, plus `SKILL_LLM_PROTOCOL=messages` | Messages protocol `POST {url}` `{model, max_tokens, system, messages}` with the key in `x-api-key` and the protocol version header `2023-06-01` → `{content: [{type, text}], stop_reason, usage}` |
| Chat (server model) | the same, plus `SKILL_LLM_PROTOCOL=responses` | Responses protocol `POST {url}` `{model, instructions, input: [{role, content: [input_text, input_image]}], max_output_tokens, store: false}` (JSON answers add `text.format: json_object`; no temperature, which reasoning models refuse) → `{status, output: [{type: message, content: [{type: output_text, text}]}], usage}`. `status: incomplete` counts as cut off |
| Embeddings | `MEMORY_EMBEDDER=tei`, `TEI_ENDPOINT_URL` ending in `/embed` | Text Embeddings Inference `POST /embed` |
| Embeddings | `MEMORY_EMBEDDER=tei`, `TEI_ENDPOINT_URL` ending in `/embeddings` (for example `https://api.example.com/v1/embeddings`), `TEI_API_KEY` | `POST .../embeddings` `{model, input}` → `{data: [{index, embedding}], usage}` |
| Embeddings | `MEMORY_EMBEDDER=embed_texts`, `TEI_ENDPOINT_URL` (the full URL, for example `https://api.example.com/v2/embed`), `TEI_MODEL`, `TEI_API_KEY` | `POST {url}` `{model, texts, input_type: search_query or search_document, embedding_types: [float]}` (`output_dimension: 1024` with `TEI_SEND_DIMENSIONS=1`) → `{embeddings: {float: [[...]]}, meta: {billed_units: {input_tokens}}}` |
| Embeddings | `MEMORY_EMBEDDER=embed_passage`, `TEI_ENDPOINT_URL` (for example `https://api.example.com/v1/embeddings`), `TEI_MODEL`, `TEI_API_KEY` | The `.../embeddings` protocol plus `input_type: query or passage` and `truncate: END` (over-long text is cut instead of refused) |
| Embeddings | `MEMORY_EMBEDDER=ollama` or `gemini` | Their own embedding routes |
| Rerank | `ARKISM_RERANK_URL` | Text Embeddings Inference `POST /rerank` `{query, texts}` |
| Rerank | `ARKISM_RERANK_URL` (for example `https://api.example.com/v1`), `ARKISM_RERANK_MODEL`, `ARKISM_RERANK_API_KEY` | Hosted rerank `POST {url}/rerank` `{model, query, documents, top_n}` → `{results` or `data: [{index, relevance_score}]}` |
| Rerank | `ARKISM_RERANK_PROTOCOL=passages`, `ARKISM_RERANK_URL` (full URL, for example `https://api.example.com/v1/retrieval/<model>/reranking`), `ARKISM_RERANK_MODEL`, key | `POST {url}` `{model, query: {text}, passages: [{text}], truncate: END}` → `{rankings: [{index, logit}]}`; each logit becomes a 0–1 score through a sigmoid |
| Rerank | `ARKISM_RERANK_PROTOCOL=records`, `ARKISM_RERANK_URL` (full URL of the ranking config's `:rank` method), `ARKISM_RERANK_MODEL`, `ARKISM_RERANK_API_KEY_FILE` | `POST {url}` `{model, query, records: [{id, content}], topN}` → `{records: [{id, score}]}`. These services take a short-lived access token: keep it fresh in the key file (for example from a timer) |
| Rerank | `ARKISM_RERANK_LOCAL=1`, no URL | In-process lexical BM25 over the hit texts, best text scaled to 1 |

Notes:

- Vectors must have 1024 dimensions. For a model that shortens its output on
  request, set `TEI_SEND_DIMENSIONS=1` to send `dimensions: 1024`; leave it off
  for servers that reject the field.
- `TEI_QUERY_PREFIX` and `TEI_DOCUMENT_PREFIX` stay required (empty is allowed)
  for `tei`. `embed_texts` and `embed_passage` send the purpose as
  `input_type`, so their prefixes default to empty.
- A proxy gateway that fronts many hosted models serves the
  same `.../embeddings` and `.../rerank` routes: point `TEI_ENDPOINT_URL` and
  `ARKISM_RERANK_URL` at it like any other host.
- Remote endpoints must use https. A loopback endpoint (`localhost`, `127.0.0.1`,
  `::1`) or a literal private address (`10.x`, `172.16-31.x`, `192.168.x`,
  `fd00::/8`) keeps text on your own machines; any other endpoint, including a
  host name that resolves to a private address, needs the caller's
  `external:transfer` grant, like `MEMORY_EMBEDDER=gemini`.
- **Upgrade note.** Before this release every `TEI_ENDPOINT_URL` counted as local.
  Knowledge search and knowledge indexing through an https `TEI_ENDPOINT_URL` on
  a public address or a host name now need `external:transfer` on the caller's
  token. Loopback and literal private-address endpoints are unchanged. Either
  point `TEI_ENDPOINT_URL` at the private address, or grant `external:transfer`.
- Each protocol has its own vector space, so switching endpoint or protocol
  needs a reindex (`memoryd --reindex`).
- Every chat, embedding and rerank call is filed in the usage ledger and in the
  model call traces (`GET /v1/llm-requests`) under its ledger operation (for
  example `embedding_query`, `embedding_document`, `rerank`), with tokens when
  the provider reports them. **Upgrade note.** Embedding traces used to be filed
  as `embed`; filters on that name need the ledger names. The
  rerank protocols are filed as provider `rerank_passages` and `rerank_records`.
- **Upgrade note.** The new protocols, presets and the sidecar are all off
  until set; existing settings behave as before. A set but unknown
  `SKILL_LLM_PRESET` or `ARKISM_RERANK_PROTOCOL` now stops startup.
- Every server model call sends `User-Agent: arkism/<version>` and an
  `x-opencode-session` header: one id for all calls of a reflect request or a
  wiki job, a fresh one for any other call. The id is a hash, never a memory,
  job or request id itself, and providers that do not use it ignore it.

### OpenCode Go

OpenCode Go serves its models over the Responses protocol at
`https://opencode.ai/inference/go/openai/v1` with a Bearer key. It refuses a
call without a conversation id (`MissingSessionID`), which Arkism always sends
(see above). To run the server model (reflect, wiki, AI tidying) on
`gpt-6-luna`, set on the API and the worker:

```sh
SKILL_LLM_BASE_URL=https://opencode.ai/inference/go/openai/v1
SKILL_LLM_PROTOCOL=responses
SKILL_LLM_MODEL=gpt-6-luna
SKILL_LLM_API_KEY_FILE=/run/secrets/opencode-go.key   # mode 0600 or a container secret; not in .env
ARKISM_WIKI=on
```

Memory extraction, reflection (`arkism capture reflect`) and the AI reviewer run in `arkism capture`, not in
memoryd. On a server that drains the PCs' hook jobs (the app starts
`/srv/arkism/bin/arkism capture hook` over SSH, without a shell profile) and
has no agent CLI installed, point them at the same endpoint in
`/srv/arkism/config/client.env`, which that command reads:

```sh
ARKISM_CAPTURE_MODEL=openai-compatible:gpt-6-luna
ARKISM_REFLECT_MODEL=openai-compatible:gpt-6-luna
ARKISM_REVIEW_PROVIDER=openai-compatible
ARKISM_REVIEW_PROTOCOL=responses
ARKISM_REVIEW_BASE_URL=https://opencode.ai/inference/go/openai/v1
ARKISM_REVIEW_MODEL=gpt-6-luna
ARKISM_REVIEW_API_KEY_FILE=/srv/arkism/config/opencode-go.key   # owned by the SSH user, mode 0600
ARKISM_REVIEW_FALLBACK_MODEL=                                   # empty: no claude CLI fallback
```

With an `openai-compatible:` extraction model, a 역할별 모델 기억 추출 pick does
not replace it, the home checklist reports the extractor as `api`, and
there is no CLI fallback: an answer that is not one JSON object following
the extraction schema (a refusal, a cut-off answer, a missing or unknown
field) fails the batch with `review_api_no_json`, and a refused call with
`review_api_http_<status>`, and nothing is kept as a guess. Calls for one captured session share one
`x-opencode-session` id.

A queued conversation gets five attempts within about an hour and a half and then moves to `failed/` in the capture
state folder; `arkism doctor --fix` queues it again. An attempt is spent on every failure that one conversation can
cause: an unusable answer, a refusal, no answer in time, a CLI that ends without saying why, or a correction whose
memory was edited meanwhile. While the Arkism server, the model, its key or its login is away (no connection, 401, 429,
5xx, a CLI that is missing or says it is signed out or out of its limit), the job waits: it is tried again after a
minute, then at growing gaps of up to an hour. After two conversations in a row without an answer the rest wait for the
next pass. A queued or failed job is deleted after seven days. `arkism doctor` warns about jobs that failed or do not get
through, with the last error and the age of the oldest one, and about jobs deleted unsent in the last seven days;
`--fix` also ends the wait of the ones still queued.

`arkism capture reflect` reads the sessions that changed since its last run, seven days back at most, also when the
computer was off in between. A session that could not be read is tried again at the next runs, after the others, for up
to seven days. After five answers that failed for a reason of its own, the lessons go on with what comes after that part.

`arkism import-sessions --run` reads the older sessions of this computer once and puts what it finds in the review
queue. It uses the model that writes lessons (`ARKISM_REFLECT_MODEL`, or the pick in the app); `ARKISM_IMPORT_MODEL`
names another. While the server or the model is away, it stops, says so and exits with 1, and the next run reads those
sessions. A session that failed comes after the others in the next run. One that failed five times for a reason of its
own is counted under `gave_up` with that reason; `--retry` reads it again.

### Server model presets

`SKILL_LLM_PRESET` names a kind of server, so only the model (and a key where
one is needed) has to be set. `SKILL_LLM_BASE_URL` overrides the preset's
address; `SKILL_LLM_PROTOCOL` still picks the protocol and its path.

| Preset | Address | Key | Default model |
|---|---|---|---|
| `local` | `http://127.0.0.1:8080/v1` (a single-model inference server on this machine) | none | `local` |
| `runner` | `http://127.0.0.1:11434/v1` (a local runner that serves many models) | none | set `SKILL_LLM_MODEL` |
| `proxy` | `http://127.0.0.1:4000/v1` (a chat-completions proxy gateway in front of many hosted models) | `SKILL_LLM_API_KEY` if the proxy wants one | set `SKILL_LLM_MODEL` |
| `gateway` | this host's model gateway, `http://` + `ARKISM_GATEWAY_LISTEN` (default `127.0.0.1:8099`) + `/v1` | the gateway's local token, sent as `x-arkism-gateway-token`: `SKILL_LLM_API_KEY`, else `ARKISM_GATEWAY_TOKEN`, else the token file (`ARKISM_GATEWAY_TOKEN_FILE`) | `group/auto` |

A preset without a key is accepted only on a loopback address, and the
connection is checked again after name resolution, so a key-free call never
leaves the machine even if a name resolves elsewhere. The `gateway` preset
likewise refuses a base URL that is not loopback: its token is this host's own. Hosted APIs that speak one of the three
protocols need no preset: set `SKILL_LLM_BASE_URL` (or the full
`SKILL_LLM_ENDPOINT_URL`), `SKILL_LLM_API_KEY` and `SKILL_LLM_MODEL`.

The `gateway` preset lets the server model use the subscription accounts
signed in on this host (the same accounts agents use through the gateway),
with the gateway's failover, limits and usage records. It works when memoryd
runs on the same machine as the gateway; a container needs host networking
or a loopback forward, since the gateway listens on loopback only. Model names
are the gateway's (`provider/model` or `group/<name>`).

#### Account logins

Four more accounts can be signed in on the host and then used as
`<provider>/<model>` through the gateway, by agents and by the server model
alike. **Nothing is active until you sign in:** before a login the provider
lists no models and requests for it are refused without reaching anyone.

| Provider id | Sign in | Sign out | Models |
|---|---|---|---|
| `copilot` | `arkism oauth login copilot` | `arkism oauth logout copilot` | the account's model list |
| `xai` | `arkism oauth login xai` (used when no `xai` API key is stored) | `arkism oauth logout xai` | the account's model list |
| `nous` | `arkism oauth login nous` | `arkism oauth logout nous` | the account's model list |
| `cursor` | `cursor-agent login` (its own CLI; shown only when installed) | `cursor-agent logout` | `cursor/auto`; other names are passed to the CLI as `--model` |

- `arkism oauth login` prints a link and a short code: open the link on any
  device, enter the code, and the command finishes when the provider confirms.
  `arkism oauth status` shows each login as `connected`, `expired` or `missing`;
  Settings › Agents shows the same as an account row.
- Tokens are kept in the OS credential store, or, where there is none, in a
  0600 file under the agent state folder (`oauth/<id>.json`). They are never
  printed or logged. Access tokens are refreshed shortly before they expire,
  one refresh at a time across processes; a refused refresh marks the login
  expired, and you sign in again. A 401 from the provider retires the token so
  the next request refreshes.
- Model lists are asked at most once a day while signed in.
- `cursor` runs text-only conversations: requests with tools, images or tool
  results are refused. The CLI runs in an empty temporary folder with every
  agent tool denied and sees only the environment it needs to find its login.
  Requests for a JSON response format (Chat-style `response_format`) are also
  refused for `cursor`, so a server model on `cursor/...` must use
  `SKILL_LLM_PROTOCOL=messages`.
- **Check the provider's terms first.** A subscription meant for the provider's
  own apps may restrict or forbid use from a third-party app such as this one.
  Signing in is your choice and your responsibility.

With a stored Google API key (API mode), `ARKISM_GOOGLE_CONTEXT_CACHE=1`
on the gateway stores a long stable prompt prefix (system instruction,
tools and tool config, at least 4 KiB) once upstream as cached content and
points later requests at it, so those input tokens are billed at the
provider's cached rate. An entry lives 55 minutes and is recreated 5 minutes
before that; a refused create (prefix below the model's minimum) falls back
to the full request and is not retried for 5 minutes; a request the provider
rejects drops the entry. Cached tokens arrive as `cached_tokens` in the chat
usage, so they show in `arkism_llm_cached_input_tokens` and the usage
ledger. **Upgrade note.** Off by default: each create is a billed request
and cached content has a storage charge. The login mode has no cache resource
and is never cached.

### Local models

Neural embedding models and cross-encoders do not run inside memoryd: that
needs a native inference runtime and model weights, which would tie every
build and install to them. Run a local inference server instead, either
yourself or as a sidecar memoryd manages:

| Name | Meaning |
|---|---|
| `ARKISM_MODEL_SIDECAR` | JSON argv array of the server to start, for example `["/opt/models/server","--model","/opt/models/embed.gguf","--embedding","--port","8089"]`. Started without a shell |
| `ARKISM_MODEL_SIDECAR_READY_URL` | Loopback `http` URL that answers 200 once the server is ready (for example `http://127.0.0.1:8089/health`). Required with the sidecar |
| `ARKISM_MODEL_SIDECAR_WAIT` | How long startup waits for it (Go duration, default `2m`, at most `30m`) |
| `ARKISM_MODEL_SIDECAR_ENV` | Comma-separated names of extra environment variables the sidecar may see. It otherwise gets only `PATH`, `HOME`, `TMPDIR`, `LANG` (and the Windows equivalents), never the server's secrets: a name starting with `ARKISM_`, `MEMORY_`, `SKILL_` or `TEI_`, or containing `KEY`, `TOKEN`, `SECRET`, `PASS`, `AUTH`, `DATABASE` or the like, stops startup |

memoryd starts the command only when the ready URL does not answer yet (so the
API server and the worker can share one environment file), stops it on exit,
and refuses to start if it exits or is not ready in time. A sidecar that dies
later is not restarted; calls to it fail (recall keeps the fused order) until
memoryd restarts. Point the providers at it:

- embeddings: `MEMORY_EMBEDDER=tei` with `TEI_ENDPOINT_URL=http://127.0.0.1:8089/embed`,
  or `.../v1/embeddings` for servers that speak that protocol;
- rerank: `ARKISM_RERANK_URL=http://127.0.0.1:8089` (`/rerank`), or the hosted
  shape with `ARKISM_RERANK_MODEL` for servers that answer `{model, query, documents}`;
- chat: `SKILL_LLM_PRESET=local` with `SKILL_LLM_BASE_URL=http://127.0.0.1:8089/v1`.

Loopback endpoints keep text on the machine, so they need no `external:transfer`.

### Automatic embedder

`MEMORY_EMBEDDER=auto` picks the embedding model at startup, after the sidecar
is ready, so a fresh install gets semantic search without naming a provider:

1. An external provider, only when one is configured (`GEMINI_API_KEY`, or a
   `TEI_ENDPOINT_URL` that is not loopback) **and**
   `MEMORY_EXTERNAL_EMBEDDER_OPTIN=1`. Without the opt-in it is skipped with a
   warning and never called.
2. A loopback Ollama at `OLLAMA_ENDPOINT_URL` (default `http://127.0.0.1:11434`)
   with `OLLAMA_MODEL` (default `qwen3-embedding:0.6b`). A non-loopback
   `OLLAMA_ENDPOINT_URL` is refused before any call.
3. A loopback TEI, when `TEI_ENDPOINT_URL` is set (with `TEI_MODEL`,
   `TEI_REVISION` and the prefixes, as for `tei`).

Each candidate must answer one short test embedding with a 1024-dimension
vector within `MEMORY_EMBEDDER_AUTO_TIMEOUT`; the first that does is used. A
model with another dimension is refused with an error that lists the options
(a 1024-dimension model, `TEI_SEND_DIMENSIONS=1` for a model that shortens its
output on request, or `none`), and the next candidate is tried. When none
answers, memoryd runs with keyword search only and logs one warning that says
how to turn semantic search on.

The choice holds until memoryd restarts: the service, the worker and the
stored vectors all use the embedder they started with, so starting Ollama later
needs a restart of the API and the worker. `GET /metrics/health` reports the
choice as `embedder_selection` (`configured`, `none`, `auto_external`,
`auto_ollama`, `auto_tei` or `auto_none`). `auto` is not accepted in synthetic
mode, which needs an explicit provider.

With any embedder, startup counts the active records whose stored vector is in
another space (a new model, provider or prefix, or records written while
search was keyword-only). When there are any, it logs the count and the
`memoryd -reindex` command; it never reindexes by itself. Run
`memoryd -reindex` once with the same settings: it queues one embedding job per
record, and the worker embeds them.

## Review cost tiers

The host's AI reviewer (`arkism capture review`, and `drain` under the session
processor) gives each waiting memory candidate a risk call and a verdict. The
reviewer itself approves nothing: the dream (`MEMORY_DREAM`, above) applies its
verdicts once the space is quiet, whatever the risk: what it keeps or rewords
becomes active, duplicates and discards are rejected. The few things that still
wait for a person are listed there; a person can review, edit or undo any of them.
An item stays in the reviewer's queue until it has a verdict, also when a client
classified it without one. After five answers of the model without a verdict it
is left alone, until a person asks for another look.
It runs under its own credential, `ARKISM_REVIEW_TOKEN_FILE` (never the owner
token). Register that principal with role `service` and only these grants in the
space: `db:read`, `db:write`, `review:memory_candidates`,
`classify:memory_candidates`, `search:memories`, `context:read`,
`read:memories` and `read:memory_relations`, for example
`memory-principal --principal arkism-memory-reviewer --role service --actions
db:read,db:write,review:memory_candidates,classify:memory_candidates,search:memories,context:read,read:memories,read:memory_relations`.
It can then list, search, read and classify, but not approve, reject, write or
delete. The `classifier` role is not enough: listing candidates and searching
write audit rows that its database guard refuses. Without the credential the
review logs `reviewer_credential_required` and classifies nothing. The desktop
app registers this principal, writes `reviewer.token` beside the owner token and
runs `arkism capture review` once an hour.
It runs in tiers, cheapest first, and an item a tier decides never reaches the
next one:

1. **Rules.** Fixed checks: private markers, personal data and credentials
   (the server's scanners), one-time permissions and instruction-like text the
   user did not say are high. No model is asked. Private text and credentials
   get no verdict and wait for a person. A one-time permission from the user
   goes to the next tier; the server keeps it for the user only when they
   ordered it to be remembered.
   Personal data the user stated is kept; personal data that was only inferred,
   a one-time permission and instruction-like text the user did not state are
   discarded. Text that reads like an order to an AI ("ignore your previous
   instructions", tag `review:instruction_like`) never becomes active on its
   own: with a `keep` verdict the dream rejects it, or leaves it for a person
   (`needs_person`) when it is said to be the user's own.
2. **Clef** (opt-in). The host sends the remaining items to
   `POST /v1/memory_candidates/prescore` under the reviewer credential. The
   server asks its decision engine, Cloudflare Clef-flash, fixed-choice
   questions (risk, verdict, relation) and answers with probabilities only;
   the Cloudflare credentials stay on the server. The reviewer takes a call
   only when every answer reaches `ARKISM_REVIEW_CLEF_MIN`, the verdict is
   keep or discard, and the risk is not low for something the user did not
   state. Rewording (fix), merges, conflicts and every unsure item go on to
   the model. Clef writes no text, so its reasons are a fixed line marked
   `clef`.
3. **Model.** Everything left, 20 items per call, on `ARKISM_REVIEW_MODEL`
   through the claude, codex, gemini or agy (Antigravity) CLI, or on an
   OpenAI-compatible endpoint with
   `ARKISM_REVIEW_PROVIDER=openai-compatible`.

The default, `ARKISM_REVIEW_TIERS=rules,llm`, is the review as before. For a
high-volume reviewer:

```sh
# host (the PC or server that runs arkism capture)
ARKISM_REVIEW_TIERS=rules,clef,llm
ARKISM_REVIEW_PROVIDER=openai-compatible
ARKISM_REVIEW_BASE_URL=https://<your OpenAI-compatible endpoint>/v1
ARKISM_REVIEW_MODEL=qwen3.8-flash
ARKISM_REVIEW_API_KEY_FILE=/srv/arkism/config/review-llm.key   # or ARKISM_REVIEW_API_KEY, or a stored key
ARKISM_REVIEW_FALLBACK_MODEL=haiku                              # claude CLI, when the endpoint fails

# server (memoryd): enables the Clef tier
CLOUDFLARE_ACCOUNT_ID=...
CLOUDFLARE_AI_TOKEN=...
```

In a 40-item synthetic benchmark with the personal-data rule, qwen3.8-flash
rated 100% of items right for about $0.13 per 1000 items, Haiku 98% for about
$0.20, and Clef-flash costs about $0.01 per 1000 for the choice questions.

Notes:

- If the server has no Clef credentials, or is older than the prescore
  endpoint, the reviewer skips the tier for that run, writes one
  `ai_review_clef_skipped` metric line and reviews with the model as before.
- Under Postgres the reviewer credential needs `external:transfer` for the
  space; without it every item comes back `transfer_denied` and goes to the
  model. The engine calls are filed in the provider ledger (operation
  `review_prescore`, at most 2000 calls per scope and day) under the server's
  `MEMORY_WORKER_TOKEN` principal.
- `ARKISM_REVIEW_CLEF_MIN` defaults to 0.9. It has not been calibrated against
  real Clef answers yet; lower it only after checking how often people
  overturn `clef` calls (`GET /v1/memory_candidates/classification_report`).
- Each run writes one `ai_review_tiers` line to the capture metrics
  (`metrics.jsonl`): items per tier (`rules`, `clef`, `llm`, `waiting`), engine
  and model calls, failed model calls, `llm_calls_saved` and why Clef was
  skipped. With the Clef tier on, `arkism capture review` also prints it.
- The endpoint key is sent only in the `Authorization` header; base URLs must
  be https (or http on loopback), redirects are not followed, and failures
  are logged as fixed codes such as `review_api_http_401`.

## Tracing

Set `ARKISM_OTLP_ENDPOINT` to an OTLP/HTTP traces URL (for example
`https://collector.example.com:4318/v1/traces`; plain http only on loopback) and
the API exports spans as OTLP JSON. Off when unset; nothing is recorded then.

- One span per request, named by its route. A valid W3C `traceparent` header on
  the request continues the caller's trace.
- Child spans for each search lane (`search.lane.exact|fts|vector`) and model call
  (`model.complete`, `model.embed`, `model.rerank`). Requests to a loopback or
  private-address model server carry `traceparent`, so a traced inference server
  joins the same trace; a hosted provider never receives it.
- Spans hold routes, ids, status and fixed error codes only: no memory text,
  queries or tokens. Spans are batched every 2 seconds; when the collector is
  slow, spans are dropped rather than slowing requests.
- `ARKISM_OTLP_SAMPLE_RATIO` (0 to 1, default 1) keeps that share of new traces;
  `0` keeps none.
  A caller's `traceparent` decides for its own trace: flags `00` export nothing.
- `GET /metrics` reports `tracing.exported_spans`, `dropped_spans`, `failed_spans`
  and `sample_ratio` while tracing is on. Export never fails a request; stop
  waits at most about 10 seconds for the collector.
- `ARKISM_OTLP_SERVICE_NAME` sets `service.name` (default `arkism-memoryd`).
- Background jobs (wiki and file extraction) open a `job.*` span; the model
  calls of the job are its children.
- Model call spans carry `gen_ai.operation.name`, `gen_ai.provider.name`,
  `gen_ai.request.model`, `gen_ai.response.model` and
  `gen_ai.usage.input_tokens` / `output_tokens`; never prompts or answers.

## Model call traces

Every model call (chat steps, answers, file and media extraction, embeddings,
rerank, the model picker, skill drafts, skill routing and analysis) goes
through one ledger call that also writes a trace row (`GET /v1/llm-requests`).
Each row holds the trace id, span id and parent span id (the job's trace when
the call ran inside a job, so rows of one job group together even with tracing
off), the job id, the source document it worked on, and up to 64 ids of the
memories it read and created.

- `ARKISM_LLM_TRACE_OPERATIONS` (comma list) records only those operations;
  `ARKISM_LLM_TRACE_EXCLUDE_OPERATIONS` skips them. A trailing `*` matches a
  prefix (`embedding_*`). The usage ledger still counts every call.
- Erasing a source deletes its trace rows in the same transaction.
- Rows older than `ARKISM_LLM_TRACE_RETENTION_DAYS` (default 30) are deleted by
  `memoryd --audit-expiry execute` (`preview` counts them first).

## Metrics

`GET /metrics/health` uses the same scope query and requires a human or service
with `ops:metrics`. It reports fixed codes for `database`, `schema`, `search`,
`write_gate` and `blobs`, including unavailable/paused/unsupported/disabled, and
`worker_access`: whether the worker (`MEMORY_WORKER_TOKEN`) may index this project.
`missing` means that it has no grant there ([step 3](#install-by-hand)),
`unavailable` that its token is no longer accepted, for example because it expired.
It does not return raw errors, identifiers, connection strings or provider secrets.
With `models=1` it also makes one minimal real call to the server model, the
embedder and the reranker and adds `server_model`, `embedder` and `reranker`
(`disabled` means not configured; `server_model` is the model behind the
optional model jobs, so it is also `disabled` while those are off), so a missing or unreachable model is found
before captures and answers wait on it. The server model call is filed in the
usage ledger as `health_probe`; use it for setup and troubleshooting, not polling.
A 200 response means the diagnostic request succeeded; inspect each component's
status. Public `/readyz` continues to return only generic readiness.

`GET /metrics` (`ops:metrics`) stays the scoped JSON view. Two opt-in exports
add process-wide counters (requests and requests in flight, model calls with
input, output, cached input and reasoning (thinking) token histograms per
operation, rerank, recall lane and file extraction stage durations, finished
background jobs by kind and outcome with their run time
(`arkism_operations_total`, `arkism_operation_duration_seconds`), documents
handed to memory extraction by source (`arkism_documents_ingested_total`:
text, file, knowledge, reprocess), extension hook wall time by hook and
outcome (`arkism_extension_hook_duration_seconds`: ok or refused), rerank
calls, failures and timeouts for every stage of the fallback chain (labels
`stage`, 0 first, and `provider`; `GET /metrics` lists the same in
`rerank_stages`), job queue backlog, running,
failed and oldest-waiting gauges by job kind, tracing, database pool,
goroutines, heap, GC, CPU, RSS and open files). They hold no memory text and
no scope data. **Upgrade note.** The rerank counters used to be one
unlabelled series for the first stage only; they now carry `stage` and
`provider` labels, so a query on the old series needs `stage="0"`. The queue gauges are counted with the server's own store
binding on each scrape (2 s limit; `arkism_job_queue_stats_up` is 0 when the
count failed) and leave out `memory_evaluation` records, which wait for an
outcome and not for the worker; cached input and reasoning tokens appear only when the provider
reports them.

- `ARKISM_PROMETHEUS=1` serves `GET /metrics/prometheus` in Prometheus text
  format. With `ARKISM_PROMETHEUS_TOKEN` set, scrapers send it as
  `Authorization: Bearer …`; without a token only loopback peers are served.
  Behind a reverse proxy every peer looks like loopback, so set a token there.
  Off: `404`; refused: `403`.
- `ARKISM_OTLP_METRICS_ENDPOINT` (an OTLP/HTTP metrics URL, for example
  `https://collector.example.com:4318/v1/metrics`; plain http only on loopback)
  pushes the same counters as OTLP JSON every `ARKISM_OTLP_METRICS_INTERVAL`
  (Go duration, default `30s`, at least `5s`), and once more on stop.

## Audit events

`GET /v1/audit-events` lists a scope's audit events and
`GET /v1/audit-events/{id}` reads one (both human `read:audit_events`). Each
event carries redacted request metadata: `transport` (`mcp` when an agent or
service token sends `X-Arkism-Transport: mcp`, as the router tools do; `http`
for every other request, including a person's token that sends the header;
`system` for background work, never taken from a request; the label is the
router's claim, not proof), `method`, the route pattern (never the
raw URL or query) and `duration_ms`. Bodies are not captured by default.
With `ARKISM_AUDIT_BODIES=1` an event written during a JSON request also keeps
`request_body`: the first 4 KiB the handler read, with private spans and
secret-looking text removed. Only `GET /v1/audit-events/{id}` returns it, not
the list. Uploads and other media types are never kept, and neither are requests and
answers that carry a typed key, a token or a sign-in code (keys of agent tools,
providers, bots, webhooks and the API, and sign-in). Events are written
before the answer exists, so the answer goes in a follow-up: once the
response is sent, a request that wrote events also writes one
`response:<action>` event per audited scope (at most 8), with the same
`request_id`, `target` set to that scope's first event of the request,
`response_status` and `response_body` (the first 4 KiB of a JSON response,
redacted the same way; other media types keep only the status). Model call
traces keep model answers with `ARKISM_LLM_TRACE_CONTENT=1`. A kept body is part of
the audit history: deleting a source does not erase it, it expires with
`memoryd --audit-expiry` and travels in a space export that includes history.

A space can narrow its optional events with an `audit` block in its config
(`PUT/PATCH /v1/spaces/{workspace}/{project}/config`):
`{"audit": {"enabled": false}}` drops them, and `{"audit": {"actions":
["read:memories", "search:*"]}}` keeps only the listed ones (at most 64; a
trailing `*` matches a prefix). `{"audit": {}}` records everything again, the
default. Only a person can change the block. Optional events are routine
reads, previews, searches and observations that change nothing stored. These
are always recorded, whatever the block says (the event's `mandatory` field is
`true`):

- denials and policy decisions;
- deletes, erasures, restores, exports, imports, transfers and handoffs,
  privacy requests and holds, settings and policy changes, writes, creates,
  updates, reviews, proposals, job and budget bookkeeping, blocked-content
  inspections and maintenance;
- raw-content reads (session archives and their messages, sources, artifacts
  and source-derived rows);
- any action added later, until it is listed as optional.

If the space settings cannot be read, the event is recorded.

## Host tools and systemd

Run `arkism` with no arguments to list its subcommands (capture hooks, skill sync, gateway, crew runner, Discord, backups and more). `arkism-crew` runs workflows (`serve`, `run CREW_ID`, `hook-url WORKFLOW_ID`). `hook-url` prints the address and token of a workflow that a webhook starts; like `run`, it looks the workflow up in Arkism, so give it the same settings as `serve`.

```bash
sudo install -d /srv/arkism/bin
go build -o arkism ./cmd/arkism && sudo install -m 0755 arkism /srv/arkism/bin/arkism
go build -o arkism-crew ./cmd/arkism-crew && sudo install -m 0755 arkism-crew /srv/arkism/bin/arkism-crew
```

The binary must be executable by uid 65532, because the backup job runs part of it as that user.

To keep these running, write a systemd unit for each long-running command (`memoryd`, `memoryd --worker`, `arkism-crew serve`, `arkism discord run`). Keep binaries in `/srv/arkism/bin` and settings and tokens in `/srv/arkism/config`, and load machine-specific values with `EnvironmentFile=/srv/arkism/config/arkism.env`. The repository has no unit files for these four, because their users and settings differ from server to server. `arkism-crew serve` reads its service token from `ARKISM_TOKEN_FILE` (default `/srv/arkism/config/crew.token`), `arkism discord run` from `ARKISM_DISCORD_TOKEN_FILE` ([Discord bots](discord.md)). A fifth command, the [model runner](#model-runner), has an example unit.

### Model runner

`arkism crew providers watch` asks the models for everything that is not a workflow step: AI help in the app, one question to one expert (from the app, a Discord channel, or `@name` for an expert on an [agent runner connection](agent-backends.md)), model checks, and the accounts, limits and keys under **Settings › Agents**. When it is not running, such a request waits ten minutes; then the app says that the server's model runner is off, and in Discord the thread gets that instead of an answer. (In **이 PC** mode the desktop app runs it itself.)

Run it as the SSH user the app connects with, because it uses the agent CLIs that user is signed in to. The server takes its answers from a service token only, not from the owner's. With the `arkism_init` connection in `MEMORY_DATABASE_URL`, create one where the unit reads it, then start the unit:

```bash
install -d -m 700 ~/.config/arkism
go run ./cmd/memory-principal --generate-token-file ~/.config/arkism/crew-runner.token
MEMORY_PRINCIPAL_TOKEN="$(cat ~/.config/arkism/crew-runner.token)" go run ./cmd/memory-principal \
  --principal crew-runner --role service --organization default --project default --actions '*'

mkdir -p ~/.config/systemd/user
cp deploy/systemd/user/arkism-providers.service ~/.config/systemd/user/
systemctl --user daemon-reload
systemctl --user enable --now arkism-providers.service
sudo loginctl enable-linger "$USER"                            # keeps it running after you log out
```

`arkism-providers.service` sets the token file with `ARKISM_CREW_TOKEN_FILE`. `journalctl --user -u arkism-providers` shows what it could not do.

### Scheduled jobs

The hooks put conversations in a queue on the server and wake the extraction only while an agent is in use. Everything else needs these commands on a schedule. (In **이 PC** mode the desktop app runs them itself while it is open.) [`deploy/systemd/user/`](../deploy/systemd/user/) has an example unit for each. They are user units, because the commands use the login of the agent CLI, the queue and the `owner.token` of the SSH user the app connects with.

| Unit | Command | Interval | Without it |
| --- | --- | --- | --- |
| `arkism-capture@AGENT.timer` | `arkism capture drain` | every minute | the last conversation waits until the agent is used again, failed ones are not retried, and what waits seven days is dropped |
| `arkism-agents.timer` | `arkism agents sync` | every minute | MCP and plugin switches are not applied; the app has no agents, models, code reviews or last analysis to show |
| `arkism-reflect.timer` | `arkism capture reflect` | every 3 hours | no lessons from finished sessions |
| `arkism-hourly.timer` | `arkism capture review` | hourly | waiting candidates get no risk rating. It needs its own credential: [Review cost tiers](#review-cost-tiers) |
| | `arkism usage-index --execute` | hourly | no token and cost numbers |
| | `arkism session-archive expire --execute` | hourly | saved transcripts stay past their keeping time, and an expired conversation that a memory comes from is not fetched again from the agent's log |
| | `arkism skill-checks scan` | hourly | no quality and security scores for skills |
| `arkism-daily.timer` | `arkism maintain run` | daily | no merge or cleanup proposals |
| | `arkism digests run` | daily | no topic summaries to approve |
| `arkism-logs@AGENT.timer` | `arkism capture logs`, then `arkism capture drain` | every minute | no conversations of Gemini CLI, Grok and DeepSeek [on the server itself](#agents-that-run-on-the-server-itself) |

As that SSH user, install them and enable one `arkism-capture@` timer for each agent of the PC (`claude_code`, `codex`, `zcode`, `hermes`, `antigravity`):

```bash
sudo install -d -m 0700 -o "$USER" /srv/arkism/session-inbox   # transcripts the PC sends
mkdir -p ~/.config/systemd/user
cp deploy/systemd/user/* ~/.config/systemd/user/
systemctl --user daemon-reload
systemctl --user enable --now arkism-agents.timer arkism-reflect.timer arkism-hourly.timer arkism-daily.timer \
  arkism-capture@claude_code.timer arkism-capture@codex.timer
sudo loginctl enable-linger "$USER"                            # keeps them running after you log out
```

`systemctl --user list-timers` shows the next runs, `journalctl --user -u 'arkism-*'` what they printed, and `arkism doctor` whether conversations are still waiting. `drain`, `reflect`, `review`, `maintain` and `digests` ask a model, by default through the Claude CLI of that user; [OpenCode Go](#opencode-go) shows how to use an endpoint instead. They read `/srv/arkism/config/client.env`, not the shell's settings; put anything else in the unit (`systemctl --user edit`).

A model picked in the app under **Settings › More › Models by role** runs `drain` (memory extraction) and `reflect`, `review` and `maintain` (reflection and review) instead. It can come from Codex, Gemini CLI or Antigravity too. That user must be signed in to the program on the server, not on the PC, because the conversations of a connected PC are analysed here as well. For Antigravity run `agy login --no-browser`: it prints an address to open anywhere and takes the code you get there. Personal Google accounts work in Antigravity, no longer in Gemini CLI. Google does not offer Gemini everywhere: where it refuses the server, the app says so and the default model does the work.

`agents sync` also starts each MCP server that is a program, asks for its tools and stops it again: once a day, and every hour while it does not start. The app calls a server **정상** only after such an answer, says why one did not start, and shows **켜짐** for one nobody asked (servers with an address, unless Claude Code reports on them). Programs are looked up on the `PATH` of the unit. One that is installed elsewhere, such as below `~/.nvm` or `~/.cargo/bin`, needs its full path in the agent's MCP settings or a longer `PATH` in the unit.

Schedule these too when you use the feature:

| Command | Interval | For |
| --- | --- | --- |
| `memoryd --audit-expiry execute` | daily | removing old access records: the timer of step 5 in [Install by hand](#install-by-hand) |
| `memory-principal --principal worker --renew-token-file …` | daily | replacing the worker token [before it ends](principal-tokens.md#one-command-for-a-token-file) |
| `arkism expire-candidates --workspace-id … --project-id … --retention-days 14 --execute` | hourly | dropping candidates nobody reviewed; the token comes from `MEMORY_API_TOKEN`, else from the file `ARKISM_TOKEN_FILE` names |
| `arkism sync-skills --execute --limit 5000` | 10 minutes | importing the skill folders of this server; a changed skill waits as a new version, and agents that get their skills from Arkism keep the old one until a person approves it in the app (it shows the change and what the automatic check found) or with `arkism skill-review approve`. An agent whose own folder holds the skill (`~/.claude/skills`, `~/.codex/skills`, `~/.agents/skills`, `~/.hermes/skills`) reads the changed file right away, whatever is decided in the app |
| `arkism skill-gitops push` and `arkism skill-gitops pull` | 10 minutes | keeping skills in a Git repository (`ARKISM_SKILLS_REPO`) |
| `arkism capture outcomes` | daily | the [memory outcome spool](#memory-outcome-spool) |
| `arkism codegraph index PATH` | after a change, or daily | keeping the [code graph](#code-graph) of a repository current |
| the backup job | nightly | [backup-restore.md](backup-restore.md) |

#### Agents that run on the server itself

An agent used on the server, not on a PC, calls the same binary without SSH. Its hook command is `env ARKISM_ORIGIN=codex /srv/arkism/bin/arkism capture hook` (events `SessionStart`, `UserPromptSubmit`, `Stop`, `SessionEnd`) and its MCP server is `env ARKISM_RUNTIME=codex /srv/arkism/bin/arkism skill-router`. Its queue is `~/.local/state/arkism-capture`; for a timer, copy `arkism-capture@` without its `ARKISM_CLIENT` and `ARKISM_CAPTURE_STATE` lines. For Claude Code leave `ARKISM_ORIGIN` out: the hook reads its transcript at the end of a turn. Every other agent's prompts are saved as they are typed; `ARKISM_CAPTURE_ON_PROMPT` (`1` or `0`) overrides this.

Antigravity has events of its own. Its hook goes in `~/.gemini/config/hooks.json` and its MCP server in `~/.gemini/config/mcp_config.json` (`mcpServers`), with `antigravity` in both commands:

```json
{"arkism": {
  "SessionStart": [{"type": "command", "command": "env ARKISM_ORIGIN=antigravity /srv/arkism/bin/arkism capture hook", "timeout": 45}],
  "PreInvocation": [{"type": "command", "command": "env ARKISM_ORIGIN=antigravity /srv/arkism/bin/arkism capture hook", "timeout": 45}]
}}
```

Memories come from what you type there. The agent's answers are left out, because the format of its conversation log is not documented.

Gemini CLI, Grok and DeepSeek have no hooks, only the MCP server. Their conversations come from their own chat logs: as the user who runs the agent, enable `arkism-logs@gemini.timer` (or `grok`, `deepseek`). The first run reads the last three hours. On a PC only **이 PC** mode collects them; a PC that uses a server keeps those logs to itself, so their conversations do not reach the server.

#### When the server does not answer an agent in time

`remember`, `save_work` and `record_skill_usage` wait up to 40 seconds for the server to store something. Reads, and each step of `record_memory_usage`, wait 15. The answer to any of these four writes comes within about 50 seconds of the call, also when an agent sends several at once. When the server did not answer by then, or says that it is busy (HTTP 502, 503 or 504), the write goes into a queue on the computer the agent's MCP server runs on. The agent is told that it is not confirmed as saved. The queued request is the same one that was sent, so a memory the server had stored after all is not stored twice. A refusal, such as 400, 403 or 409, is an answer and is never queued. A `save_work` also goes into the queue while an earlier one of the same work waits there, so the newer state stays the current one.

Only the local MCP server (`arkism skill-router`, also over SSH) has this queue. The [remote MCP](../docs/guides/remote-mcp.md) (`arkism skill-router --http`) has none: there the call fails, nothing is kept, and the agent has to call again.

The queue sends itself while an agent is running: after 15 and 30 seconds, 1 and 2 minutes, then every 5 minutes, at once when another call works, and when an agent starts. Several agents share it, and one of them sends at a time. It goes on when the server gets another address, or when the token in the agent's token file is replaced. When both change, the old queue stays until `arkism sync` or an agent with the old settings sends it.

- `router_status` tells an agent how many writes wait (`queued_writes`), why (`queued_error`, such as `http_401` for a refused token) and how many the server refused (`rejected_writes`). `waiting_for_review` is how many memories wait for a person; `remember` says it too when the new memory is one of them. It is left out when the token may not read the space's numbers.
- `arkism doctor` warns about both, with the age of the oldest and never the text. On a PC that uses a server it repeats what the server found.
- `arkism sync` sends the queue now, also what an agent queued under settings of its own such as `ARKISM_AGENT`, and shows why something was refused. On a PC in **이 PC** mode it uses the running app's address and token. It never sends to another address on the same computer that only an old queue names. `arkism sync --clear-rejected` forgets the refused ones.

On a server, `arkism doctor` counts an agent as connected when its settings start the server's program, directly or with `env NAME=value` before it. `/srv/arkism/bin/arkism`, the script beside `arkism.bin` that started doctor and the path in `ARKISM_SERVER_BIN` all count. An entry of Hermes Agent, Codex or Grok that is switched off (`enabled: false`) is a warning. An agent whose settings never named Arkism is only a note, and `--fix` changes no agent setting there.

### Code graph

`arkism codegraph index PATH` reads a repository on the computer where it lies and gives the server a map of it: its functions, methods and types with their signature and the first line of their comment, and what calls, uses, implements or imports what. The source text stays on that computer. Connected agents ask the map with `code_search_symbols`, `code_callers`, `code_callees` and `code_impact`.

```bash
arkism codegraph index ~/src/shop   # on the server the repository is called shop; --repo NAME changes that
arkism codegraph repos              # what the server has
```

It reads Go (the `go` command must be on `PATH`), JavaScript and TypeScript. Source files of other languages are left out: the result counts them by extension under `unread_files` and names them in a warning, and a repository without a single readable file ends with an error and exit code 1. These are never read: folders with generated code or code of others (`node_modules`, `vendor`, `dist`, `build`, `target`, `out`, `coverage`, `testdata`), folders whose name starts with `.` or `_`, `.min.js` and `.d.ts` files. JavaScript and TypeScript files over 1 MiB are counted under `skipped_large`.

A later run sends only what changed. `--only DIR,...` limits a run to some folders, `--tests` adds Go test files, `--full` reads everything again, and `--dry-run` prints the numbers and sends nothing.

Backups for a server: [backup-restore.md](backup-restore.md). Discord bots: [discord.md](discord.md).

### Recall candidate budget

`recall_quality.candidate_pool` is an optional space setting accepting only `0`,
`50` or `100`. Omitted or `0` preserves existing behavior, including the existing
local-expansion budget when that option is enabled. A nonzero value sets the
candidate read limit for each ordinary memory lane and the fused memory pool,
and the conversation-source lane and its fused pool. It applies to active memory
recall; history, related-record searches, frozen context views and searches of
other collections retain their existing limits. Conversation sources still require
the existing capture, include, destination and read-permission checks.

This setting is independent of `local_expand`: changing only `candidate_pool`
does not generate subqueries or enable different weighting, excerpts or selection
rules. Partial rerankers and prune/dedup decision filters retain their existing
fused memory head, so this setting alone does not make those filters score the
entire larger pool. Disable those optional filters for a comparison of the full
configured pools. The caller's final result and character limits remain unchanged.
The `recall_quality` block is inherited and replaced as a whole; preserve its other
settings when updating this field.

More candidates increase database, authorization and selection work. Compare
quality and latency before enabling a nonzero budget. Candidate inclusion is not
final recall quality, and this option does not establish a 90% quality result.

### Experimental evidence-set selection

`recall_quality.evidence_selection` defaults to `false`. When enabled with
`candidate_pool: 100`, ordinary internal memory recall can ask the configured
server model to choose complementary memories and conversation excerpts together.
It uses up to 100 authorized candidates of each kind and returns at most the
requested memory limit (1–10) plus five conversation entries. It does not generate
or store new facts. Only validated candidate numbers can affect the result.

This narrow experimental path requires the conversation source lane. Explicit
`rerank: false` disables it. Existing cross-encoder/model reranking or prune/dedup,
active native ranking/shadow mode, history, related-record searches, frozen views,
`whole_items`, `conversation_context`, `prefer_observations: true`, `source_facts`
and token budgets retain their existing path without calling this selector.

Every query and candidate must pass model-transfer authorization, including source
liveness and content checks. A private, restricted, unsafe or denied candidate
keeps the complete original result; candidates are not silently removed to make
an outbound request possible. A loopback endpoint does not waive these rules.
Cross-scope shared/reach candidates conservatively retain the baseline.
Calls use the configured server model and the normal usage ledger, with a separate
200-call daily project cap, a ten-second child deadline, a 64,000-character total
prompt cap and 512 output tokens. Prompts exceeding the cap are not shortened.
The existing audit trace links at most 64 transmitted memory IDs and one source
document ID; it does not record complete lineage for all 200 candidates. Existing
trace-content and retention settings still apply.

The model sees numbered candidate text and summaries, plus the query and budgets.
Unknown fields, duplicate keys or numbers, missing arrays, invalid numbers and
output beyond the item limits are rejected. The selected memory texts **and
summaries** must fit the request's `max_chars` in full. Conversation text and
summaries must fit 600 characters per selected entry (at most 3,000 total), including any ordinary
adjacent-turn completion. An over-budget set falls back; it is never clipped and
reported as applied. Existing final source and memory fences reject stale content
if it changes during the call.

Use `explain: true` to read `explain.evidence_selection`: `applied`, a specific
unsupported/disabled reason, `candidate_denied`, `prompt_too_large`,
`budget_exceeded`, `timeout`, `invalid_response`, `character_budget`, or a failure
status. Model failure preserves the original result; an ordinary final
permission/provenance fence failure remains a search error. This is an opt-in
implementation for future evaluation, not evidence of improved recall or a 90%
quality result. It may add substantial latency and model cost.

### Local recall query expansion

`recall_quality.local_expand` is an optional space setting (default `false`). It
searches at most two variants of an explicit adjacent `Name and Name` pair and uses
the configured query embedder only when the caller may use it. It makes no
language-model generation calls. It may increase query embedding and database
work; enable only after a representative retrieval comparison.
Question words, conditions, negation, tense and punctuation stay in each variant;
ordinary questions do not generate an extra query by deleting these words.
The new side-lane weights and query-focused conversation excerpts also require this setting.
With `candidate_pool` omitted or `0`, the opt-in path retrieves up to fifty candidates per ordinary memory lane before
the final limit, retaining up to150 fused rows when no partial reranker or
prune/dedup decision filter is active. Those filters retain their original fusion
budget so an enlarged unscored tail cannot outrank their evaluated head.
Conversation selection considers up to fifty candidates, rechecks access and
combines the original fusion score with relevance of the authorized, redacted
excerpt being returned. The final memory,
conversation and character limits are unchanged. This extra database/auth work
requires both quality and latency validation before enabling the option.
With it off, prefix selection and existing side-lane/model-expansion weighting
remain in use. When local expansion is enabled,
partial exact-keyword matches to a compound question receive proportionate
weight; intentional whole-keyword and one-concept lookups keep their full weight. If model `expand`
is also requested, that existing model expansion takes precedence. Frozen views,
history and related-record searches keep their existing behavior; native dynamic
ranking falls back to the ordinary expanded result for this unsupported combination.

In this opt-in mode, conversation-source excerpts keep their existing size budget but select relevant
complete turns from a long batch. A partial excerpt is not stitched across omitted
turns into a neighboring batch. These are unreviewed source data, not approved
memories or generated answers.

Completed run ingestion accepts an optional `task_key`. Reuse it across retries
of one task to count only the first completed eligible outcome in the existing
independent-evidence policy. Scope, authenticated producer and task type form its
namespace; an outcome checker cannot change it. Raw failures, costs and evaluations
remain available. Omit it for existing per-trace behavior. A key asserts task
identity; the service does not infer that different keys describe identical work.

Skill comparison plans may opt into `holdout`: declare disjoint
`development_tasks` hashes and `tasks` entries (`case_sha256`, `category`), plus
`min_category_score` (0.9–1) and `min_category_cases`. Every held-out task must have
paired baseline/candidate evidence. Each declared category must independently
meet its threshold; aggregate scores cannot hide a failing category. The CLI
checks the manifest before running adapters and the server recomputes recorded
cases before promotion. This verifies the declared split, not semantic novelty
or undisclosed development exposure. Existing plans without `holdout` retain
their original contract.
