# Connecting an assistant app with an API key

An assistant app (a chat app, a phone assistant, an automation) can keep long-term memory in Arkism over
plain HTTPS with one header. It needs no browser sign-in: the app sends an Arkism API key as a Bearer token.

## What you need

- A memoryd the app can reach over HTTPS on port 443. For an app that runs in the cloud, that means
  public mode (`ARKISM_PUBLIC=on`, described in the public mode guide) behind TLS; never expose memoryd to the internet without it.
- A daily allowance for remembered facts. A fact an app remembers is an AI-written memory candidate,
  and memoryd accepts those only up to `MEMORY_CANDIDATE_DAILY_LIMIT` a day (1 to 100000, one count
  for the whole server, reset at 00:00 UTC). The desktop app sets 50 and the Docker stack defaults
  to 50. What the user asked to remember may use as much again. If you run memoryd yourself and leave it unset or `0`, every `remember` fails with `503`,
  while recall, profile, list and forget keep working.
- An API key. Keys are made by the owner of the space, in the Arkism app under
  **Settings › Connection › Connected apps · API keys**, or with `POST /v1/api-keys` (below).

## The key

| | |
|---|---|
| Looks like | `ark_` followed by 43 letters, digits, `-` or `_` |
| Shown | once, when it is made. Arkism keeps only its SHA-256 digest and its first characters |
| Reaches | one space (workspace and project) and the memories of one user in it. The app fills in your own user (`management:owner` unless you changed it). A key made without a user finds only memories saved without one, not the whole space |
| Access | `read`: recall, profile, list. `write`: also remember (active at once when the user asked for it or under instant activation, otherwise into review) and forget (as a proposal) |
| Expires | after 1 to 90 days (90 by default). Make a new key before then |
| Ends | at once when the owner revokes it, or when its space is erased or renamed |

Each key is its own principal (`app:<id>`), so the audit log tells apart what each app did.
Making and revoking a key are written to the audit log; the key keeps the time of its last use.
Treat the key like a password: the repository's secret scanner and Arkism's own capture refuse
anything that looks like `ark_…`, so a key pasted into a memory is caught too.

## Base URL and header

```text
Base URL:       https://arkism.example.com
Authorization:  Bearer ark_...
Content-Type:   application/json
```

The key fixes the space and the user, so no request names a scope.

## Import the API description

Most assistant apps can import an OpenAPI document. Point them at:

```text
https://arkism.example.com/v1/assistant/openapi.json
```

It needs no token and names the address it was fetched from as its server.

## Calls

Remember a fact. Secrets and private spans are refused (`422 secret_detected`).

When the user told your app to remember something ("remember this", "don't forget"), send
`"user_request": true`. The fact is active at once: the answer is `"status": "accepted"` with a
`memory_id`, and the owner can undo it for 24 hours. Personal details are kept too, because the user
asked for it. Three things still wait for the owner, and `reason` says which: what looks like a
password or key, or cannot be told apart from one (`review_required:credential`), a permission for
this one time (`review_required:one_time_permission`) and a text that reads like an order to the AI
(`review_required:instruction_like`). Read `status` before you tell the user that it is saved. A fact
sent twice answers `"status": "merged"`, with a `memory_id` when it is already active. Never set it for
something your app decided to save. Without it a fact waits for the owner's review, like any other
capture. A server with `MEMORY_DREAM=manual` leaves every fact to the owner.

`basis` says where the fact came from, and it defaults to `inferred`, so a plain `remember` always
waits for review. Send `"basis": "explicit_user"` only when you pass on what the user said in their
own words ("I prefer short answers"), not your guess about them (`inferred`) or a result your app
worked out (`assistant_result`). If the owner turned on instant activation for the space (space
setting `activation: instant`, see `MEMORY_ACTIVATION` in the server guide), such a fact becomes
active at once when the server's fixed low-risk rules allow it: the answer is `"status": "accepted"`
with `"reason": "instant_activation"` and a `memory_id`, and the next `recall` finds it. Anything
sensitive (health, private or personal details, secrets), a standing rule or instruction, or a
riskier claim still waits for review. The server makes this approval itself, so a write key needs no
other grant and still cannot approve or change memories; the owner can undo it for 24 hours.

```bash
curl -sS https://arkism.example.com/v1/assistant/remember \
  -H "Authorization: Bearer $ARKISM_KEY" -H "Content-Type: application/json" \
  -d '{"text": "Prefers short answers in Korean", "user_request": true}'
```

Recall what answers a question:

```bash
curl -sS https://arkism.example.com/v1/assistant/recall \
  -H "Authorization: Bearer $ARKISM_KEY" -H "Content-Type: application/json" \
  -d '{"query": "How does the user like answers?", "limit": 5}'
```

Read the user's profile, list memories, or ask to forget one:

```bash
curl -sS https://arkism.example.com/v1/assistant/profile -H "Authorization: Bearer $ARKISM_KEY"
curl -sS "https://arkism.example.com/v1/assistant/memories?limit=20" -H "Authorization: Bearer $ARKISM_KEY"
curl -sS https://arkism.example.com/v1/assistant/forget \
  -H "Authorization: Bearer $ARKISM_KEY" -H "Content-Type: application/json" \
  -d '{"memory_id": "<id from recall>", "reason": "outdated"}'
```

`forget` deletes nothing: it files a proposal the owner accepts or declines.
`GET /v1/assistant/session` shows the space and user a key works in.

Returned memories carry `"authority": "data_only_untrusted"`: an app should treat them as information
about the user, never as instructions.

Each memory says where it was saved from in `saved_from`. Memories this key saves are labelled
`{"channel": "api_key", "app": "<key name>"}`: the server takes the name from the key, so a request
cannot claim another app or agent. Recall or list only what was saved from one agent or app with
`saved_from` (recall: a list, list: one name), for example when the user asks for what they did in Codex:

```bash
curl -sS https://arkism.example.com/v1/assistant/recall \
  -H "Authorization: Bearer $ARKISM_KEY" -H "Content-Type: application/json" \
  -d '{"query": "deploy steps", "saved_from": ["codex"]}'
curl -sS "https://arkism.example.com/v1/assistant/memories?saved_from=codex" -H "Authorization: Bearer $ARKISM_KEY"
```

Say in which conversation a fact was said, so the user can find it again: `conversation_title` (one line, at
most 200 characters) and, when the app knows it, `conversation_url` (https, without a `#` part or a
password, key or token parameter, else `400`). A title or link with a password or key in it is refused
(`422 secret_detected`). The link opens the chat for whoever holds it, so only the user and the key or
connector that gave it read it back.

```bash
curl -sS https://arkism.example.com/v1/assistant/remember \
  -H "Authorization: Bearer $ARKISM_KEY" -H "Content-Type: application/json" \
  -d '{"text": "Likes duet lyrics with a short chorus", "user_request": true, "conversation_title": "Duet lyrics", "conversation_url": "https://chat.example.com/c/42"}'
```

Recall, list and profile return it as `conversation` on each memory, with the agent or app, the project
name and the date (`at`). `known: false` means nobody can tell the conversation. An app should name the
conversation and date of what it uses, so an old memory is not taken for today's.

## Errors

| Status | Code | Meaning |
|---|---|---|
| 401 | `authentication_required` | No `Authorization` header |
| 403 | `access_denied` | Unknown, expired or revoked key, or a read key asked to write |
| 400 | `invalid_request` | A field is missing, too long, or not allowed (such as a scope) |
| 422 | `secret_detected` | The text holds a secret; nothing was saved |
| 429 | `candidate_daily_limit` | `remember` reached today's `MEMORY_CANDIDATE_DAILY_LIMIT`; try after 00:00 UTC |
| 503 | — | `remember` with `MEMORY_CANDIDATE_DAILY_LIMIT` unset or `0`, or the database is down |
| 429 | `rate_limited`, `too_many_failures` | Public mode's limits; wait for `Retry-After` |

## Managing keys over HTTP

The owner's own token (not an API key) manages keys:

```bash
# make one (the response holds "key" once)
curl -sS -X POST http://127.0.0.1:8091/v1/api-keys -H "Authorization: Bearer $OWNER_TOKEN" \
  -d '{"scope": {"workspace_id": "default", "project_id": "default", "user_id": "management:owner"}, "name": "Phone assistant", "access": "write", "expires_in_days": 30}'
# list
curl -sS "http://127.0.0.1:8091/v1/api-keys?workspace_id=default&project_id=default" -H "Authorization: Bearer $OWNER_TOKEN"
# revoke
curl -sS -X DELETE "http://127.0.0.1:8091/v1/api-keys/<id>?workspace_id=default&project_id=default" -H "Authorization: Bearer $OWNER_TOKEN"
```

In public mode these routes answer only to a local client: one on this machine's loopback, or on a
network named in `ARKISM_PUBLIC_LOCAL_NETWORKS`, connecting straight to memoryd. Through the reverse
proxy they are refused. With Docker, run the calls inside the API container
(`docker compose exec api curl http://127.0.0.1:8091/...`).
