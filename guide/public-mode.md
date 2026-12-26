# Public mode: reaching memoryd from the internet

By default `memoryd` is for your own machine and private network. An assistant app that runs in
the cloud can only call an HTTPS address on the internet, so it needs `memoryd` behind a public
domain on port 443. Public mode is the one supported way to do that.

Turn it on with `ARKISM_PUBLIC=on`. It changes nothing for a local client (the desktop app, local
agents, the worker on the same machine). Every other client is public and gets these rules:

| Rule | What happens |
| --- | --- |
| TLS only | Plain HTTP is refused with `403 tls_required`. TLS comes from `memoryd`'s own certificate or from a trusted reverse proxy that sets `X-Forwarded-Proto: https`. |
| App credentials only | Only API keys and OAuth app tokens are served. The owner, worker and other local tokens get `403` from a public address, so a leaked owner token is useless from the internet. `ARKISM_PUBLIC_ALLOW_OWNER=on` lifts this; do not use it unless you must. |
| Owner and admin routes | They need the owner, so they are reachable only from a local client. Token-free pages (the web UI, readiness, recovery, sign-in) and every `/metrics` route answer `404`, so signing in with a browser (`/app/`, [SSO](sso.md)) works only from your private network, over https. Only `/healthz`, `/livez`, the assistant API description, the OAuth endpoints and the connector sign-in callback (`GET /v1/connectors/oauth/callback`, bound by its one-time state) stay open. `ARKISM_PUBLIC_ROUTES` adds more patterns, e.g. `POST /v1/webhooks/git`. |
| Rate limits | Per address and per credential, 120 requests a minute each with a burst of half that (`ARKISM_PUBLIC_RATE_IP`, `ARKISM_PUBLIC_RATE_KEY`). Over it: `429 rate_limited` with `Retry-After`. |
| Failed sign-ins | Each `401`/`403` counts against the address, halving every ten minutes. From the 5th the address pauses for 1, 2, 4… seconds; at the 20th it is locked out for 15 minutes (`429 too_many_failures`). |
| Body size | At most 1 MiB per request (`ARKISM_PUBLIC_MAX_BODY`, in bytes). |
| CORS | Off: no `Access-Control-*` headers, and preflight requests get `403`. Call the API from a server, not from a web page. |
| Headers | `Strict-Transport-Security`, a `default-src 'none'` content security policy, `X-Frame-Options: DENY`, `nosniff`, `no-referrer`, `no-store`. |
| Errors | A `5xx` answer carries only a generic code, never detail. |

`memoryd` refuses to start in public mode without TLS: set either `ARKISM_PUBLIC_TLS_CERT` and
`ARKISM_PUBLIC_TLS_KEY`, or `ARKISM_TRUSTED_PROXIES`. Recovery mode (`--recovery`) refuses public
mode altogether.

## Which clients are local

A client is local only when all of these hold:

- it connects straight to `memoryd`: the request carries no forwarding header (`Forwarded`,
  `X-Forwarded-For`, `X-Forwarded-Proto`, `X-Forwarded-Host`, `X-Real-IP`, `CF-Connecting-IP`,
  `True-Client-IP` or the `ARKISM_CLIENT_IP_HEADER` header);
- it connects from loopback (`127.0.0.1`, `::1`), or from a range listed in
  `ARKISM_PUBLIC_LOCAL_NETWORKS` (comma-separated addresses and CIDR ranges, empty by default).

Everything else is public. In particular:

- **A request through a reverse proxy is always public**, whatever address its headers name. A
  header can say who the client is, never vouch that it is local, so a client that writes
  `X-Forwarded-For: 127.0.0.1` or `CF-Connecting-IP: 127.0.0.1` gets nothing more.
- **A private-network address is public unless you list it.** A reverse proxy in Docker, or one on
  the host in front of a Docker container, reaches `memoryd` from a private address such as the
  bridge gateway `172.18.0.1`, not from loopback. Listing private ranges in
  `ARKISM_PUBLIC_LOCAL_NETWORKS` lets a desktop app on your LAN in as local; only list ranges the
  internet cannot reach through a proxy that drops forwarding headers.

A proxy on the same machine that forwards to `127.0.0.1` must set `X-Forwarded-For` (nginx does not
by default; see recipe C). Without it, its requests look like the desktop app's.

## Which address is the client

For a public client `memoryd` still needs an address, for rate limits and lockouts, and needs to
know the request came over HTTPS. It reads `X-Forwarded-For` and `X-Forwarded-Proto` only when the
connection comes from an address in `ARKISM_TRUSTED_PROXIES` (a comma-separated list of addresses
and CIDR ranges). It then takes the right-most address that is not itself a trusted proxy, so
anything a client writes to the left is ignored. A connection from anyone else is judged by its own
address and counts as HTTPS only if `memoryd` terminated TLS itself, so a proxy you forgot to trust
gets `403 tls_required`, never owner access. One exception: the OAuth routes also accept these headers
from loopback, because the [remote MCP router](../docs/guides/remote-mcp.md) forwards them there.

Behind Cloudflare, set `ARKISM_CLIENT_IP_HEADER=CF-Connecting-IP`. The header is read only from a
trusted proxy and only picks the address for rate limits. A trusted proxy forwards it from anyone
who reaches it, so let only Cloudflare reach your proxy (firewall it to Cloudflare's address
ranges) or use a tunnel; otherwise a client can choose its own rate-limit address.

### The trusted proxy in Docker

`memoryd` sees the proxy at the address it has on the compose network:

| Proxy | Address `memoryd` sees |
| --- | --- |
| Caddy or cloudflared from the compose file | the container's address on the compose network |
| nginx (or another proxy) on the host, forwarding to the published port `127.0.0.1:8091` | the compose network's gateway, e.g. `172.18.0.1` |

The compose default `ARKISM_TRUSTED_PROXIES=172.16.0.0/12` covers Docker's default networks.
Docker picks the subnet when it creates the network, so pin it and trust exactly that range. In a
`compose.override.yaml` next to `compose.yaml`:

```yaml
networks:
  default:
    ipam:
      config:
        - subnet: 172.30.91.0/24   # gateway 172.30.91.1
```

then `ARKISM_TRUSTED_PROXIES=172.30.91.0/24` in `.env`. Changing the subnet of an existing network
needs `docker compose down` first (the volumes stay). Check it with
`docker network inspect arkism_default --format '{{json .IPAM.Config}}'`.
Trusting `127.0.0.1` has no effect in Docker: no proxy reaches the container from its loopback.

All limits live in one `memoryd` process and start over when it restarts.

## Recipes

Each recipe needs a domain name you control. Arkism does not create DNS records, certificates or
tunnels for you. In the examples, `arkism.example.com` stands for your name.

### A. Docker with Caddy (automatic HTTPS on 443)

1. Point an `A` (and `AAAA`, if you have IPv6) record for `arkism.example.com` at the server. Open
   ports 80 and 443.
2. In `deploy/docker/.env`:

   ```sh
   ARKISM_PUBLIC=on
   ARKISM_DOMAIN=arkism.example.com
   ARKISM_ACME_EMAIL=you@example.com   # optional, for certificate notices
   ```

3. Start with the `public` profile:

   ```sh
   docker compose -f deploy/docker/compose.yaml --profile public up -d
   ```

Caddy ([`deploy/docker/Caddyfile`](../deploy/docker/Caddyfile)) gets and renews the certificate
and forwards to the API on the compose network, which is the default trusted proxy range
(`172.16.0.0/12`; pin it as described above). Keep `ARKISM_API_BIND` at `127.0.0.1`.

In public mode the owner routes answer only to a local client. Inside the stack the worker and the
remote MCP reach the API on loopback, so they keep working. From the host, a request to the
published port arrives from the compose gateway and is public: run owner calls inside the API
container (`docker compose exec api curl http://127.0.0.1:8091/...`), or list the gateway in
`ARKISM_PUBLIC_LOCAL_NETWORKS` (only if every proxy on the host sets `X-Forwarded-For`).

### B. Docker with a Cloudflare Tunnel (no open ports)

1. Create a tunnel in the Cloudflare dashboard and add a public hostname `arkism.example.com` with
   the service `http://embed:8091`. Copy the tunnel token.
2. In `deploy/docker/.env`:

   ```sh
   ARKISM_PUBLIC=on
   CLOUDFLARE_TUNNEL_TOKEN=...
   ARKISM_CLIENT_IP_HEADER=CF-Connecting-IP
   ```

3. Start with the `tunnel` profile:

   ```sh
   docker compose -f deploy/docker/compose.yaml --profile tunnel up -d
   ```

The tunnel connects outward, so no port is open on the server, and Cloudflare serves HTTPS.

### C. An existing reverse proxy plus a Cloudflare DNS record

Use this when the server already runs a reverse proxy (nginx, Nginx Proxy Manager, Traefik…) for
other sites on the same domain.

1. In Cloudflare DNS, add an `A` record `arkism` pointing at the server, **proxied** (orange
   cloud).
2. In Cloudflare SSL/TLS, use **Full (strict)**. The proxy needs a valid certificate for
   `arkism.example.com`: a Let's Encrypt certificate (DNS challenge) or a Cloudflare origin
   certificate.
3. In the reverse proxy, add a host `arkism.example.com` that forwards to `memoryd`
   (`http://127.0.0.1:8091`, or the address `ARKISM_API_BIND`/`--listen` gives it). The proxy must
   set `X-Forwarded-For` and `X-Forwarded-Proto`. nginx sends neither by default:

   ```nginx
   location / {
       proxy_pass http://127.0.0.1:8091;
       proxy_set_header Host $host;
       proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
       proxy_set_header X-Forwarded-Proto $scheme;
       proxy_buffering off;
       client_max_body_size 1m;
   }
   ```

   Turn off any caching for this host. When assistants also sign in to the remote MCP on this host, its
   paths go to the MCP router instead: [the locations to add](../docs/guides/remote-mcp.md#1-give-the-router-a-public-https-address).
4. Start `memoryd` with the proxy's address as `memoryd` sees it:

   ```sh
   ARKISM_PUBLIC=on
   ARKISM_CLIENT_IP_HEADER=CF-Connecting-IP
   # memoryd on the host:
   ARKISM_TRUSTED_PROXIES=127.0.0.1
   # memoryd in the Docker stack (deploy/docker/.env), with the subnet pinned as above:
   ARKISM_TRUSTED_PROXIES=172.30.91.0/24
   ```

   In Docker the host proxy arrives from the compose network's gateway, not from `127.0.0.1`
   (see [the trusted proxy in Docker](#the-trusted-proxy-in-docker)).
5. Firewall ports 80 and 443 to Cloudflare's address ranges so nobody can reach the proxy around
   Cloudflare.

### D. memoryd terminates TLS itself

Set `ARKISM_PUBLIC_TLS_CERT` and `ARKISM_PUBLIC_TLS_KEY` to PEM files and `--listen :443`. You
renew the certificate yourself and restart `memoryd`. Recipes A to C are easier to keep running.

## Check it

From a machine outside your network:

```sh
curl -sS https://arkism.example.com/healthz                  # 200
curl -sS http://arkism.example.com/healthz                   # redirect or 403 tls_required
curl -sS -H "Authorization: Bearer $OWNER_TOKEN" \
  "https://arkism.example.com/v1/memories?workspace_id=default&project_id=default"   # 403
curl -sS -H "CF-Connecting-IP: 127.0.0.1" -H "Authorization: Bearer $OWNER_TOKEN" \
  "https://arkism.example.com/v1/memories?workspace_id=default&project_id=default"   # 403
curl -sS https://arkism.example.com/metrics                  # 404
```
