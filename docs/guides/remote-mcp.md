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
  Each session keeps its own loaded skills and skill versions, so a new session gets a newly approved
  version. A session ends after 24 idle hours, or earlier when 1,024 newer ones are open; its next
  request then gets 404, and the client sends `initialize` again.
- `X-Arkism-Project` and `X-Arkism-Agent` choose the project and agent of one request.
- Leave `ARKISM_RUNTIME` unset here. It names one program, and this router serves many: every caller would
  carry that name and lose the skills that do not fit that program. Without it, `record_skill_usage` files
  the use under `mcp_client`.
- A browser `Origin` other than localhost is refused. Put a TLS proxy in front before exposing it beyond one machine.
- Concurrent requests are accepted and run one tool call at a time: the tools keep process-wide state (the space and the credential), so a request waits for the one before it rather than seeing its space.

## Connecting cloud assistants (Meta Muse, claude.ai, ChatGPT)

Cloud assistants that take custom connectors only through OAuth sign in with OAuth 2.1 instead of the
static token. Arkism follows the MCP Authorization specification: protected resource metadata
(RFC 9728), authorization server metadata (RFC 8414), dynamic client registration (RFC 7591), the
authorization code flow with PKCE (S256), and resource indicators (RFC 8707). It is off unless you
turn it on; with it off nothing above changes.

### 1. Give the router a public HTTPS address

The assistant's servers call Arkism from the internet, so the router needs an `https://` origin they
can reach, such as a reverse proxy (Caddy, nginx) with a certificate or a tunnel (Cloudflare Tunnel,
Tailscale Funnel, ngrok). Forward the whole origin to the router, not only `/mcp`: the assistant also
reads `/.well-known/...` and `/oauth/...` there. Keep the memory server itself on loopback.
The proxy must set `X-Forwarded-For` and `X-Forwarded-Proto` (nginx does not by default): the server
limits sign-up requests per client address, and with [public mode](../../guide/public-mode.md) on it
refuses `/oauth/...` requests that did not come over https.

### 2. Turn OAuth on in both processes

Set the same two variables for the memory server (`memoryd`) and for the router:

```sh
export ARKISM_MCP_OAUTH=on
export ARKISM_PUBLIC_URL=https://arkism.example.com   # the origin only; no path
```

`ARKISM_PUBLIC_URL` must use `https` (plain `http` is accepted only on a loopback host, for tests).
Set `MEMORY_WORKER_TOKEN` on the memory server as well so a revoked or reused token is recorded in
the audit log. The static `ARKISM_MCP_HTTP_TOKEN_FILE` token keeps working for your own agents.

### 3. Add the connector in the assistant

Give the assistant `https://arkism.example.com/mcp` as the connector URL. It registers itself and
opens Arkism's consent page, where you:

- check the assistant's name, its return address and the access it asks for;
- paste your owner token (it is checked once and never stored or handed to the assistant);
- choose the workspace and space it may use, and read-only or read and write.

The page is in Korean or English, by the browser's language. After a mistyped token it shows the form
again with the reason. An assistant that registers with a client secret is registered as a public
client without one (`token_endpoint_auth_method` `none`); PKCE protects its sign-in.

Nothing is approved without that page. Each approval is its own grant, limited to one space:

- **Read only**: recall and search memories, digests, the wiki, documents, skills and work checkpoints.
- **Read and write**: adds remembering (what you tell the assistant to remember is saved at once; what it notices itself becomes a candidate that the AI review activates or holds for you), proposals (directives,
  mental models, edits, invalidations, changes), saving work checkpoints and recording skill use.

Workflows, extension tools, code tools and tools that act on this machine are never offered. Uploading
documents (`add_document`) is offered only in a space whose MCP tool list names `add_document`, as for
any agent. Knowledge search (`search_knowledge`) works per agent, so it is offered only when the client
sends `X-Arkism-Agent` and the server has knowledge files.
Access tokens last an hour and are refreshed with rotating refresh tokens; only their SHA-256 digests
are stored. A reused refresh token or authorization code revokes the whole grant.

### 4. See and revoke connections

The owner lists a space's connections and revokes one with the API (the desktop app has no screen
for this yet):

```sh
curl -H "Authorization: Bearer $OWNER_TOKEN" \
  "$ARKISM_URL/v1/oauth/grants?workspace_id=default&project_id=default"
curl -X POST -H "Authorization: Bearer $OWNER_TOKEN" -H "Content-Type: application/json" \
  -d '{"scope":{"workspace_id":"default","project_id":"default"}}' \
  "$ARKISM_URL/v1/oauth/grants/GRANT_ID/revoke"
```

Revoking takes effect on the next request. Erasing or renaming a space revokes its connections, and
an assistant that calls the revocation endpoint ends its own grant. Clients register by dynamic client
registration; client ID metadata documents are not supported yet.
