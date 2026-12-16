# Headless server with Docker

Runs Arkism without the desktop app: Postgres with pgvector, a local embedding model, the API, the worker and the remote MCP.

```sh
cp deploy/docker/env.example deploy/docker/.env      # set POSTGRES_PASSWORD
docker compose -f deploy/docker/compose.yaml up -d
```

- `setup` runs first on every start: roles, schema and the owner, worker and agent principals. It only adds what is missing.
- The API listens on `127.0.0.1:8091`, the remote MCP on `127.0.0.1:8787`. Bind to `0.0.0.0` (`ARKISM_API_BIND`, `ARKISM_MCP_BIND`) only behind a TLS proxy.
- Semantic search works from the first start: the `embed` service runs `qwen3-embedding:0.6b` in Ollama, the model the desktop app uses (about 640 MB, downloaded once into the `models` volume). Memory text never leaves the host. `ARKISM_EMBEDDER=none` turns it off.
- `api` applies new schema on start (`ARKISM_AUTO_MIGRATE=0` turns it off).
- Tokens are created once in the `secrets` volume and never printed. To read one for a client:
  `docker compose -f deploy/docker/compose.yaml exec api cat secrets/owner.token` (the app), `agent.token` (agents), `mcp.token` (remote MCP callers).
- Back up the `db` and `secrets` volumes together: the archive key in `secrets` decrypts the stored session originals.
