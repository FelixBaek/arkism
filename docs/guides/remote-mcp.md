# Remote MCP

An agent on another machine can use Arkism's tools over MCP Streamable HTTP, without a local client.

```sh
export ARKISM_URL=http://127.0.0.1:18091            # the memory server
export ARKISM_TOKEN_FILE=/path/to/agent.token      # this gateway's own credential
export ARKISM_WORKSPACE=... ARKISM_PROJECT=... ARKISM_USER=...
export ARKISM_MCP_HTTP_TOKEN_FILE=/path/to/mcp.token  # what callers send; at least 16 characters
arkism skill-router --http 127.0.0.1:8787
```

The agent connects to `http://HOST:8787/mcp` with `Authorization: Bearer <content of mcp.token>`.

- `initialize` returns an `Mcp-Session-Id`; send it with every later request. `DELETE /mcp` ends it.
- `X-Arkism-Project` and `X-Arkism-Agent` choose the project and agent of one request.
- A browser `Origin` other than localhost is refused. Put a TLS proxy in front before exposing it beyond one machine.
- Requests are handled one at a time.
