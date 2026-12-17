# Public mode: reaching memoryd from the internet

By default `memoryd` is for your own machine and private network. An assistant app that runs in
the cloud can only call an HTTPS address on the internet, so it needs `memoryd` behind a public
domain on port 443. Public mode is the one supported way to do that.

Turn it on with `ARKISM_PUBLIC=on`. It changes nothing for a client on loopback or a private
network (the desktop app, local agents, the worker). A client whose address is public gets these
rules:

| Rule | What happens |
| --- | --- |
| TLS only | Plain HTTP is refused with `403 tls_required`. TLS comes from `memoryd`'s own certificate or from a trusted reverse proxy that sets `X-Forwarded-Proto: https`. |
| App credentials only | Only API keys and OAuth app tokens are served. The owner, worker and other local tokens get `403` from a public address, so a leaked owner token is useless from the internet. `ARKISM_PUBLIC_ALLOW_OWNER=on` lifts this; do not use it unless you must. |
| Owner and admin routes | They need the owner, so they are reachable only from loopback or a private network. Token-free pages (the web UI, metrics, readiness, recovery, sign-in) answer `404`. Only `/healthz`, `/livez`, the assistant API description, the OAuth endpoints and the connector sign-in callback (`GET /v1/connectors/oauth/callback`, bound by its one-time state) stay open. `ARKISM_PUBLIC_ROUTES` adds more patterns, e.g. `POST /v1/webhooks/git`. |
| Rate limits | Per address and per credential, 120 requests a minute each with a burst of half that (`ARKISM_PUBLIC_RATE_IP`, `ARKISM_PUBLIC_RATE_KEY`). Over it: `429 rate_limited` with `Retry-After`. |
| Failed sign-ins | Each `401`/`403` counts against the address, halving every ten minutes. From the 5th the address pauses for 1, 2, 4… seconds; at the 20th it is locked out for 15 minutes (`429 too_many_failures`). |
| Body size | At most 1 MiB per request (`ARKISM_PUBLIC_MAX_BODY`, in bytes). |
| CORS | Off: no `Access-Control-*` headers, and preflight requests get `403`. Call the API from a server, not from a web page. |
| Headers | `Strict-Transport-Security`, a `default-src 'none'` content security policy, `X-Frame-Options: DENY`, `nosniff`, `no-referrer`, `no-store`. |
| Errors | A `5xx` answer carries only a generic code, never detail. |

`memoryd` refuses to start in public mode without TLS: set either `ARKISM_PUBLIC_TLS_CERT` and
`ARKISM_PUBLIC_TLS_KEY`, or `ARKISM_TRUSTED_PROXIES`. Recovery mode (`--recovery`) refuses public
mode altogether.

## Which address is the client

`memoryd` reads `X-Forwarded-For` and `X-Forwarded-Proto` only when the connection comes from an
address in `ARKISM_TRUSTED_PROXIES` (a comma-separated list of addresses and CIDR ranges). It then
takes the right-most address that is not itself a trusted proxy, so anything a client writes to
the left is ignored. A connection from anyone else is judged by its own address, whatever headers
it sends.

Behind Cloudflare, set `ARKISM_CLIENT_IP_HEADER=CF-Connecting-IP`. The header is read only from a
trusted proxy, but a trusted proxy forwards it from anyone who reaches it, so let only Cloudflare
reach your proxy (firewall it to Cloudflare's address ranges) or use a tunnel.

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
(`172.16.0.0/12`). Keep `ARKISM_API_BIND` at `127.0.0.1`.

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
   (`http://127.0.0.1:8091`, or the address `ARKISM_API_BIND`/`--listen` gives it). Keep the
   proxy's default `X-Forwarded-For` and `X-Forwarded-Proto` headers. Turn off any caching for this
   host and allow at least 1 MiB request bodies.
4. Start `memoryd` with:

   ```sh
   ARKISM_PUBLIC=on
   ARKISM_TRUSTED_PROXIES=127.0.0.1        # the proxy's address as memoryd sees it
   ARKISM_CLIENT_IP_HEADER=CF-Connecting-IP
   ```

   If the proxy runs in Docker, `memoryd` sees the container's address: use its network range,
   e.g. `172.16.0.0/12`.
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
```
