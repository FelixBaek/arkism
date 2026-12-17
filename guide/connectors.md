# Connectors

[한국어](connectors.ko.md)

A connector keeps a space in step with an outside service: it reads what
changed since its last run and stores each item the way an upload would. The
privacy filter, the space's defense rules and the secret gate run on every
item, each item becomes an extraction document named
`connector:<provider>:<item>`, and its candidates wait for review like any
other. An item the provider deletes has its document deleted and its evidence
sources erased through the normal source deletion, so what was derived from it
goes too.

Every connector is off until two people act:

1. **The operator** creates the provider's OAuth app (steps below), then sets
   the server settings.
2. **The space's owner** connects it, picks what it reads, and turns its
   schedule on.

Arkism is the OAuth *client* here. This is separate from the MCP authorization
server, where Arkism is the provider.

## Server settings

| Name | Meaning |
|---|---|
| `MEMORY_CONNECTOR_KEY` | 32-byte hex key (`openssl rand -hex 32`) that seals every grant. Without it nothing can connect. Keep it with your other server keys; losing it means connecting again |
| `ARKISM_CONNECTOR_REDIRECT_URL` | The callback every provider app registers, for example `http://localhost:8080/v1/connectors/oauth/callback` on one machine or `https://arkism.example.com/v1/connectors/oauth/callback` on a server. It must match the app's registered redirect URI exactly |
| `ARKISM_GOOGLE_CLIENT_ID`, `ARKISM_GOOGLE_CLIENT_SECRET` | The Google OAuth client (Google Drive and Gmail share it) |
| `ARKISM_NOTION_CLIENT_ID`, `ARKISM_NOTION_CLIENT_SECRET` | The Notion OAuth client |
| `MEMORY_CONNECTOR_SYNC` | `on` lets the worker run scheduled connectors every five minutes. Off by default: without it connectors run only when the owner presses **Sync now** |

A provider whose client is missing is listed as unavailable and cannot be
connected.

## What is stored, and where

- One record per provider and space (collection `connectors`): settings, state,
  the sealed grant, the provider's change cursor and the items already synced.
- The grant (access and refresh tokens) is sealed with AES-256-GCM under
  `MEMORY_CONNECTOR_KEY`, bound to the space and the provider. It is never
  shown by the API, never logged and never exported.
- The OAuth state and the PKCE verifier live only in the server's memory for
  ten minutes and are used once.
- The synced text is stored as evidence sources (unless the space's
  `store_document_text` is off) and its candidates go to review.
- Deleting the space deletes the connector record with everything else.

## How a run works

1. Refresh the access token when it expires (a provider that rotates refresh
   tokens hands back a new one, which replaces the old).
2. Read the provider's changes from the stored cursor: at most 20 pages or 200
   items a run. When more is waiting, the next scheduled run comes a minute
   later.
3. Store changed items. An unchanged item (same title, link and text) costs
   nothing. A connector remembers at most 2000 items.
4. Delete the documents of removed items. A scheduled run (the worker) may not
   delete; those items wait as `pending_deletes` until the owner's next run.
5. Save the new cursor. When an item failed for a reason that may pass (the
   model, a budget), the cursor stays so the next run reads it again.

The calls keep the provider's rate limit. A `429` (or a Google rate-limit
`403`) stops the run, keeps the cursor and sets the next run after
`Retry-After`. A refused grant sets the state `needs_reauth`; the owner
connects again.

**Dry run.** `POST /v1/connectors/{provider}/sync` with `dry_run: true` reads
the same changes and lists what a run would import, update or remove (titles,
links, sizes). It stores nothing and keeps the cursor. It still calls the
provider.

## API

All routes but the callback are owner only: a person with `write:connectors`,
and when the scope names a user, that user.

| Route | What it does |
|---|---|
| `GET /v1/connectors` | Every provider with its state, schedule, filters and last counts |
| `GET /v1/connectors/{provider}` | One provider |
| `PATCH /v1/connectors/{provider}` | Schedule (`enabled`, `interval_minutes` 15–10080) and filters (`config`) |
| `POST /v1/connectors/{provider}/authorize` | The provider's authorization URL for the owner's browser |
| `GET /v1/connectors/oauth/callback` | Public. The provider's redirect; seals the grant |
| `POST /v1/connectors/{provider}/sync` | Run now, or preview with `dry_run` |
| `POST /v1/connectors/{provider}/disconnect` | Revoke and forget the grant; `remove_documents` also deletes what it synced |
