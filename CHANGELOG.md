# Changelog

Published entries summarize the linked release notes. Unreleased items describe
source changes only; they do not claim that a signed installer is available.

## Unreleased

Nothing yet.

## [0.1.49](https://github.com/FelixBaek/arkism/releases/tag/v0.1.49) — 2026-12-27

Before the update:

- Docker installs now delete access records after 30 days, for the first time at the first start. Set
  `MEMORY_AUDIT_RETENTION_DAYS` first to keep them longer (0 keeps them all).
- Update the server and the program on each PC together, and stop old runners: one runner is enough.
- Export a space again before you delete it. An owner registered with the old example registers once more with
  `--users '*'`, and every further project needs the worker registered.
- A person sets the ComfyUI address again. Agents, devices and keys need the new id after a space is renamed.

Memory:

- What you directly tell an agent to remember is saved at once, without a review, and can be undone for 24 hours.
  Passwords and keys, text that reads like an order to an AI and one-time permissions still wait, and the agent says so.
- The AI decides about the memories it noticed itself. A person is asked only about a password written out, text that
  reads like an order, and two statements of theirs that disagree. What it discarded can be restored.
- A memory shows who saved it, where and in which conversation, and opens the whole conversation when it is kept.
- Contradicting memories wait together under Review. A rule you order never vanishes behind a similar memory.
- An approved memory, alone or with others, can be turned into a skill that is ready to use.
- Searching for a person or a phrase finds every place that holds it, and erasing it names beforehand all that goes along.
- Deleting a memory for good also erases the rules, summaries and copies made from it. A rule you rewrote stays.
- Recall answers from keywords when the embedding model is slow, and no longer fails because of one very long text.
- Relations show from both ends, wiki drafts are approved in Review, and wiki pages are written by the server's worker.

Agents and connections:

- Assistants in the cloud, such as Claude on a phone, connect without a key: you allow each one in the app with a
  six-digit number, read-only unless you choose more, and can disconnect it there.
- Hermes and Antigravity connect like the other agents. Extraction, reflection and review can run on an Antigravity
  model with your own Google sign-in, once you pick it.
- A backup model named in `ARKISM_REVIEW_FALLBACK_MODEL` also extracts memories when the main one reaches its limit.
- What an agent saves while the server is slow is kept on the PC and sent later, once.
- Agents keep their tools after a sleep, a network change or a server restart. OpenCode and Cursor connect at the first
  install, one broken config stops no other, and prompts are no longer lost when hooks overlap.
- MCP servers that need a key can be added in the app. The key is handed to the host once and is never shown.
- Google Drive, Notion, Gmail and webhooks connect without a sealing key of their own, say what they read, and can
  delete what they imported. The browser screens offer sign-in with Google or a work account.
- The gateway accepts more kinds of requests, and names the field or the reason when it refuses one.

Skills and workflows:

- A waiting skill version is approved in the app, after its changes and the automatic check are shown. One with
  dangerous commands stays locked until you confirm. You can go back to an earlier version.
- A skill nobody has checked says so, and one without a record of use is never offered for the trash.
- Workflows, meetings and schedules survive restarts without losing or repeating paid work. A step that may have
  changed files is not started twice, and time spent waiting for you does not count towards the limit.

Screens:

- A new, plainer look on the PC and the phone: Review, Memory, Skills and Plugins, with Settings in four tabs. Review shows
  every decision that waits on one page, with its buttons beside the text and no extra windows.
- Settings has a statistics page: what was saved, discarded, edited and deleted, by you and by itself.
- Messages say in plain words what failed and what to do, typed text survives an error, and the screens go on by
  themselves when the server is back. All languages cover every screen; some rare texts are still English.

Server:

- Spaces can be renamed, copied, exported and imported without doubling or losing anything, whatever their size.
- The Docker server renews its own token, warns 30 days before the others end, takes every setting from `.env` or
  `server.env`, and names the setting that stops it from starting.
- A server update finishes or rolls back by itself when the connection drops.
- After a restore, what was deleted since the backup is deleted again.
- Uploads over a slow line arrive, lists of many skills open faster, and a slow receiver delays no other webhook.
- `arkism doctor` understands the computer that runs the server, and `arkism COMMAND --help` explains each command.
- The Python and TypeScript clients can make all calls and never repeat a token in an error. `remember()` counts as an
  order only when the caller says that the user asked for it.

## [0.1.48](https://github.com/FelixBaek/arkism/releases/tag/v0.1.48) — 2026-12-22

- The settings screens have their design back. Removing the Router screens on 2026-11-27 also removed the
  stylesheet that Settings shares with them, so Agents, Categories, Memory spaces, Role models and About showed
  unstyled buttons, tables and select boxes. A test now fails when a stylesheet or these rules go missing.
- Settings tabs no longer hide the last tab behind the search box, Home keeps its side column (shortcuts) in
  windows up to 1180 px wide, and an empty gap above settings and the faint remove icon on tool chips are gone.
- Claude model ids read as names (`Claude Haiku 5.5`), and two hints no longer say that only a person can turn
  a candidate into a memory.
- In windows up to 1180 px wide, Memory no longer opens an empty side panel over the list after changing a filter
  or screen, and "← 기억" shows on every 모아보기 tab.
- MCP and Plugins say when their list is old because the server's tool sync has stopped, and that switches do
  nothing until it runs. The agent popup names each agent's own config file instead of "undefined".
- The similar-skills window has a proper search box and rows, zoom buttons have names for screen readers, and
  adding an empty folder to the capture exclusions says what is missing.

## [0.1.47](https://github.com/FelixBaek/arkism/releases/tag/v0.1.47) — 2026-12-22

- Settings › Role models on a server now names the models extraction and review really run with nothing
  picked: an endpoint model the server set (for example `gpt-6-luna`) instead of Claude Haiku, and for
  reflection and review both models when they differ. The server-side capture writes these defaults itself,
  so they show even when no app runner reports from the server. The 반성·검토 hint no longer names a model,
  and the embedding row shows the model name (full id in the tooltip) without squeezing the row title.
- `ARKISM_REFLECT_MODEL` is now read from `/srv/arkism/config/client.env` like the extraction and review
  models, so a server without an agent CLI can point `arkism capture reflect` at its endpoint model. An
  endpoint model no longer waits on the Claude login's usage limit.

## [0.1.46](https://github.com/FelixBaek/arkism/releases/tag/v0.1.46) — 2026-12-20

- PC Claude Code capture jobs no longer wait out the 7-day archive window as `archive_prompt_pending` when the
  prompt was a slash command (the transcript keeps it as `<command-*>` tags) or was typed while a turn was
  running (the transcript keeps it only as a queued-command attachment). Slash commands now link to their
  transcript record; queued prompts are confirmed in the transcript and saved without a source link.

## [0.1.45](https://github.com/FelixBaek/arkism/releases/tag/v0.1.45) — 2026-12-19

- Server model calls on the Responses protocol (OpenCode Go `gpt-6-luna`) no longer fail with 400 when they
  ask for a JSON answer: the input now names JSON, which that protocol requires for its JSON mode. PC
  conversation auto-save on the server failed with `review_api_http_400` before this fix.

## [0.1.44](https://github.com/FelixBaek/arkism/releases/tag/v0.1.44) — 2026-12-19

- The server's own model work can run on OpenCode Go. Every server model call
  (reflect, wiki, AI tidying) and every API-provider capture call now names
  Arkism in `User-Agent` and sends an `x-opencode-session` conversation id,
  without which OpenCode Go refuses the call. `SKILL_LLM_API_KEY_FILE` keeps
  the server model's key in a file or container secret. Memory extraction can
  run on the same OpenAI-compatible endpoint as the AI reviewer
  (`ARKISM_CAPTURE_MODEL=openai-compatible:<model>`), over the Responses
  protocol with `ARKISM_REVIEW_PROTOCOL=responses`, and its answers are checked
  against the extraction schema, so a refused or malformed answer fails
  instead of being kept. A server without an agent CLI reads these settings
  from `/srv/arkism/config/client.env`. See
  [OpenCode Go](guide/server.md#opencode-go).

## [0.1.43](https://github.com/FelixBaek/arkism/releases/tag/v0.1.43) — 2026-12-19

- PC agents connected to a server capture their turns again. Their prompts were queued
  on the server but the transcripts that prove them stayed on the PC, so every PC prompt
  waited a week and expired. The PC launcher now sends each Claude Code and Codex
  transcript's complete lines with its Stop and SessionEnd hooks (bounded chunks,
  checked against the session, never for transcripts with a typed `<private>` mark), the
  server keeps them in its PC inbox, and the unchanged evidence check ties each prompt to
  its exact transcript line. A prompt that is not in the transcript is still refused.
  Prompts already queued are filled in by later hooks once the server and the PC app are
  both updated; any left without a transcript expire after seven days as before.

## [0.1.42](https://github.com/FelixBaek/arkism/releases/tag/v0.1.42) — 2026-12-18

- A space whose `mcp_tools` names only `add_document` turns agent uploads on and leaves
  every other tool on, instead of turning every other tool off; a list with any other
  name still limits agents to the tools listed.
- Space export carries the space's confirmed named entities (name, type, aliases) in its
  `entities` section instead of reporting them as `unknown_collection`, and import and
  clone merge them into the target's entities by name. Space bundles stay project-level:
  user- and agent-level memories never travel in them.
- A capture whose claims were refused no longer burns its event id: resending the same
  claims is still a `duplicate_event` replay, but corrected claims under that event id
  are captured.
- The skill import route now says what a re-import does: the same SKILL.md with a new or
  changed bundle becomes the next version as a candidate, and `load_skill` keeps serving
  the active version until a person approves and applies it (intended; not changed).
- An MCP connection with `ARKISM_AGENT` set now routes, loads and reads skills from the
  user's agent-less scope, where skills are imported, instead of finding none; memory
  tools keep the agent scope.
- `arkism codegraph index` stops with a clear error, uploading nothing, when the tree has
  Go packages and the `go` command is not on PATH, instead of warning and storing every
  Go file with no symbols (which later incremental runs then skipped as unchanged).
- The `arkism` tool reads `ARKISM_URL` and `ARKISM_TOKEN_FILE` from
  `/srv/arkism/config/client.env` (or `ARKISM_CONFIG`) when they are not set, so a Docker
  install whose API is published on another address works over SSH without a wrapper
  script. The environment still wins; without the file nothing changes.
- Knowledge indexing (`POST /v1/knowledge/index`) treats the loopback Ollama embedder (the
  Docker default) as local like a local TEI, so it no longer needs an external transfer
  grant, and every knowledge 403 says why: the knowledge routes are off without
  `MEMORY_SYNTHETIC_HANDOFF=1`, the scope lacks `user_id`/`agent_id`, or the embedder is external.
- `read_skill_file` and `record_skill_usage` accept the plain skill id when exactly one
  version of it was loaded in the session (otherwise the error lists the refs to pass), and
  `load_skill` shows an import path recorded on another machine only as `folder/SKILL.md`
  instead of that machine's absolute path.
- Memories, candidates and sources record where they were saved from (`saved_from`: agent,
  channel, app, host), so "what I worked on in Codex" can be asked. An API key or OAuth connector
  label is taken from the credential, not the request; other agent names are kept as sent.
  Recall (MCP `recall`, `/v1/search`, `/v1/assistant/recall`) and the memory lists filter by
  `saved_from`; the desktop app shows the label and a 출처 filter. Existing memories are labelled
  once from what they already hold (migration 0022 and `--init-db`); the rest stay unlabelled.

## [0.1.41](https://github.com/FelixBaek/arkism/releases/tag/v0.1.41) — 2026-12-18

- Vector recall in a scope of 5,000 or more memories reads the HNSW index on memories
  instead of every vector in the scope (100,000 memories: 9.4 s to 31 ms in the store),
  with the same filters and access rules; smaller scopes still compare every vector, once.
- Keyword recall matches and ranks memories before it checks their status, dates and
  filters, instead of reading every memory's stored document first (100,000 memories in
  one scope: 7.2 s to 0.56 s in the store), with the same results in the same order.
- Restore: `memoryd --adopt-restored-blobs --restored-dump <dump>` writes the restore
  manifest itself, `memoryd --release-restore-review` clears the review marker, and a
  refused start names the exact next command instead of a generic failure.
- Audit expiry deletes in indexed batches of `MEMORY_AUDIT_EXPIRY_BATCH` rows (default
  50,000); 1M expired rows went from 7 min 36 s to 24 s. Migration 0021 adds the index.
- Extraction and wiki jobs whose lease expired are settled instead of staying `running`;
  embedding jobs that can never succeed (unverified reflections, a sourceless wiki page)
  finish at once, and every failed attempt records an error code.

## [0.1.40](https://github.com/FelixBaek/arkism/releases/tag/v0.1.40) — 2026-12-18

Everything merged after v0.1.39, grouped. Commit messages carry the detail.

**Memory review and activation**

- Review memory candidates with an AI reviewer (Claude Haiku by default, Sonnet
  as fallback, or an OpenAI-compatible endpoint) in cost tiers: fixed rules
  first, then an optional server decision engine, then the model. Rules alone
  rate private content, personal data, credentials and doses high.
- Activate low- and medium-risk claims automatically in the dream; a space can
  set `activation: instant` so a low-risk claim the user stated is active at
  capture, with a 24-hour undo (`POST /v1/memories/{id}/undo-activation`).
  Captures made with an API key or an OAuth write grant qualify too: the
  service principal approves them, and the caller gains no grant.
- Never let a rule-made or model-made retirement, an inferred `newer_version`
  or a paraphrase merge with different numbers or names retire a person's
  memory; a corrected rule stays a rule.
- The desktop app runs the AI review hourly under its own narrow reviewer
  principal.

**Dreaming and recall**

- Archive old memories nobody uses, merge near-duplicate recent episodes, run
  one dream per scope at a time (whole-space dreams cover user scopes too), and
  offer a dry run.
- Add a multi-hop knowledge graph with an entity recall lane and triples drawn
  by the dream.
- Record a retrieval trace for every recall and skill route, with scores by
  lane; reach a memory by the names it shares in keyword recall and routing.
- Serve a compact user profile (rules, preferences, facts, projects) from
  active memories.
- Reconcile a captured memory at write time when asked.
- Keep the embedding vector out of each memory's `doc` column, so keyword and
  vector search no longer read it for every row of a large scope.

**Connectors and imports**

- Add a connector framework that syncs outside services into a space, with
  Google Drive, Notion and Gmail (filtered messages only) connectors. All are
  off by default and need the operator's OAuth app; the desktop app gets a
  Connected services settings page ([guide](guide/connectors.md)).
- Import a web page by URL and an image with a caption (optionally read by an
  image model) as memory candidates.

**Assistant apps, remote access and sign-in**

- Add owner-managed API keys and an assistant REST API (recall, profile, list,
  remember, forget), managed in the desktop app
  ([guide](guide/assistant-api-keys.md)).
- Add public mode (`ARKISM_PUBLIC=on`) that hardens memoryd for the internet;
  a proxied or private-network request is never treated as local
  ([guide](guide/public-mode.md)).
- Add an OAuth authorization server so cloud assistants can connect to the
  remote MCP endpoint with a consent page.
- Sign people in with any OpenID Connect provider.

**Security and isolation**

- Isolate user-scope memories between people of one project (migration 0020).
  A project grant no longer opens other members' user scopes: only the user's
  own principal, agents granted `as_user:<user>` (`memory-principal --users`),
  project administrators (`as_user:*`) and the worker roles reach them, checked
  by the authorizer and again by row-level security. Project-level memories
  stay shared. Single-person installs are migrated automatically; agents in
  projects shared by several people need an explicit `--users` grant.
- Mask secrets on writes that ask for redaction (source ingest with
  `on_secret: "redact"`, skill import) as `[REDACTED:<KIND>:<hash>]`: the hash
  is a per-space HMAC, so a repeated secret shows as repeated and the value
  cannot be recovered. Writes that refuse secrets still refuse. Count masks by
  kind in `arkism_secret_redactions_total`; also catch shorter random values
  right after a secret keyword and the Stripe key shape.
- Add per-space envelope encryption of memory bodies; refuse keyless writes
  into encrypted spaces.
- Refuse captured claims that hold a `<private>` span, escaping skill zip
  entries and climbing handoff folders; pin server base images.

**Skills, agents and hooks**

- Run approved skill tools in a WASM sandbox, canary skill versions and decide
  them on a schedule; keep skills in Git with draft pull requests; declare skill
  dependencies loaded within a token budget.
- Hand work to the next agent as a claimable packet with task leases.
- Add an offline cache and write queue for the MCP router (encrypted spaces are
  never cached).
- Count the memories, rules and skills the hooks inject in estimated tokens:
  the session start block gets 2600 (`ARKISM_SESSION_MAX_TOKENS`) under its
  4000-character ceiling, its memory index 1000 (`ARKISM_SESSION_INDEX_TOKENS`)
  and each prompt's recall block 1500 (`ARKISM_PROMPT_MAX_TOKENS`). Items keep
  their order and go in whole or as a short line ending in "…" and the id.
- Name the cause in capture, skill tool, canary and 400 errors; answer refused
  assistant `remember` calls with their real status.

**Desktop, tooling and release**

- Debugging screens for search scores, relation graphs, canaries and the time
  machine; a held task leases window; edit a memory's reach and tags.
- Add `arkism eval`: replay a labeled query file against no memory, a static
  guidance file and Arkism, and report Recall@K, MRR, estimated injected tokens
  and p50/p95 latency per condition, with JSON for CI. It measures retrieval
  and cost only, not task success.
- Add LoCoMo, LongMemEval and recall-latency benchmark harnesses.
- Add `MEMORY_EMBEDDER=auto` with a startup probe; the worker drains queued
  jobs within one round.
- Attach the Linux desktop AppImage and deb to releases.
- Add OpenAI Agents SDK, LangGraph, LlamaIndex and CrewAI adapters; publish the
  clients as 0.2.1 on PyPI and npm.
- Build a static docs site and `llms.txt` from the guides; update the README.

## Earlier changes (0.1.6 to 0.1.39, not split by release)

- Give agents eight more MCP tools that only propose: directives, mental
  models, memory corrections and invalidations wait for a person; agents can
  also list and cancel their own jobs, read document chunks and history, read
  the space's effective config, and upload a file for candidates when the
  space lists `add_document` in `mcp_tools`.
- Give the agents of the built-in desktop Arkism their own `agent` token in
  place of the owner token, so approvals, deletions and other owner-only calls
  stay with the person; existing installs get it on their next start.
- Start a session with at most 10 memory lines: this repository's rules first, then
  memories close to the first question or the task contract, and one line counting
  the rest (`ARKISM_SESSION_INDEX_LINES`, `ARKISM_SESSION_INDEX_CHARS`).
- Fail a routed group call over to its fallback on a 5xx (529 included) or a
  timeout before any response, and return the pick's own error when none answers.
- Delete audit events past `MEMORY_AUDIT_RETENTION_DAYS` (30 by default) once
  a day; let `session-archive` name the file it cannot inspect and skip it
  instead of failing; prove migration files and numbers agree; back the
  database up right before an update and cap the backup count.
- Let the server model draft observations, topic summaries and cause links from
  approved memories and turn files into memory candidates; nothing it writes is
  used until a person approves it ([guide](guide/model-written-review.md)).
- Answer questions from cited memories (`/v1/reflect`), keep person-written
  rules for answers and agent context, and track names that memories mention
  (migration `0006_named_entities`).
- Search by time words in Korean and English with a request timezone, explain
  lane ranks, and add optional rerank and relations-graph lanes.
- Add operator views (stats, tags, operations cancel and retry), signed
  webhooks with retries (`MEMORY_WEBHOOK_KEY`), space export and import
  bundles and a memory wiki. Upgrade steps and new permissions are in
  [server mode](guide/server.md#upgrade-to-the-memory-review-features).
- Optionally (`MEMORY_AUTO_DERIVE=on` or a space's `auto_derive` setting, off
  by default) propose observations, causal links and names after approvals; give topic summaries schedule,
  after-consolidation, minimum-interval and filter triggers and a stale mark;
  let a person approve a cited summary draft for a name.
- Give agents `reflect`, `browse_memory`, causal and time options on `recall`,
  and the wiki folder tree over MCP; show these features in the desktop app.

## [0.1.5](https://github.com/FelixBaek/arkism/releases/tag/v0.1.5) — 2026-10-23

- Refuse plain-http Z.ai base addresses, drop inherited http addresses and
  refuse https-to-http redirects (#168).
- Lighten memory list reads, load sources in batches and index the memory map
  in exact distance order per scope; parallel list reads no longer return 503
  (#172, #173, #175).
- Keep tabs, the English overview, map labels, window badges and popout windows
  whole at mid widths (#178).
- Show failed or partial Home and overview loads as such; unknown counts stay
  unknown and Home shows the full review total (#185).
- Keep user-written crew names, step titles and filter chips in English mode
  (#191).
- Answer 403 instead of 503 for a scope the token cannot use; the server and
  capture join archive text the same way (#195).
- Ask before "템플릿·설정으로 만들기" drops unsaved changes; tear popups off
  with Alt+Shift+O as well as by dragging (#198).
- Restore the preview server fixtures and check for an empty memory import
  reply (#201); run at most two heavy Go test jobs at once in CI (#212).
- Build, sign and attest releases on GitHub Actions with build provenance
  (#214); the app checks GitHub Releases for updates from this version.

## [0.1.4](https://github.com/FelixBaek/arkism/releases/tag/v0.1.4) — 2026-10-22

- Name every memory-map point, size areas by their dots, keep line and label
  size steady when zoomed, show loading and error states, and read memories
  past the first page.
- Hide the window buttons while a popup is open; keep popups draggable and let
  stage windows tear off.
- Fix expert creation and opening, false "unsaved changes" prompts in teams and
  automations, and report a taken $name/@name as such (API `409 handle_taken`).
- Pick the AI tools default model per provider; show where the Z.ai API key
  goes; run GLM models in Claude Code against Z.ai without a wrapper.
- Skip Codex composer-suggestion prompts and join Codex multi-block prompts
  like the hook prompt.
- Show review editing, kind filters, full lists, server totals and dreaming
  proposals beyond the first loaded page in the memory windows; show error
  codes as sentences.
- Run one policy check per request and lighter graph and usage SQL; let a new
  install supersede a stale committed journal.
- Add per-release compression, hook latency and token evaluation metrics.

## [0.1.3](https://github.com/FelixBaek/arkism/releases/tag/v0.1.3) — 2026-10-22

- Bound local HTTP hosts, requests and provider lifetimes; distinguish missing
  credentials (401) from permission denials (403), and limit login attempts.
- Quarantine malformed jobs without losing payload evidence; recover worker
  panics, jitter retries, batch skill parents and bound default database pools.
- Coordinate final recall commits without weakening Serializable validation.
- Add opt-in scoped candidate expiry, transient notification retries, private
  diagnostics, log levels and bounded Windows desktop log snapshots.
- Pin patched Go and Rust toolchains; retain minisign as the sole update format.

- Page candidates, conflicts, skills and trash on demand, 50 at a time; retain
  retry state and refresh only pages already opened, including sparse pages.
- Virtualize long management lists with measured row heights and keyboard/focus
  preservation; create grouped candidate rows only when expanded, 50 at a time.
- Separate background refresh planning/publication and candidate presentation;
  index candidate grouping and yield during large skill similarity comparisons.
- Add Windows source/bundle browser regression checks and document which filters
  and counts describe loaded rows rather than the entire server catalog.

- Load memory pages on demand, search the full server list, preserve retry state,
  and discard replies after a connection/scope change.
- Document all 271 management HTTP registrations, including 60 missing contracts;
  reject route/DTO drift and validate 170 real handler responses with their requests.
- Split app/workflow UI ownership into ES modules, bundle Windows assets with
  pinned esbuild, and load the English dictionary only when selected.

- Authenticate Windows update manifests and installers with an independently
  pinned minisign key; require HTTPS throughout downloads and redirects.
- Prepare Windows-only Syft SPDX SBOM and build provenance, sign the checksum
  inventory, and refuse release creation after verification failure.
- Restore Go/Rust/JavaScript cognitive-complexity findings; publish a measured
  Go complexity report and prevent new complexity debt above a frozen baseline.
- Require exact-commit coverage and CodeQL evidence before a public release.
- Align both READMEs with current menus, Windows-only distribution and capture
  privacy behavior; add contributor templates and a proposed required-check list.

See [Windows release security](guide/security-operations.md) for the signing and release checks.

## [0.1.2](https://github.com/FelixBaek/arkism/releases/tag/v0.1.2) — 2026-10-20

- Verify runtime download hashes and updater download limits; retain the
  installer identity and restore the runtime when installer launch fails.
- Exercise installed-runtime and uninstall behavior on disposable Windows jobs.
- Preserve captured user evidence, memory conditions and case-sensitive groups.
- Revise Crew, automation, memory-map and settings screens. Windows is the
  distributed desktop target.

## [0.1.1](https://github.com/FelixBaek/arkism/releases/tag/v0.1.1) — 2026-10-18

See the published release notes for the original change list and Windows assets.

## [0.1.0](https://github.com/FelixBaek/arkism/releases/tag/v0.1.0) — 2026-10-15

Initial alpha: shared memory and skills for coding agents, with captured claims
kept as candidates until a person reviews them. Local storage can still involve
external model requests when extraction is configured.
