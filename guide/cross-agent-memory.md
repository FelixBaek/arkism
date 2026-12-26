# Cross-agent and cross-session memory

This change follows the reuse evaluation in PR #45. The baseline is
`4ef98458a53ea4b6afa47bcda9801cb47dc5678c`. Passing the earlier memory-reuse
experiment does not demonstrate autonomous handoff, lower cost, or better
results than maintained static instructions.

## Implementation contract

1. Connect actual CLI agent execution to the canonical work checkpoint API.
   Handoff carries a bounded structured goal, constraints, evidence references
   and return state. Reserve work before execution; retries must not silently
   run the same task twice. Resume and publication recheck current access and
   evidence. Stored test results and model claims are historical observations,
   never independent verification or permission to run commands.
2. Supply a bounded recent-session summary at session start, limited to the
   current repository and authorized scope. Exclude the current session and
   stale, deleted or inaccessible state. Keep standing rules and summaries
   distinguishable, and preserve the existing context budget.
3. Narrow memory retrieval by a named server-defined role profile without
   granting additional access. Unknown profiles fail closed; ordinary search
   continues to use its existing contract.
4. Extend the existing PostgreSQL relationship storage with bounded,
   evidence-backed entity traversal. Relations require explicit human writes
   and currently valid memory evidence. Deleted or replaced evidence must stop
   subsequent retrieval. A graph path is cited data, not an inferred new fact.

The architecture keeps the existing PostgreSQL authority and JSON HTTP/MCP
transport. No new message broker, graph database, autonomous approval, or
deployment is part of this change. The runtime adapter is not advertised as
an A2A standards implementation.

## Verification boundaries

Use the public HTTP/API and MCP boundaries, session-start hook, and executable
CLI handoff as the observable interfaces. Check restart, duplicate delivery,
concurrent claims, wrong scope, removed evidence, output bounds, and source
identity. Use an isolated disposable PostgreSQL database for integration
checks. Synthetic CLI subprocesses prove process integration only; distinguish
them from paid model executions and from operation of the deployed service.

## Available interfaces

| Interface | Behavior |
| --- | --- |
| MCP `handoff_work`, CLI `arkism crew handoff` | Explicit sender/recipient/session, parent checkpoint, task, model and absolute working directory; reserve a unique child ID, run, save the result |
| MCP `resume_work` | Read the saved result with current evidence and access checks |
| MCP `recent_sessions`, HTTP `/v1/work-checkpoints/recent` | Recent distinct sessions in the exact repository and authorized scope |
| MCP `recall_for_role`, HTTP `/v1/memory/role-search` | Researcher, implementer and reviewer relevance profiles |
| MCP `expand_knowledge_graph`, HTTP `/v1/knowledge-graph/expand` | Evidence-backed relations around a `named_entity`, followed from either end, given by its id from `browse_memory` `entities` or by its exact name |
| MCP `recall` (`explain`, `timezone`, `locale`, `expand_causal`), HTTP `/v1/search` | Default search lanes plus time words and the relations graph when enabled; `explain` returns lane ranks; `expand_causal` adds memories one approved cause/effect link from the top hits |
| MCP `reflect`, HTTP `/v1/reflect` | Server-model answer from approved memories under directives, with cited memory ids; not stored. `about` names the entity the question is about (its memories are read first); `created_by` (with `created_from`/`created_to` over HTTP) answers from what one recorder wrote |
| MCP `browse_memory`, HTTP `GET /v1/directives`, `/v1/observations`, `/v1/mental-models`, `/v1/entities`, `/v1/causal-links`, `/v1/files/memories/jobs/{id}` | Read-only pages; active observations, approved causal links and approved mental-model text only; no create, propose, review or approve |
| MCP `get_profile`, HTTP `GET /v1/profile` | A short profile of the user (standing rules, preferences, facts, current projects, procedures) built from active memories by fixed rules, within a token budget; `memory_ids` names the memory behind each line, and over HTTP `sections` holds each entry with its provenance unless `include_sections=false`; private and restricted memories left out |
| MCP `read_wiki` (`tree`), HTTP `/v1/wiki/tree` | Folders and reviewed page titles |
| MCP `propose_directive`, `propose_mental_model`, HTTP `POST /v1/directives`, `POST /v1/mental-models` | An agent's directive or mental model is stored as `proposed`: it applies nowhere, is not refreshed and is not exported. A person saving it approves it (`GET /v1/mental-models?status=proposed` lists the open ones) |
| MCP `propose_memory_update`, `propose_invalidation`, HTTP `POST /v1/capture` (`supersedes`), `POST /v1/maintenance_proposals` (`invalidation`) | A correction candidate, or a question in the maintenance queue. A correction keeps the memory's kind and reach unless another is chosen. Only a person's approval replaces a memory; only a person's `forget` decision retires one |
| MCP `add_document`, HTTP `POST /v1/files/memories` | Extraction candidates for review. Agents only in a space whose `mcp_tools` list names `add_document` (it spends the model budget); a list of only `add_document` leaves the other tools on |
| MCP `read_document`, `read_space_config`, `browse_memory` `jobs`/`knowledge_sources`, `cancel_job` | A document's pieces (place, hash, state and the candidates made from them, not the text) and its history, the space's effective settings, and the jobs this agent started (an agent cancels only its own) |
| HTTP `/v1/knowledge-graph/relations` | Human-only assertion; an agent cannot approve its own relation |

The MCP client fixes scope from its configured identity; tool arguments cannot
replace it. API requests continue to use normal authentication and RLS.

### Where a memory was saved from

Every new memory candidate, memory and source records `saved_from`: a list of labels with
`agent` (`claude_code`, `codex`, `opencode`, `gemini`, `hermes`, `muse`, ...), `channel` (`mcp`,
`hook`, `api_key`, `connector`, `app`, `import`, `cli`, `api`), `app` and `host` (`pc` or `server`).

- The agent is what the client claims (the MCP router's `ARKISM_RUNTIME`, the capture event's
  `origin_product`). Known spellings fold to one id (`claude-code` is `claude_code`), and Antigravity
  is saved as `gemini`; any other name is kept as sent, so a new agent needs no server change.
  Without `ARKISM_RUNTIME` the router sends no agent rather than a guess.
- An API key or OAuth connector is read from the credential: the channel is `api_key` or
  `connector` and `app` is the key's or client's name, whatever the body says.
- `host` comes from the `X-Arkism-Host` header the host client sends (`ARKISM_CLIENT=pc` is `pc`,
  otherwise `server`). A write queued offline and sent later carries no host.
- Approval keeps the candidate's labels; a dream merge keeps each distinct label of the memories it
  merged. A duplicate capture that merges into an existing candidate does not add the second label.
- The label never grants or narrows access and recall never ranks by it.

Filter by it with MCP `recall` `saved_from` (`["codex"]`), HTTP `/v1/search` `filters.saved_from`,
`GET /v1/memories?saved_from=codex`, `POST /v1/memories/query` `saved_from` (with a
`facets.saved_from` count per name) and the assistant API. An agent id or an app name matches; app
names ignore case. The desktop app shows the label on each memory and candidate and offers 출처
under 자세히 in the memory list.

Memories and candidates written before this label existed are filled once when the database is set up (`--init-db`), in
bounded batches (up to 30 seconds a run; a very large store finishes on the next `--init-db`): `pipeline_version` `claude-code-hook-v1` (or `-hook-v2`) becomes `claude_code`/`hook`, `created_by`
`app:<id>` becomes `api_key` with the key's name, the PC capture service becomes `hook` on `pc`, and
the capture event's product names the agent. Anything else stays unlabelled (`[]`), and no memory
text changes.

### In which conversation a memory was said

Each memory answers with `conversation`: the agent or app, the title of the conversation, the project,
the date (`at`) and whether the whole text can still be read (`full_text`: `available`, `expired` or
`none`). MCP `recall` and `trace_memory_sources`, the assistant API and
`POST /v1/memories/conversations` (up to 50 ids) show it.

- It is read from what the memory's sources cite: the messages, or the agent's own session id. The title
  and folder come from the agent's own log, or from what the assistant said when it saved the memory
  (`conversation_title`, `conversation_url` of `remember`). Nothing is guessed: `known: false` means that
  only who saved the memory and when is known. A session that ran in the home folder has no project name,
  because that folder has the name of the account.
- An agent writes a log of its own for each helper it starts. A memory opens the talk with the person; a
  helper's log opens only when the memory cites a message in it.
- A memory merged from several conversations also has `other_conversations`.
- An agent that may read session archives opens the text with `search_session_archives` and the
  `archive_id`. Folder path, computer name and session id need that right too, or the right to the session
  list. An API key or a connector reads who, title, project name and date, never those three, and no text
  unless it already has the right to archives. A chat link (`conversation_url`) goes to the user and to the
  key or connector that gave it, to no other.
- A title with a password or key in it is left out, or refused when an assistant sends it.
- In the app, the detail of a memory and the opened part of a review card name the conversation. **대화 보기**
  (View dialogue) shows it in the same place, opened at the message the memory came from.
- A conversation is kept past its keeping time (7, 30 or 90 days) while an active memory comes from it.
  When the memory is gone, the keeping time starts again. `POST /v1/session-archives/settings` with
  `"keep_for_memories": false` turns this off, as does the switch beside the keeping time in the app's
  settings (in the browser under 더 보기 › 기억 설정). A helper's log that no memory cites goes after the
  normal time.
- Deleting a session always deletes its text at once: in the session list, or with **대화 지우기** (Delete
  conversation) above the conversation a memory opened.
- A text that expired before can come back when the agent's log is still on the computer it was collected
  from: `arkism session-archive expire --execute` looks once a day, and
  `arkism session-archive restore --execute` looks now. Only the text that was here
  comes back, not what was typed after it. A session a person deleted never comes back.

### Agents with a name of their own

A connection may carry an agent name (`ARKISM_AGENT`, or `X-Arkism-Agent` on the remote endpoint).
Most have none and share everything below. With names:

| What | Who sees it |
| --- | --- |
| Session messages, handoff packets | Every agent of the same user in the project. `to_agent` still limits who may claim a packet |
| Leases | Every agent in the project, so two names cannot hold one lease |
| Saved work, recent sessions, conversation copies | Only the name that saved them. An empty `list_work` and an unknown `resume_work` ID say so |
| Memories | What the agent found out stays under its name; what the user said is shared |
| Skills | Shared |

To pass work to another name, leave it with `create_handoff`. Once `resume_handoff` has claimed a packet,
`resume_work` reads it again by its ID, also after a restart; it still belongs to the name that left it, so
`list_work` does not show it.

A work ID is one of its kind in the whole store. `save_work` refuses an ID that another name already uses and
says that a new ID is needed.

### Handoff and recovery

`handoff_work` requires `id`, `parent_work_id`, `sender`, `recipient`,
`session_id`, `task`, `model`, and `cwd`. Optional `skills` resolves at most eight
latest-approved skills under the caller's credential. Parent and skill versions
are checked before dispatch and before publishing a result. The runner does not
switch to an owner or separate runner credential for these reads.

Dispatch also requires explicit external-model transfer permission. The server
checks the exact task/instructions hash, current parent provenance and approved
skill versions at `/v1/work-checkpoints/authorize-handoff`. A temporary CLI
profile receives only the selected provider login file. Arkism credentials and
inherited MCP configuration are excluded; Codex must pass an empty MCP-list
preflight before execution. Temporary profiles are removed on exit.

Archive message references are inherited with source IDs and the checked skill
version/source dependencies. Explicit privacy
erasure follows those references through dependent checkpoints and receipts.
Routine archive expiry still permits independent durable work summaries, in
accordance with the existing retention contract.

`access` defaults to `read`. Explicit `write` uses Codex's workspace-write
sandbox and requires the parent's absolute repository path and `cwd` to resolve
to the same directory. `full` access, automatic model selection and nested
handoffs are rejected. Read mode can inspect another explicitly selected
checkout; the stored repository label does not prove that checkout's identity.

Timeout is 120 seconds by default, bounded to 1–600 seconds. Parent context is
limited to 24 KB, skill text to 6 KB and returned result text to 8 KB. These are
size/time limits, not a provider token or currency budget.

Reservation uses the canonical checkpoint revision check. Another process with
the same child ID cannot execute it again, including after a crash. Inspect
`resume_work` before deliberately choosing a new ID. Ambiguous execution or
result-persistence failure is not automatically retried; interrupted work may
remain reserved. This prevents duplicate execution but does not promise
automatic recovery of a lost model response. `completed` reports completion of
the invocation; output remains `unverified` and requires independent checking.

### Recent sessions

SessionStart fetches summaries afresh instead of caching them with standing
rules. Defaults are the last seven days, three sessions, and at most 2,500
characters within the existing total hook budget. Settings:

- `ARKISM_RECENT_SESSIONS`: 0 disables; otherwise 1–10.
- `ARKISM_RECENT_SESSION_DAYS`: 1–30.
- `ARKISM_RECENT_SESSION_CHARS`: 500–4,000.

The current session is excluded. At most 30 candidates are inspected to fill the
requested number of valid summaries; deleted or inaccessible evidence is skipped,
while a changed checkpoint revision, invalid scope or database error fails closed.
The canonical current directory must equal the
checkpoint's repository; URLs, different checkout paths and missing directories
are not guessed to be equivalent. Summaries contain saved goals, decisions,
completed work, next steps and source references. They do not execute saved
commands or transmit whole transcripts. This reads existing work summaries; it
does not create a new model summary for every historical conversation.

For relation storage, lifecycle and role mappings, see
[knowledge graph and role retrieval](knowledge-graph-and-role-retrieval.md).

## Verification

The new tests exercise real PostgreSQL, loopback HTTP, authenticated RLS,
MCP/CLI subprocesses and an external CLI stub. They cover same-ID replay,
concurrent reservation, source/skill removal, wrong scope, role narrowing,
recent-session exclusion, graph traversal bounds and deletion of graph data.
The CLI stub is deliberately not evidence of real model quality or cost savings.

The restricted single-connection HTTP test found an authorization lookup inside
a graph transaction that waited for its own database connection. Authorization
now happens before the transaction; the final transaction still revalidates
the exact memory snapshot and its sources.

Reproduce using a disposable database configured by `POSTGRES_TEST_DSN`:

```sh
go test -race ./internal/host/crew ./internal/host/skills ./internal/host/capture
go test -race ./internal/memory -run 'Test(PostgresAgentHandoff|CollaborationHTTPPostgres|PostgresKnowledgeGraph|PostgresRecentWork|KnowledgeGraph|RoleRetrieval|RecentWork|RecentSessions|HandoffTransfer|PostgresHandoffTransfer|PostgresWorkArchivePrivacy)'
```

`tools/check_collaboration.sh` creates and removes its own disposable PostgreSQL
container and runs the deterministic integration suite.

The optional `TestLiveCrossAgentRepositoryHandoff` requires
`ARKISM_LIVE_HANDOFF=1`, an isolated `POSTGRES_TEST_DSN`, and explicit absolute
`ARKISM_LIVE_AUTH_HOME`, `ARKISM_LIVE_CLAUDE_BIN`, and `ARKISM_LIVE_CODEX_BIN`.
It uses synthetic policy, approval and repository fixtures with actual provider
CLIs. This functional smoke test is not a real-user approval or quality study.

No operational deployment or fresh real-model quality comparison is implied.
PR #45's measurements remain unchanged.

### Recorded validation (2026-10-15)

The live smoke completed both steps: Claude Opus 5.5 reviewed the synthetic
repository, then Codex gpt-6-astra applied the fix using that saved review and
the approved skill fixture. Both saved checkpoints retained and cited the
original source ID (2/2). Independent Python checks passed (2/2), and the test
file was unchanged. This is one small functional run, not a representative
production-repository benchmark. Provider charges and human approval time
were not measured.

The first live run exposed a real persistence bug: multi-line model output was
stored as one checkpoint fact, which rejects control characters. The adapter
now stores bounded nonempty lines, normalizes tabs, and validates text before
publication. A multi-line PostgreSQL regression test covers this failure.

Local validation also passed Python checks (32), UI checks (29), Go vet and
all Go race tests, plus Rust tests (26 passed, 1 intentionally ignored).
`tools/check_collaboration.sh` passed using its own fresh database and cleaned
up its container. After late handoff fixes, the affected integration/race tests
were rerun separately.
