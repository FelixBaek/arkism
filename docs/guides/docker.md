# Headless server with Docker

Runs Arkism without the desktop app: Postgres with pgvector, a local embedding model, the API, the worker and the remote MCP.

Quick start on a Linux host with Docker Engine and the Compose plugin 2.17 or newer (the same commands the `Docker server` check runs):

```sh
git clone --depth 1 https://github.com/FelixBaek/arkism.git && cd arkism
printf 'POSTGRES_PASSWORD=%s\n' "$(openssl rand -hex 16)" > deploy/docker/.env   # or copy env.example and edit it
docker compose -f deploy/docker/compose.yaml build
docker compose -f deploy/docker/compose.yaml up -d --wait --wait-timeout 1200 api worker retention mcp
curl -fsS http://127.0.0.1:8091/healthz                                          # the API answers
docker compose -f deploy/docker/compose.yaml exec api cat secrets/owner.token    # the generated owner token
```

The first start downloads the embedding model, so `up` can take several minutes. After that the stack starts in seconds and comes back after a reboot (`restart: unless-stopped`).

- `setup` runs first on every start: roles, schema and the owner, worker and agent principals. It adds what is missing and replaces a token that has ended.
- The API listens on `127.0.0.1:8091`, the remote MCP on `127.0.0.1:8787`. Bind to `0.0.0.0` (`ARKISM_API_BIND`, `ARKISM_MCP_BIND`) only behind a TLS proxy. For internet access use the `public` (Caddy) or `tunnel` profile with `ARKISM_PUBLIC=on`; see [public mode](../../guide/public-mode.md). With a reverse proxy on the host, `memoryd` sees it at the compose network's gateway, not `127.0.0.1`: pin the network's subnet and set `ARKISM_TRUSTED_PROXIES` to it (see [the trusted proxy in Docker](../../guide/public-mode.md#the-trusted-proxy-in-docker)).
- The API, the worker and the remote MCP share the network of the `embed` service, so memory text reaches the model over loopback only. When that container starts again, they start again with it: at once after `docker compose restart`, within a minute after a restart outside Compose. A server from before this was built in can stay cut off after a restart although `docker compose ps` calls it healthy. `docker compose -f deploy/docker/compose.yaml up -d --force-recreate` brings it back; the data stays.
- `MEMORY_CANDIDATE_DAILY_LIMIT` (default 50, as in the desktop app) caps AI-written memory candidates a day, assistant API `remember` calls included. `0` refuses them all. What you write or fix yourself in the app is not counted, and what you tell an agent to remember may use as much again.
- `.env` holds only the names in [env.example](../../deploy/docker/env.example). Any other server setting goes in `deploy/docker/server.env` (see below).
- `ARKISM_WORKSPACE` and `ARKISM_PROJECT` may be changed later: the next `up` gives the owner, worker and agent permission in the new space. Memories stay in the space they were saved in.
- Uploaded files, connected services, answers and the wiki need a model you choose: set `SKILL_LLM_BASE_URL`, `SKILL_LLM_MODEL` and `SKILL_LLM_API_KEY` in `server.env` ([More settings](#more-settings)), and `ARKISM_WIKI=on` for answers, topic summaries and the wiki ([all settings](../../guide/server.md#upgrade-to-the-memory-review-features), [providers](../../guide/server.md#model-providers)). What these features read is then sent to that model. The `embed` service can run one too, so the text stays on this host: `docker compose -f deploy/docker/compose.yaml exec embed ollama pull MODEL`, then `SKILL_LLM_PRESET=runner` and `SKILL_LLM_MODEL=MODEL` instead of the address and the key. Unless that container can use a graphics card, even a small model often needs longer than the 45 seconds a request may take.
- `MEMORY_MODEL_DAILY_LIMIT` in `server.env` (default 40) caps the calls each space makes a day to that model: files, connected services and wiki pages share it.
- [Connectors](../../guide/connectors.md) (Google Drive, Notion, Gmail) need the OAuth app you made: set `ARKISM_CONNECTOR_REDIRECT_URL` (`http://localhost:8091/v1/connectors/oauth/callback` on this computer, `https://<your domain>/v1/connectors/oauth/callback` in public mode) and the client ID and secret in `server.env`, and `MEMORY_CONNECTOR_SYNC=on` for scheduled runs.
- Semantic search works from the first start: the `embed` service runs `qwen3-embedding:0.6b` in Ollama, the model the desktop app uses (about 640 MB, downloaded once into the `models` volume). Memory text never leaves the host. `ARKISM_EMBEDDER=none` turns it off and downloads no model (the `embed` container still runs, because the API uses its network). `ARKISM_EMBEDDER=auto` uses the `embed` model when it answers and falls back to keyword search with a warning when it does not (see [Automatic embedder](../../guide/server.md#automatic-embedder)). The default stays `ollama`: the API already waits for the `embed` service to be healthy, so `auto` would pick the same model, but the one-time `memoryd -reindex` the API runs after an embedder change needs an embedder, so with `auto` and the model down the API container would stop and restart until the model answers.
- `api` applies new schema on start (`ARKISM_AUTO_MIGRATE=0` turns it off).
- Tokens are created in the `secrets` volume and never printed. To read one for a client:
  `docker compose -f deploy/docker/compose.yaml exec api cat secrets/owner.token` (the app), `agent.token` (agents), `mcp.token` (remote MCP callers). The first two end after 90 days: see [Renew tokens](#renew-tokens).
- `retention` deletes access records (audit events), model call traces and search traces (they hold the search questions) older than 30 days, once a day. `MEMORY_AUDIT_RETENTION_DAYS`, `ARKISM_LLM_TRACE_RETENTION_DAYS` and `ARKISM_RETRIEVAL_TRACE_RETENTION_DAYS` in `server.env` change the days for each; `0` keeps that kind for ever. Memories and their sources are never touched. An install made before this service existed starts it with the next `up -d`. This counts first what it would delete, and deletes nothing:
  `docker compose -f deploy/docker/compose.yaml exec -T api arkism-entrypoint retention`
- Back up the `db`, `secrets` and `blobs` volumes together with `.env` and `server.env` (see [Back up and restore](#back-up-and-restore)).

## More settings

Every setting in [server mode](../../guide/server.md#configuration) works here too. Put it in `deploy/docker/server.env`, one `NAME=value` a line, and run `up -d` again. The API, the worker and `retention` read this file; it needs Docker Compose 2.24 or newer. For example, a server model:

```sh
ARKISM_WIKI=on
SKILL_LLM_ENDPOINT_URL=https://api.example.com/v1/chat/completions
SKILL_LLM_API_KEY=...
SKILL_LLM_MODEL=...
```

It is also the place for the key of encrypted spaces (`MEMORY_KEK`), the time zone (`TZ`), and the settings of [connectors](../../guide/connectors.md).

The names `compose.yaml` sets itself (for example `MEMORY_EMBEDDER` or `MEMORY_CANDIDATE_DAILY_LIMIT`) win over this file; change those in `.env`. Keep both files out of Git: in a clone, add `deploy/docker/.env` and `deploy/docker/server.env` to `.git/info/exclude`.

## Renew tokens

A token stops working 90 days after it was made. It cannot be extended, only replaced, and the old one stops working at that moment. The server looks at its tokens on every start and once a day:

- `worker.token` is used inside the server only. It is replaced 30 days before it ends, and the API and the worker start again with the new one within half a minute.
- `owner.token` and `agent.token` are used in your apps and agents, so you choose the moment. For the last 30 days `docker compose -f deploy/docker/compose.yaml logs setup api` shows a warning with the days left. Make a new token, read it and enter it wherever the old one was, also in `/srv/arkism/config/owner.token` if the desktop app connects over SSH:

  ```sh
  docker compose -f deploy/docker/compose.yaml exec api arkism-entrypoint rotate owner   # or: rotate agent
  docker compose -f deploy/docker/compose.yaml exec api cat secrets/owner.token          # the new token
  ```

  If you do nothing, the server replaces the token on its last day, so the file always holds one that works. Whoever still has the old one is refused with 403 and a `detail` that says so; read the new token as above. The remote MCP takes a new `agent.token` by itself.
- `mcp.token` does not end.

The same command works after the 90 days too, replaces a token that leaked, and one that the database does not know because the `secrets` volume is from another moment. Permissions stay as they are. If it is cut off, run it again; it finishes the same rotation. A principal that you revoked with `memory-principal --revoke` stays out until you run it.

## Back up and restore

A server is three volumes and two files, and a restore needs all of them from the same moment. The `Docker server` check runs the commands below as they stand here.

- `db`: the database,
- `blobs`: the attached files. The API does not start without the folder its database was used with,
- `secrets`: the passwords, the tokens and the archive key. Without that key nobody can open the saved session originals and the encrypted spaces again,
- `deploy/docker/.env` and, if you made one, `deploy/docker/server.env`: the password of the database and your own settings, such as `MEMORY_KEK`.

For a backup every night, use the encrypted archive of [Backup and restore](../../guide/backup-restore.md#back-up-a-server-in-docker): it stops the server only for a few seconds, and [Restore into Docker](../../guide/backup-restore.md#restore-into-docker) brings it back. The way below copies the volumes as they are and stops the server while it copies. It is good before an upgrade, or to move the server to another computer with the same kind of processor. Run it in the repository folder; the copy goes next to that folder, not into it, because an image build reads everything in it:

```sh
docker compose -f deploy/docker/compose.yaml stop
(umask 077; docker run --rm --entrypoint tar -v arkism_db:/v/db:ro -v arkism_secrets:/v/secrets:ro -v arkism_blobs:/v/blobs:ro \
  pgvector/pgvector:pg17 -C /v --numeric-owner -cf - db secrets blobs > ../arkism-volumes.tar)
docker compose -f deploy/docker/compose.yaml up -d --wait --wait-timeout 1200 api worker retention mcp
```

Move `arkism-volumes.tar` and copies of `.env` and `server.env` to another computer, and keep them private: they open everything on the server. The copy also keeps what you delete later, and the server does not know of it. Delete it when you no longer need it, and [after seven days at most](../../guide/backup-restore.md#old-archives-and-finished-deletions).

To restore, you need the repository in the same version or a newer one, the copied `.env` and `server.env` in `deploy/docker`, and `arkism-volumes.tar` next to the repository folder. The volumes must be new: `docker run` refuses when one of them already holds something. Where the stack has already run, make a copy of what it holds now under another name, then remove it with `docker compose -f deploy/docker/compose.yaml down --volumes`, which deletes its data. Then:

```sh
docker compose -f deploy/docker/compose.yaml build &&
docker compose -f deploy/docker/compose.yaml create &&
docker run --rm -i --entrypoint sh -v arkism_db:/v/db -v arkism_secrets:/v/secrets -v arkism_blobs:/v/blobs pgvector/pgvector:pg17 -c '
  if [ -n "$(find /v -mindepth 2 -print -quit)" ]; then echo "a volume is not empty: nothing was restored" >&2; exit 1; fi
  tar -C /v --numeric-owner -xf -' < ../arkism-volumes.tar &&
docker compose -f deploy/docker/compose.yaml up -d --wait --wait-timeout 1200 api worker retention mcp
```

The restored server is the one of the moment of the copy, with the same tokens. What you deleted after that moment is back, so delete it again.
