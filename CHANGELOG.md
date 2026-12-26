# Changelog

Published entries summarize the linked release notes. Unreleased items describe
source changes only; they do not claim that a signed installer is available.

## Unreleased

- Tools › MCP can add a server that needs a key or token: a header for an address (Authorization: Bearer unless
  another name is given), an environment variable for a program. The server keeps the key in memory for up to ten
  minutes and hands it to the host once; it is written only into the agents' own config files. The request shows
  the name of the header or variable, never the value. New servers start on the agents found on the host.
- OpenCode's MCP servers are read from `opencode.jsonc` when there is no `opencode.json`, so a connected server no
  longer shows as off.
- The browser screens (`/app/`) show "Sign in with Google", or a work account for another OpenID Connect provider,
  when person sign-in is on and the page is on https. Pasting an access token still works. `POST /v1/auth/oidc` also
  returns the workspace and project to open.
- Home shows only what waits for you. The picture, the weekly numbers, the side summary and the analysis links are gone;
  asking the AI for new skills stays under Skills › Install.
- On a phone the menu is a bar at the bottom and pages use the whole width. Settings tabs scroll sideways on one line.
- The browser sign-in page is one centred button; the access token field opens from a link under it.
- Memory shows Category and Tags as two separate filters, and each picked tag is a chip you can take out on its own.
- MCP servers moved under Plugins, so the main menu is Home, Memory, Skills and Plugins. The messenger and persona pages left Settings. Memories show the logo of the agent or app they were saved from, and more agents have a logo.
- Skills no longer shows the five-step processing card above the list; the models it named are under Settings › Role models.
- Opening a skill now starts with what to say to an agent (tap a phrase to copy it), when to use it and one on/off switch.
  Source, versions, checks, export and delete are folded, and the list names agents only when some cannot use the skill.
- The memory list opens with what waits for you and one button to go through it, on phones too.
- Home is now Review: every decision that waits for you is on one page, with new skill versions, merge suggestions and AI notes, and the number sits beside the menu.
  Search, plugins, knowledge, notifications and Review no longer show workflows, experts or galleries while those menus are hidden.
- Review opens each list with its first item picked, so save, discard and edit are in sight at once and the next item follows a decision. On a phone the choices fill the screen.
- Every screen is shorter. Review shows the whole text of each item on one page, with its buttons at the right, without opening windows.
  The old drawn overview is gone, so no button leads back to it. Memory keeps search, one filter and one "more" menu;
  Settings has four tabs, and the rarely used pages are under More.
- Plugins and MCP servers that only an unused agent holds (not installed, or switched off in Settings) are no longer listed.
  The skill filter also lists agents that connect over the web, such as Muse, once they have saved a memory.
- The screens have a new, plainer look: one wide reading column at the left without boxes, larger text, and yellow only on the main button and the picked item.
  The magnifier searches everything, so Memory, Skills and Plugins lost their own search boxes. Skills and plugins are listed by what they do,
  a skill opens beside the list, and each plugin has its own on/off switch.
- Settings, Memory and Home no longer carry the lines that only explained what a menu is. Lines on cost, limits,
  privacy and permanent deletion stay.
- On a phone, toolbars, tabs and filter chips no longer break onto a second line in any menu: they scroll sideways, and
  refresh and install show as icons.
- New memories are reviewed in one list on the Memory page: the full text, where it came from, and save, fix or
  discard beside it. The next one moves up by itself, a save can be undone, and no extra window opens. Text that
  reads like an instruction to an AI shows a warning, and saving several saves exactly the number shown.
- An approved memory, alone or with others, can be turned into a skill that is ready to use at once. Deleting one of
  those memories for good also removes its text from the skill and keeps the versions you wrote yourself.
- Deleting a memory for good also erases the rule made from it and all text derived from it, however many records
  there are. A rule a person rewrote stays, without its link, and a rule you deleted does not come back.
- Recall no longer fails because of one very long piece of text or a brief database conflict, and questions with a
  time word answer faster. Profiles and session search leave out fewer matches, and session search no longer
  shows or confirms words inside `<private>`.
- Undoing a night's cleanup and restoring a rule now put everything back. Importing a space again adds no second
  copy of a rule, and the report says why a memory was not taken.
- Prompts are no longer lost when agent hooks overlap, and queued work no longer uses up its attempts while the
  server is off. A server that does not answer holds up an agent for about 5 seconds at most.
- OpenCode and Cursor are connected on a first install. One broken agent config no longer stops the others, and
  reinstalling keeps your own settings.
- Remote MCP sessions no longer share skill choices, tool lists or project state. Memory lists sent to agents are
  smaller, and each workflow is listed once with its other names as aliases.
- Workflows, meetings and schedules survive short server failures without losing or repeating paid work. Code steps
  run on Windows when `sh` is available, and email notifications show Korean subjects.
- The gateway accepts tool calls without arguments and answers that count reasoning tokens separately. Cost
  estimates use the current published Claude prices.
- The app opens for accounts with limited permissions, browser sign-in uses the account that signed in, and one
  client can no longer block the connections of others.
- Failures are explained in plain words, a failed load is no longer shown as an empty memory, and the overview works
  on phones, in the light theme and with the keyboard.
- The Docker server renews its own worker token and warns before the owner and agent tokens expire;
  `arkism-entrypoint rotate` replaces them. It accepts every server setting through `server.env` and can delete old
  audit events.
- A server update finishes or rolls back by itself when the connection drops, and stops before changing anything
  when the database must change first. memoryd names the setting that stops it from starting.
- Renaming, uploading or downloading a large space is no longer cut after 45 seconds.
- Agent adapters say when Arkism refused a memory and why, and keep the agent running when Arkism is down; strict
  mode raises the error. The clients can now send everything the write calls need, wait up to 60 seconds, and never
  repeat a token in an error.
- `arkism --help` says what each command does.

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
