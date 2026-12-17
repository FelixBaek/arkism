# Headless server with Docker

Runs Arkism without the desktop app: Postgres with pgvector, a local embedding model, the API, the worker and the remote MCP.

```sh
cp deploy/docker/env.example deploy/docker/.env      # set POSTGRES_PASSWORD
docker compose -f deploy/docker/compose.yaml up -d
```

- `setup` runs first on every start: roles, schema and the owner, worker and agent principals. It only adds what is missing.
- The API listens on `127.0.0.1:8091`, the remote MCP on `127.0.0.1:8787`. Bind to `0.0.0.0` (`ARKISM_API_BIND`, `ARKISM_MCP_BIND`) only behind a TLS proxy. For internet access use the `public` (Caddy) or `tunnel` profile with `ARKISM_PUBLIC=on`; see [public mode](../../guide/public-mode.md).
- Semantic search works from the first start: the `embed` service runs `qwen3-embedding:0.6b` in Ollama, the model the desktop app uses (about 640 MB, downloaded once into the `models` volume). Memory text never leaves the host. `ARKISM_EMBEDDER=none` turns it off. `ARKISM_EMBEDDER=auto` uses the `embed` model when it answers and falls back to keyword search with a warning when it does not (see [Automatic embedder](../../guide/server.md#automatic-embedder)). The default stays `ollama`: the API already waits for the `embed` service to be healthy, so `auto` would pick the same model, but the one-time `memoryd -reindex` the API runs after an embedder change needs an embedder, so with `auto` and the model down the API container would stop and restart until the model answers.
- `api` applies new schema on start (`ARKISM_AUTO_MIGRATE=0` turns it off).
- Tokens are created once in the `secrets` volume and never printed. To read one for a client:
  `docker compose -f deploy/docker/compose.yaml exec api cat secrets/owner.token` (the app), `agent.token` (agents), `mcp.token` (remote MCP callers).
- Back up the `db` and `secrets` volumes together: the archive key in `secrets` decrypts the stored session originals.
