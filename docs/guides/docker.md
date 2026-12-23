# Headless server with Docker

Runs Arkism without the desktop app: Postgres with pgvector, a local embedding model, the API, the worker and the remote MCP.

Quick start on a Linux host with Docker Engine and the Compose plugin (the same commands the `Docker server` check runs):

```sh
git clone --depth 1 https://github.com/FelixBaek/arkism.git && cd arkism
printf 'POSTGRES_PASSWORD=%s\n' "$(openssl rand -hex 16)" > deploy/docker/.env   # or copy env.example and edit it
docker compose -f deploy/docker/compose.yaml build
docker compose -f deploy/docker/compose.yaml up -d --wait --wait-timeout 1200 api worker retention mcp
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
- `retention` deletes access records (audit events) and model call and search traces older than 30 days, once a day. Set `MEMORY_AUDIT_RETENTION_DAYS`, `ARKISM_LLM_TRACE_RETENTION_DAYS` or `ARKISM_RETRIEVAL_TRACE_RETENTION_DAYS` in `.env` for another number of days; `0` keeps them all. Memories and their sources are never touched. An install made before this service existed starts it with the next `up -d`; to see first what it would delete:
  `docker compose -f deploy/docker/compose.yaml run --rm --entrypoint sh retention -c 'MEMORY_DATABASE_URL="postgres://arkism_init:$(cat secrets/init.pass)@db:5432/arkism?sslmode=disable" memoryd -audit-expiry preview'`.
- Back up the `db`, `secrets` and `blobs` volumes together: `blobs` holds uploaded files, and the archive key in `secrets` decrypts the stored session originals.
