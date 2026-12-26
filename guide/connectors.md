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
   schedule on. In the app this is **Settings → Connection → Connected
   services**: each service has its settings under **Sync settings**, and when
   it is disconnected (or later) the documents it imported can be deleted too.

Arkism is the OAuth *client* here. This is separate from the MCP authorization
server, where Arkism is the provider.

## Server settings

| Name | Meaning |
|---|---|
| `ARKISM_CONNECTOR_REDIRECT_URL` | The callback every provider app registers, for example `http://localhost:8091/v1/connectors/oauth/callback` on one machine or `https://arkism.example.com/v1/connectors/oauth/callback` on a server. It must match the app's registered redirect URI exactly |
| `ARKISM_GOOGLE_CLIENT_ID`, `ARKISM_GOOGLE_CLIENT_SECRET` | The Google OAuth client (Google Drive and Gmail share it) |
| `ARKISM_NOTION_CLIENT_ID`, `ARKISM_NOTION_CLIENT_SECRET` | The Notion OAuth client |
| `MEMORY_CONNECTOR_SYNC` | `on` lets the worker run scheduled connectors. It looks for due ones every five minutes. Off by default: without it connectors run only when the owner presses **Sync now** |
| `MEMORY_CONNECTOR_KEY` | Optional: a 32-byte hex key (`openssl rand -hex 32`) of its own that seals every grant. Unset: a key derived (HKDF-SHA256, label `arkism/connector-key/v1`) from `MEMORY_SESSION_ARCHIVE_KEY` is used, which the desktop app and the Docker image already set; with neither, nothing can connect. Set later, it seals from then on and the derived key still opens the rest. The API and the worker need the same value |

A provider whose client is missing is listed as unavailable and cannot be
connected.

## What is stored, and where

- One record per provider and space (collection `connectors`): settings, state,
  the sealed grant, the provider's change cursor, the items already synced and
  the titles and links of those still to be read.
- The grant (access and refresh tokens) is sealed with AES-256-GCM under the
  connector key (see the settings above), bound to the space and the provider.
  It is never shown by the API, never logged and never exported. When the key
  it was sealed under is gone, the next run asks the owner to connect again.
- The OAuth state and the PKCE verifier live only in the server's memory for
  ten minutes and are used once.
- The synced text is stored as evidence sources (unless the space's
  `store_document_text` is off) and its candidates go to review. They belong to
  everyone in the project, and the app's review list says so. An agent that
  works for one person does not find them after they are saved (see
  [user scopes](principal-tokens.md#user-scopes)).
- Deleting the space deletes the connector record with everything else.

## How a run works

1. Refresh the access token when it expires (a provider that rotates refresh
   tokens hands back a new one, which replaces the old).
2. List what changed since the stored cursor, page by page. The listed items
   wait in the connector's record (`waiting` counts them).
3. Read and store them one after another. An unchanged item (same title, link
   and text) costs nothing. A connector remembers at most 2000 items.
   An item that fails by itself does not hold up the others: it is tried again
   after 15 minutes, then after longer and longer waits up to a day, and at
   once when the owner presses **Sync now**. When three new items in a row
   fail, the run ends with their error.
4. Delete the documents of removed items. A scheduled run (the worker) may not
   delete; those items wait as `pending_deletes` until the owner's next run.
   Deleting one erases the text of all its versions and what was made from it,
   approved memories too. When another document holds the same text (a mail that
   arrived twice, a copy of a page), that text and its memories stay with it.
   An item that comes back later (restored from the trash, or connected again
   after `remove_documents`) is imported again. A text a person deleted in
   Arkism is not: the item is skipped with the reason `source_deleted`.

A run saves its progress every few seconds, and the next one goes on from
there. Nothing starts over after a limit, an error or a restart.

- **Sync now** works for up to an hour. The answer comes after about ten
  seconds at most: when the run is not over by then it says `running: true`,
  the run goes on by itself, and the connector shows how far it is.
- **A scheduled run** takes turns of about five seconds between the worker's
  other jobs (embeddings, extraction, webhooks) until nothing is left.
- Only one run works on a connector at a time. When the server or the worker
  stops in the middle of one, the next can start after at most three minutes.

The calls keep the provider's rate limit. A `429` (or a Google rate-limit
`403`) stops the run and sets the next one after `Retry-After`. A refused
grant sets the state `needs_reauth`; the owner connects again.

Reading a text also takes the server's own limits into account. When the day's
AI candidates (`MEMORY_CANDIDATE_DAILY_LIMIT`) or model calls
(`MEMORY_MODEL_DAILY_LIMIT`, 40 a day for each space unless you set it) are used
up, the space's extraction is off or its model is missing, the run stops before
it loses anything. `last_error` names the reason, the rest stays in `waiting`,
and a scheduled connector goes on by itself (after a daily limit at 00:00 UTC).

**Dry run.** `POST /v1/connectors/{provider}/sync` with `dry_run: true` takes
the same steps for about ten seconds and lists what a run would import, update
or remove (titles, links, sizes); `more` says that there is more. It stores
nothing it read and keeps the cursor. It still calls the provider, and a grant
the provider renewed on the way is kept.

## API

All routes but the callback are owner only: a person with `write:connectors`,
and when the scope names a user, that user.

| Route | What it does |
|---|---|
| `GET /v1/connectors` | Every provider with its state, schedule, filters and last counts; `running` and `waiting` show a run at work; `skipped` names the first 20 items that were left out or wait for another try, with the reason |
| `GET /v1/connectors/{provider}` | One provider |
| `PATCH /v1/connectors/{provider}` | Schedule (`enabled`, `interval_minutes` 15–10080, counted from the last run) and filters (`config`) |
| `POST /v1/connectors/{provider}/authorize` | The provider's authorization URL for the owner's browser |
| `GET /v1/connectors/oauth/callback` | Public. The provider's redirect; seals the grant |
| `POST /v1/connectors/{provider}/sync` | Run now (`running` says that it goes on after the answer), or preview with `dry_run` (`409 connector_running` while a run is at work) |
| `POST /v1/connectors/{provider}/disconnect` | Forget and revoke the grant; `remove_documents` also deletes what it synced. With many documents this goes on after the answer (`running`); `pending_deletes` counts what is left, and the same request tries documents again that could not be deleted |

## Google app (Google Drive and Gmail)

Google Drive and Gmail share one Google OAuth client. Create it once:

1. Open the Google Cloud console and create a project (or pick one).
2. **APIs & Services → Library**: enable **Google Drive API** (and **Gmail API**
   for the Gmail connector). From a shell:
   `gcloud services enable drive.googleapis.com gmail.googleapis.com`.
3. **Google Auth platform → Branding**: click **Get started**, enter the app name
   and a support email, choose the audience (**Internal** for a Workspace
   organization, otherwise **External**), add a contact email, agree and
   **Create**.
4. **Audience → Test users** (External only): add the Google accounts that will
   connect. While the app is in *Testing*, at most 100 users can connect and
   Google expires their grants after 7 days, so the owner connects again
   (state `needs_reauth`). Publishing the app removes that limit, but the
   scopes below are *restricted*: Google then asks for verification and, for
   data stored on a server, a security assessment.
5. **Data access → Add or remove scopes**: add
   `https://www.googleapis.com/auth/drive.readonly` (Drive) and
   `https://www.googleapis.com/auth/gmail.readonly` (Gmail).
6. **Clients → Create client**: type **Web application**, any name, and under
   **Authorized redirect URIs** add exactly the value of
   `ARKISM_CONNECTOR_REDIRECT_URL`. Google accepts `http://localhost:<port>/…`
   for a server on the same computer; anything else must be `https://`.
7. Copy the client ID and the client secret **now** (Google shows the secret
   only once) into `ARKISM_GOOGLE_CLIENT_ID` and `ARKISM_GOOGLE_CLIENT_SECRET`,
   then restart the server. An OAuth client unused for six months is deleted
   by Google.

Arkism asks for offline access (`access_type=offline`, `prompt=consent`) so it
gets a refresh token, and sends PKCE.

## Google Drive

Reads Google Docs (exported as plain text) and plain-text and Markdown files
that the connected account can open, including shared drives. Sheets, slides,
PDFs and images are not read. Files over 10 MB are left out.

- **What it reads:** with no folders, every supported file the account can
  see; with `config.folders` (Drive folder ids, the last part of a folder's
  link), only files directly inside those folders (not their subfolders).
- **First run:** lists the files, then switches to the Drive changes feed.
  Later runs read only changes: an edited file is updated, a file deleted,
  trashed or moved out of the folders has its document deleted.
- **Rate:** at most ten calls a second; a `403 userRateLimitExceeded` or `429`
  waits as described above.
- **API:** Drive API v3 `changes.getStartPageToken`, `changes.list`,
  `files.list`, `files.export` (`text/plain`) and `files.get?alt=media`;
  `about.get` names the connected account.

## Notion

Reads the pages a Notion workspace shared with the integration, as Markdown.

**Create the app:**

1. Open the Notion developer portal (`https://www.notion.so/profile/integrations`,
   also reachable as *Settings → Connections → Develop or manage integrations*)
   and create a new integration of type **Public** (an OAuth connection).
2. Fill in the required details and, under **OAuth domain & URIs → Redirect
   URIs**, add exactly the value of `ARKISM_CONNECTOR_REDIRECT_URL`.
3. Choose where it may be installed (any workspace or selected ones; this
   cannot be changed later).
4. Under **Capabilities**, turn on **Read content** only. Leave insert and
   update off; Arkism never writes to Notion. User information is not needed.
5. Copy the **OAuth client ID** and **OAuth client secret** into
   `ARKISM_NOTION_CLIENT_ID` and `ARKISM_NOTION_CLIENT_SECRET` and restart the
   server.

When the owner connects, Notion asks which pages to share. Only those pages
(and their children) are read; share more pages from Notion later and the
next run picks them up.

**How it syncs:** Notion has no change feed, so each run searches pages,
newest edit first, and stops at the newest edit the previous complete scan
saw. Notion gives edit times in whole minutes and its search shows an edit
with some delay, so pages edited in the ten minutes before that scan are read
once more; an unchanged text is not stored again. Each page is read with `GET /v1/pages/{id}/markdown`; when that is
refused, from its blocks (three levels deep, at most 2000 blocks). A page
moved to the trash, or no longer shared, has its document deleted when the
search shows it in the trash or the page can no longer be read. A page that
silently stops being shared without a new edit stays until it is edited or the
connector is disconnected with `remove_documents`.

**Rate:** about three calls a second (`Notion-Version: 2026-12-01`); `429`
waits for `Retry-After`. Notion rotates refresh tokens; the new one replaces
the old after each refresh. The workspace name is shown as the account.

## Gmail

Reads only the messages that match the owner's filter, never the whole
mailbox. Set at least one of:

- `config.query`: a Gmail search, exactly as typed in Gmail's search box
  (for example `from:release@example.com subject:[release]`);
- `config.labels`: label names (or ids); a message must carry **every** listed
  label.

Without either, the settings are refused and a run reads nothing. An unknown
label stops the run with `connector_provider_error`.

**Setup:** the Google app above, with the Gmail API enabled and the
`https://www.googleapis.com/auth/gmail.readonly` scope added. Gmail's
read-only scope is *restricted*; a published app needs Google's verification
and a security assessment, so most owners keep the app in *Testing* with
themselves as a test user (grants then expire after 7 days).

**What is stored:** the subject as the title, the sender and date, and the
plain-text body (or the HTML body as text). Attachments are not read. Each
message passes the same privacy filter and secret gate as any upload.

**How it syncs:** the first run lists all matching messages. Later runs list
matches received since the last run (a minute of overlap) and read the
mailbox history: a deleted message, or one that lost a configured label, has
its document deleted. If Gmail no longer keeps the history that far back
(`404`), the run lists the matches again. A message that stops matching a
*query* (rather than losing a label) stays until it is deleted or the
connector is disconnected with `remove_documents`.

**API:** Gmail API v1 `users.getProfile`, `users.labels.list`,
`users.messages.list`, `users.messages.get` (`format=full`) and
`users.history.list` (`messageDeleted`, `labelRemoved`).

## Web pages and images

These are one-off imports, not connectors: nothing is scheduled and no OAuth
is needed.

**Web page:** `POST /v1/files/memories/url` with `scope` and `url` (people and
agents with `write:memory_candidates`). The server fetches the page itself,
through the same outbound guard as webhooks: public addresses only, checked
after DNS and on each of at most five redirects, 20 seconds, at most the file
size limit (`MEMORY_FILE_MAX_BYTES`). It keeps the text of the page's
`<article>` or `<main>` (or the whole page when those are missing or short),
leaving out navigation, headers, footers, sidebars, forms, scripts and
styles; plain text, Markdown and PDF answers are read too. The text is read in
the charset the answer or the page declares (Korean EUC-KR and CP949 too, also
in uploaded text files that do not say so); text in an unknown charset answers
`415 unsupported_encoding` and stores nothing. The text passes
the privacy filter and secret gate and becomes extraction document
`url:<url>`, its evidence sources marked `source_ref` `url:<link>`. To
refresh a page, import the same URL again: only the changed chunks are
extracted again. `dry_run` previews without storing. A refused address or a
failed fetch answers `502 url_fetch_failed`. For a development server on
this computer, set `ARKISM_URL_ALLOW_PRIVATE=1`.

**Image with a caption:** `POST /v1/files/memories` with a png, jpg/jpeg or
webp file and `caption` (your description, at most 4000 bytes). With
`MEMORY_FILE_VISION=1` the stored text is the caption followed by the image
model's reading (transcribed text and a visual description); without it, the
caption alone, and `skipped` lists `image_not_read`. Both pass the secret
gate. `keep_original` keeps the image itself in blob storage when the
operator set `MEMORY_FILE_KEEP_ORIGINALS=request` (with `=1` every
original is kept), and not when a
secret was masked.
