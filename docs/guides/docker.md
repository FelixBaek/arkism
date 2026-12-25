# Headless server with Docker

Runs Arkism without the desktop app: Postgres with pgvector, a local embedding model, the API, the worker and the remote MCP.

Quick start on a Linux host with Docker Engine and the Compose plugin (the same commands the `Docker server` check runs):

```sh
git clone --depth 1 https://github.com/FelixBaek/arkism.git && cd arkism
printf 'POSTGRES_PASSWORD=%s\n' "$(openssl rand -hex 16)" > deploy/docker/.env   # or copy env.example and edit it
docker compose -f deploy/docker/compose.yaml build
docker compose -f deploy/docker/compose.yaml up -d --wait --wait-timeout 1200 api worker mcp
curl -fsS http://127.0.0.1:8091/healthz                                          # the API answers
docker compose -f deploy/docker/compose.yaml exec api cat secrets/owner.token    # the generated owner token
```

The first start downloads the embedding model, so `up` can take several minutes. After that the stack starts in seconds and comes back after a reboot (`restart: unless-stopped`).

- `setup` runs first on every start: roles, schema and the owner, worker and agent principals. It only adds what is missing.
- The API listens on `127.0.0.1:8091`, the remote MCP on `127.0.0.1:8787`. Bind to `0.0.0.0` (`ARKISM_API_BIND`, `ARKISM_MCP_BIND`) only behind a TLS proxy. For internet access use the `public` (Caddy) or `tunnel` profile with `ARKISM_PUBLIC=on`; see [public mode](../../guide/public-mode.md). With a reverse proxy on the host, `memoryd` sees it at the compose network's gateway, not `127.0.0.1`: pin the network's subnet and set `ARKISM_TRUSTED_PROXIES` to it (see [the trusted proxy in Docker](../../guide/public-mode.md#the-trusted-proxy-in-docker)).
- `MEMORY_CANDIDATE_DAILY_LIMIT` (default 50, as in the desktop app) caps AI-written memory candidates a day, assistant API `remember` calls included. `0` refuses them all.
- `.env` holds only the names in [env.example](../../deploy/docker/env.example). Any other server setting goes in `deploy/docker/server.env` (see below).
- `ARKISM_WORKSPACE` and `ARKISM_PROJECT` may be changed later: the next `up` gives the owner, worker and agent permission in the new space. Memories stay in the space they were saved in.
- Semantic search works from the first start: the `embed` service runs `qwen3-embedding:0.6b` in Ollama, the model the desktop app uses (about 640 MB, downloaded once into the `models` volume). Memory text never leaves the host. `ARKISM_EMBEDDER=none` turns it off and downloads no model (the `embed` container still runs, because the API uses its network). `ARKISM_EMBEDDER=auto` uses the `embed` model when it answers and falls back to keyword search with a warning when it does not (see [Automatic embedder](../../guide/server.md#automatic-embedder)). The default stays `ollama`: the API already waits for the `embed` service to be healthy, so `auto` would pick the same model, but the one-time `memoryd -reindex` the API runs after an embedder change needs an embedder, so with `auto` and the model down the API container would stop and restart until the model answers.
- `api` applies new schema on start (`ARKISM_AUTO_MIGRATE=0` turns it off).
- Tokens are created once in the `secrets` volume and never printed. To read one for a client:
  `docker compose -f deploy/docker/compose.yaml exec api cat secrets/owner.token` (the app), `agent.token` (agents), `mcp.token` (remote MCP callers).
- Tokens are valid for 90 days. The server renews its own worker token when 30 days are left; you renew the owner and agent tokens (see below).
- Back up the `db`, `secrets` and `blobs` volumes together (see below).

## More settings

Every setting in [server mode](../../guide/server.md#configuration) works here too. Put it in `deploy/docker/server.env`, one `NAME=value` a line, and run `up -d` again. The API and the worker read this file; it needs Docker Compose 2.24 or newer. For example, a server model:

```sh
ARKISM_WIKI=on
SKILL_LLM_ENDPOINT_URL=https://api.example.com/v1/chat/completions
SKILL_LLM_API_KEY=...
SKILL_LLM_MODEL=...
```

The names `compose.yaml` sets itself (for example `MEMORY_EMBEDDER` or `MEMORY_CANDIDATE_DAILY_LIMIT`) win over this file; change those in `.env`. Keep both files out of Git: in a clone, add `deploy/docker/.env` and `deploy/docker/server.env` to `.git/info/exclude`.

## Delete old logs

Audit events, model call traces and recall traces (they hold the search questions) stay until you delete them. This counts and deletes the ones older than 30 days:

```sh
docker compose -f deploy/docker/compose.yaml exec -T api arkism-entrypoint retention           # count only
docker compose -f deploy/docker/compose.yaml exec -T api arkism-entrypoint retention execute   # delete
```

Nothing runs it for you. For a daily run, add a cron line on the host with the second command and the full path of `compose.yaml`:

```
10 4 * * * docker compose -f /path/to/arkism/deploy/docker/compose.yaml exec -T api arkism-entrypoint retention execute
```

`MEMORY_AUDIT_RETENTION_DAYS`, `ARKISM_LLM_TRACE_RETENTION_DAYS` and `ARKISM_RETRIEVAL_TRACE_RETENTION_DAYS` in `server.env` change the days for each; `0` keeps that kind for ever.

## Back up and restore

Three volumes belong together: `arkism_db` (the database), `arkism_secrets` (the tokens, the database passwords and the key for stored session originals) and `arkism_blobs` (attached files). The API does not start when the files are missing or come from another database. Copy them while the stack is stopped, so that they show the same moment:

```sh
mkdir -p backup && chmod 700 backup
docker compose -f deploy/docker/compose.yaml stop
for v in db secrets blobs; do
  docker run --rm -v arkism_$v:/from:ro -v "$PWD/backup:/to" debian:bookworm-slim tar -C /from --numeric-owner -czpf /to/$v.tar.gz . || echo "backup of $v FAILED"
done
docker compose -f deploy/docker/compose.yaml up -d
```

Add your `--profile` to these commands if you use one. Copy the `backup` folder to another machine, and encrypt it: it holds every secret of the server. Keep `.env` and `server.env` with it.

To restore on a host without an Arkism stack, put `.env` and `server.env` back and unpack into new volumes before the first start:

```sh
docker compose -f deploy/docker/compose.yaml create   # makes the empty volumes
for v in db secrets blobs; do
  docker run --rm -v arkism_$v:/to -v "$PWD/backup:/from:ro" debian:bookworm-slim tar -C /to --numeric-owner -xzpf /from/$v.tar.gz || echo "restore of $v FAILED"
done
docker compose -f deploy/docker/compose.yaml up -d
```

Never unpack over a volume that is in use. Deletions made after the backup come back with it; [backup and restore](../../guide/backup-restore.md) explains how to replay them. Try a restore once on a spare machine before you rely on it: these commands have not been run in this repository's checks.

## Renew tokens

Every token stops working 90 days after it was made. The worker token is only used inside the stack, so `setup` and `api` renew it for you, also while the server keeps running; the API and the worker then start again by themselves.

The owner and agent tokens are copied to your apps and agents, so they are never replaced without you. From 30 days before the end, `docker compose -f deploy/docker/compose.yaml logs setup api` shows a warning with the days left. Then run:

```sh
docker compose -f deploy/docker/compose.yaml exec api arkism-entrypoint rotate owner   # or: rotate agent
docker compose -f deploy/docker/compose.yaml exec api cat secrets/owner.token          # the new token
```

The old token stops working at once: put the new one in every app and agent that used it, also in `/srv/arkism/config/owner.token` if the desktop app connects over SSH. The command works after the 90 days too, and permissions stay as they are. If it is cut off, run it again; it finishes the same rotation. The remote MCP of this stack reads the new agent token by itself, and `mcp.token` does not expire.
