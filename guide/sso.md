# Person sign-in (SSO)

People can sign in to the desktop app (or any client of the HTTP API) with
their company identity instead of pasting a token. memoryd supports any
OpenID Connect provider: Okta, Microsoft Entra ID, Keycloak, Google Workspace,
Auth0 and others that publish `/.well-known/openid-configuration`.

Sign-in never creates principals. Each role is an ordinary principal you
register with `memory-principal` ([Principal token lifecycle](principal-tokens.md));
a successful sign-in hands back the token of the principal the person's role
maps to.

## How it works

1. The app calls `POST /v1/auth/oidc/start` with its redirect URI and a PKCE
   S256 code challenge. memoryd reads the provider's discovery document, keeps
   a fresh `state` and `nonce` for ten minutes, and returns the provider's
   authorization URL.
2. The person signs in at the provider, which redirects back to the app with a
   code.
3. The app calls `POST /v1/auth/oidc` with the code, its code verifier, the
   state and the same redirect URI. memoryd:
   - accepts each state once, and checks the verifier against the challenge;
   - redeems the code at the provider's token endpoint (with the client secret
     when one is configured);
   - checks the ID token signature against the provider's JWKS (RS256/384/512,
     PS256/384, ES256/384; `none` and HMAC are refused), then `iss`, `aud`
     (and `azp` with several audiences), `exp`, `iat` and the `nonce`, allowing
     one minute of clock skew, and refuses a nonce it has already accepted;
   - admits the person and returns
     `{token, email, role, principal_id, workspace_id, project_id}`: the principal
     the token belongs to, which a browser sends as `user_id`, and
     `MEMORY_SIGNIN_AUDIT_SCOPE`, the space it opens.

`GET /v1/auth/oidc` returns the provider name, issuer, client ID,
authorization endpoint and scopes (never the secret). All three routes answer
404 while sign-in is off and are rate limited.

## Roles

| Role | Typical principal |
|---|---|
| `owner` | `--role human --actions '*'` (everything in the project) |
| `member` | `--role human` with the actions your team uses day to day |
| `read-only` | `--role human` with read and search actions only, see the list below |

A role that lists its actions needs every one its screens ask for. This list opens
the app for reading and searching; with it nobody can add, change, approve or
delete anything:

```bash
memory-principal --principal team:reader --role human --organization default --project default \
  --actions 'context:read,search:memories,search:skill_versions,retrieve:knowledge,read:memories,read:memory_at,read:memory_list,read:memory_relations,read:sources,read:artifacts,read:entities,read:observations,read:mental_models,read:directives,read:topic_digests,read:user_digests,read:usage,read:skills,read:skill_versions,read:skill_evidence,read:agent_tools,read:wiki_pages,read:wiki_links,read:knowledge_sources,read:knowledge_documents,read:work_checkpoints,external:embedding,external:transfer'
```

`external:embedding` and `external:transfer` are for searching by meaning, which
hands the question to the embedding model. The review queue, session records,
workflows and server operations stay closed. To open more, register the principal
again with the same token and a longer list: the list replaces the old one. A
refused call is in the audit log as `policy:deny:<action>`, the action to add.

People who share a role share one principal, and see the memories the project
shares. With `--users management:owner` the app opens the owner's own memories to
them instead (see [User scopes](principal-tokens.md#user-scopes)). A read leaves use
and audit records; that is no permission to change a memory.

A person's role is the highest role any value of their groups claim maps to
(`MEMORY_OIDC_GROUP_ROLES`). Someone no group maps is admitted with
`MEMORY_OIDC_DEFAULT_ROLE` when their e-mail is in `MEMORY_OIDC_ALLOWED_EMAILS`
or its domain is in `MEMORY_OIDC_ALLOWED_DOMAINS`; for that, the ID token must
say `email_verified: true` unless `MEMORY_OIDC_EMAIL_VERIFIED=optional`. A
role with no token configured cannot sign in.

## Configuration

Setting any `MEMORY_OIDC_*` variable turns generic sign-in on; memoryd then
refuses to start until the configuration is complete.

| Name | Meaning |
|---|---|
| `MEMORY_OIDC_ISSUER` | The provider's issuer URL, exactly as its discovery document names it (https; http only on localhost). Okta: `https://<org>.okta.com/oauth2/default`. Entra ID: `https://login.microsoftonline.com/<tenant id>/v2.0`. Keycloak: `https://<host>/realms/<realm>`. Google: `https://accounts.google.com` |
| `MEMORY_OIDC_CLIENT_ID` | The client (application) ID registered at the provider |
| `MEMORY_OIDC_CLIENT_SECRET` | Optional. Leave unset for a public (native) client; PKCE protects the code either way |
| `MEMORY_OIDC_NAME` | Provider label shown by the app and in audit events (default `oidc`) |
| `MEMORY_OIDC_SCOPES` | Space-separated scopes (default `openid email profile`). Add `groups` where the provider needs it |
| `MEMORY_OIDC_ALLOWED_EMAILS` | Comma-separated e-mail addresses (case-insensitive) |
| `MEMORY_OIDC_ALLOWED_DOMAINS` | Comma-separated e-mail domains, for example `example.com` |
| `MEMORY_OIDC_GROUPS_CLAIM` | ID token claim holding the groups (default `groups`; Keycloak often `groups`, Okta needs a groups claim added to the authorization server) |
| `MEMORY_OIDC_GROUP_ROLES` | `group=role` pairs, for example `arkism-admins=owner,engineering=member,auditors=read-only`. Entra ID sends group object IDs, so use those as the group names |
| `MEMORY_OIDC_DEFAULT_ROLE` | Role for allowed e-mails and domains (default `member`). `owner` is refused together with `MEMORY_OIDC_ALLOWED_DOMAINS` |
| `MEMORY_OIDC_OWNER_TOKEN`, `MEMORY_OIDC_MEMBER_TOKEN`, `MEMORY_OIDC_READONLY_TOKEN` | Principal tokens per role; at least one |
| `MEMORY_OIDC_EMAIL_VERIFIED` | `optional` admits e-mails without `email_verified` (Entra ID does not send it). Default: required |
| `MEMORY_OIDC_REDIRECT_URIS` | Comma-separated https redirect URIs allowed besides `http://127.0.0.1:<port>/...` and `http://localhost:<port>/...` |
| `MEMORY_SIGNIN_AUDIT_SCOPE` | `workspace/project` that sign-in audit events are written to (default `default/default`) |

At least one of `MEMORY_OIDC_ALLOWED_EMAILS`, `MEMORY_OIDC_ALLOWED_DOMAINS`
or `MEMORY_OIDC_GROUP_ROLES` is required. Register the redirect URIs the app
uses at the provider (for a desktop app, a loopback redirect such as
`http://127.0.0.1/callback`; most providers accept any port for loopback).

### In the browser

The screens under `/app/` (`ARKISM_WEB_UI_DIR`, see [server.md](server.md)) show a
sign-in button above the token field when sign-in is on. The page must be on
`https` (or `localhost`): without it the browser offers no PKCE digest and the
button stays hidden. In [public mode](public-mode.md) `/app/` and the sign-in routes
answer `404` to public addresses, so open the page from your private network. Register `https://<your address>/app/` at the provider and
list exactly the same address in `MEMORY_OIDC_REDIRECT_URIS`. For Google, use a
"Web application" client and `MEMORY_OIDC_ISSUER=https://accounts.google.com`;
the older Google settings below allow loopback redirects only. Set
`MEMORY_SIGNIN_AUDIT_SCOPE` to the space the role tokens belong to. The token
stays in that tab's session storage; closing the tab signs the person out.

### Google

The older Google settings keep working unchanged, and are now a preset of the
same code:

| Name | Meaning |
|---|---|
| `MEMORY_GOOGLE_CLIENT_ID`, `MEMORY_GOOGLE_CLIENT_SECRET` | The Google OAuth client |
| `MEMORY_GOOGLE_ALLOWED_EMAILS` | Comma-separated verified e-mails allowed |
| `MEMORY_DESKTOP_TOKEN` | The principal token handed to them (role `member`) |

All four or none. `POST /v1/auth/google` keeps its contract (code, code
verifier, loopback redirect; no state). The ID token signature is now checked
against Google's keys as well. When no `MEMORY_OIDC_*` provider is configured,
`/v1/auth/oidc` serves the Google preset, so an app can move to the routes with
state and nonce before the server changes.

## Audit

Every sign-in that reaches the provider writes an audit event in
`MEMORY_SIGNIN_AUDIT_SCOPE` (read it with `GET /v1/audit-events`):

- `auth:sign_in`: `created_by` is `sso:<provider>:<email>`, the target is the
  role.
- `auth:sign_in_denied`: decision `deny` with a reason code: `unknown_state`,
  `pkce_mismatch`, `code_refused`, `bad_signature`, `wrong_issuer`,
  `wrong_audience`, `expired`, `issued_in_future`, `wrong_nonce`,
  `nonce_replayed`, `no_subject`, `email_unverified`, `not_allowed` or
  `no_principal_for_role`.

Malformed requests are not recorded. Events are written as the worker
principal (`MEMORY_WORKER_TOKEN`), which needs write access in that space;
without it only a log line remains. No token or ID token is ever stored.

## Owner sign-in for the MCP OAuth consent page

The OAuth authorization server for the remote MCP endpoint (in progress)
asks the owner to paste the owner token on its consent page. Once both are
merged, that page can call the same `Start` and `Finish` of the sign-in
(`internal/memory/oidc_login.go`) and require `role == owner` instead. This is
not wired yet.

## Not supported

- **SAML 2.0.** Not built. Connect a SAML-only identity provider through an
  OIDC bridge: most IdPs that speak SAML also offer OIDC for the same
  directory (Okta, Entra ID, Google Workspace, OneLogin, JumpCloud), and
  Keycloak or Dex can broker SAML to OIDC.
- **SCIM provisioning.** Not built. Sign-in maps people to a fixed set of role
  principals, so there is nothing to provision per person. To remove someone,
  remove them from the allow-list or the mapped group at the provider; their
  next sign-in fails. A token already handed out is the role's shared
  principal token: rotate it ([principal-tokens.md](principal-tokens.md)) when a
  person with that role leaves.
- **Per-person principals and sessions.** Everyone in a role shares that
  role's principal; audit events record who signed in, but later API calls
  are attributed to the role principal.
