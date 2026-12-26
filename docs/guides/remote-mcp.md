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
Tailscale Funnel, ngrok). Forward three paths of it to the router; the assistant needs all of them:

| Path | What it is |
| --- | --- |
| `/mcp` | the MCP endpoint |
| `/.well-known/oauth-…` | what tells the assistant where to sign in |
| `/oauth/…` | registration, the consent page and the tokens |

Nothing else has to be public. Leave the app and the memory server on your private network: that is
where you allow a connection.
The proxy must set `X-Forwarded-For` and `X-Forwarded-Proto` (nginx does not by default): the server
limits sign-up requests per client address, and with [public mode](../../guide/public-mode.md) on it
refuses `/oauth/...` requests that did not come over https.

For nginx, with the router on `127.0.0.1:8787`:

```nginx
server {
    listen 443 ssl;   # 203.0.113.10:443 when another program on this machine holds 443 on some address
    server_name arkism.example.com;
    ssl_certificate     /etc/letsencrypt/live/arkism.example.com/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/arkism.example.com/privkey.pem;
    client_max_body_size 1m;

    # nginx drops these for a location that sets a header of its own
    proxy_set_header Host $host;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_set_header X-Forwarded-Proto $scheme;
    proxy_buffering off;
    proxy_read_timeout 300s;

    # the remote MCP router
    location = /mcp              { proxy_pass http://127.0.0.1:8787; }
    location /.well-known/oauth- { proxy_pass http://127.0.0.1:8787; }
    location /oauth/             { proxy_pass http://127.0.0.1:8787; }

    # everything else
    location / { return 404; }
}
```

When the same host also serves the [assistant API](../../guide/assistant-api-keys.md), send the rest to
the memory server, and only with [public mode](../../guide/public-mode.md) on:

```nginx
    location / { proxy_pass http://127.0.0.1:8091; }
```

The address must answer on port 443 from the internet. A login page, a bot check or an address filter
in front of these three paths stops the assistant, which signs in through them itself. If a content
delivery network stands in front, have nginx take the client's address from it (`real_ip_header`);
otherwise every client behind one of its machines counts as the same one.

### 2. Turn OAuth on in both processes

Set the same two variables for the memory server (`memoryd`) and for the router:

```sh
export ARKISM_MCP_OAUTH=on
export ARKISM_PUBLIC_URL=https://arkism.example.com   # the origin only; no path
```

`ARKISM_PUBLIC_URL` must use `https` (plain `http` is accepted only on a loopback host, for tests).
In the [Docker stack](docker.md) both lines go in `deploy/docker/.env`, which hands them to both
containers; then run `docker compose -f deploy/docker/compose.yaml up -d`. Changing
`ARKISM_PUBLIC_URL` later ends every connection: tokens are valid for one address only.
Set `MEMORY_WORKER_TOKEN` on the memory server as well so a revoked or reused token is recorded in
the audit log. The static `ARKISM_MCP_HTTP_TOKEN_FILE` token keeps working for your own agents.

### 3. Add the connector in the assistant

Give the assistant `https://arkism.example.com/mcp` as the connector URL. It registers itself and
opens Arkism's consent page, which shows a six-digit number and waits. Then:

1. Open the Arkism app where you are signed in, on this device or another one.
2. Go to **Settings > Connections**. Review also has a row that leads there.
3. Compare the number and the address the answer goes to. The name is only what the assistant calls itself.
4. Choose read only or read and write, and press **Allow**. The consent page goes on by itself.

Refuse a request you did not start, whatever its name says, and read the host name to its end: the part just
before the first `/` tells whose it is. The assistant gets the space that is open in the app; the
connection page names it once you allowed. A sign-in address with `workspace_id` and `project_id` asks for
that one space. Its page tells you which space to open in the app, and the request shows only there. The
connector URL cannot name a space.

When several people on the server may allow connections, the app shows such a request without its number
and asks the person to type the one on their page. Five wrong numbers hide the request from whoever typed
them. Anyone who may allow a request may also refuse it.

A request ends after ten minutes, is answered once, and only the browser that opened it can take the
answer to the assistant. One address can have three requests waiting and the server thirty. When all thirty
places are taken, the network with the most requests loses its oldest one; refusing requests in the app
frees their places at once, and **Refuse all** appears when more than three wait. Waiting requests are kept
in memory, so a restart of the memory server ends them. Allowing and refusing are both in the access records.

A return address must be plain ASCII: a client with an international host name registers its `xn--` form.

Without the app, open **Can't use the app?** on the page and paste the owner token there. It is checked
once and never stored or handed to the assistant.

The page is in Korean or English, by the browser's language. An assistant that registers with a client secret is registered as a public
client without one (`token_endpoint_auth_method` `none`); PKCE protects its sign-in.

Nothing is connected without your answer. Each approval is its own grant, limited to one space:

- **Read only**: recall and search memories, digests, the wiki, documents, skills and work checkpoints.
- **Read and write**: adds remembering (what you tell the assistant to remember is saved at once, except what looks like a password or key and standing rules, which wait for you; what it notices itself becomes a candidate that the AI review activates or holds for you), proposals (directives,
  mental models, edits, invalidations, changes), saving work checkpoints and recording skill use.

Workflows, extension tools, code tools and tools that act on this machine are never offered. Uploading
documents (`add_document`) is offered only in a space whose MCP tool list names `add_document`, as for
any agent. Knowledge search (`search_knowledge`) works per agent, so it is offered only when the client
sends `X-Arkism-Agent` and the server has knowledge files.
Access tokens last an hour and are refreshed with rotating refresh tokens; only their SHA-256 digests
are stored. A reused refresh token or authorization code revokes the whole grant.

### 4. See and end connections

**Settings > Connections** in the app lists the connections of the open space with the day each was last
used, and **Disconnect** ends one. A script uses the API:

```sh
curl -H "Authorization: Bearer $OWNER_TOKEN" \
  "$ARKISM_URL/v1/oauth/grants?workspace_id=default&project_id=default"
curl -X POST -H "Authorization: Bearer $OWNER_TOKEN" -H "Content-Type: application/json" \
  -d '{"scope":{"workspace_id":"default","project_id":"default"}}' \
  "$ARKISM_URL/v1/oauth/grants/GRANT_ID/revoke"
```

Ending a connection takes effect on the next request. Erasing or renaming a space revokes its connections, and
an assistant that calls the revocation endpoint ends its own grant. Clients register by dynamic client
registration; client ID metadata documents are not supported yet.
