# Development

## Layout

| Path | What it is |
|---|---|
| `cmd/memoryd` | API server and embedding worker (one binary, mode chosen by flags) |
| `cmd/memory-principal` | Registers tokens and permissions in Postgres |
| `cmd/arkism` | Host tools as subcommands: agent hooks, capture, skill sync, model gateway, Discord, backups, PC client |
| `cmd/arkism-crew` | Workflow runner (`serve`, `run CREW_ID`, `hook-url WORKFLOW_ID`) |
| `internal/memory` | Memory, skill, routing, session and privacy logic behind the API |
| `internal/host` | The `arkism` subcommands |
| `internal/crewrun` | Workflow and meeting engine |
| `desktop/src-tauri` | Desktop app shell (Rust, Tauri): built-in mode, SSH connection, backups |
| `desktop/ui` | Desktop app source (ES module entry, screen modules and legacy adapters) |
| `desktop/frontend` | Pinned esbuild tools; build dependencies never enter Tauri assets |
| `api/openapi.yaml` | HTTP API description |

## Requirements

| Tool | Version and use |
|---|---|
| Go | The version in `go.mod`. Tests use `-race`, so a C compiler (gcc) is also needed |
| PostgreSQL | Postgres 17 with pgvector, only for integration tests and server mode. The `vector` extension must live in the `extensions` schema |
| Docker | Only for `tools/check_postgres_local.sh` |
| Node.js | 22 with npm, for UI tests and the Windows frontend bundle |
| Python | 3, for the UI preview |
| Rust (stable) | Only to build or test the desktop app |

## Checks

Local checks, with no credentials (install the pinned minisign verifier for the signing regression suite first):

```bash
bash tools/install-minisign.sh /tmp/arkism-test-tools
export MINISIGN=/tmp/arkism-test-tools/minisign
python3 tools/check_local.py
```

Individual checks:

```bash
go vet ./...
go test -race ./...
node --test desktop/ui/*.test.js
cd desktop/src-tauri && cargo test --locked
```

Core boundary tests must keep at least 90% statement coverage in `tei.go`, `candidate_quota.go` and `context_budget.go`:

```bash
go test -coverprofile=/tmp/arkism-core.out -run 'TestTEI|TestCandidate|TestContext|TestSearchBudget' ./internal/memory
python3 tools/check_core_coverage.py /tmp/arkism-core.out
```

Postgres integration tests start a throwaway Postgres in Docker, run every test against it, and remove it:

```bash
bash tools/check_postgres_local.sh
```

GitHub Actions Checks runs the Go race suite with a disposable pgvector Postgres database and `-tags=integration` on every pull request. It also enforces the core boundary coverage threshold, runs UI and Tauri tests, and builds the Go commands and executes the Windows skill bundle capture test on a Windows runner. Keep both `go` and `go-windows` required in branch protection; a workflow file alone does not configure merge protection.

To run the same tagged Go suite against your own disposable loopback database:

```bash
POSTGRES_TEST_DSN='postgres://arkism@127.0.0.1:5432/arkism_ci?sslmode=disable' \
  go test -race -tags=integration -count=1 ./...
```

The database user must be able to create disposable test databases. The local Docker helper additionally checks restricted database roles and schema ownership; these extra checks are not part of the pgvector CI service job.

Before publishing, maintainers run `ARKISM_PUBLIC_DENYLIST=<their own denylist file> tools/check_public.sh`, which fails if any tracked file matches one of its private regexes.

Memory extraction and retrieval contracts: [design notes](design-notes/memory-contracts.md).

## UI preview

The desktop screens can run in a browser against made-up data, without a real Arkism:

```bash
python3 -I desktop/ui/testdata/preview/serve.py 8795
# open http://127.0.0.1:8795/index.html
```

`desktop/ui/testdata/preview/shot.mjs` takes screenshots of it with Playwright.
The regression harness uses the locked `playwright-core` in `desktop/frontend`:

```bash
npm ci --prefix desktop/frontend --no-audit --no-fund
npm exec --prefix desktop/frontend -- playwright-core install chromium
npm run test:browser --prefix desktop/frontend
```

An existing compatible Chromium can be selected with `CHROMIUM_PATH`. The harness
blocks external requests and uses synthetic native/API fixtures. Set
`ARKISM_UI_DIRECTORY` to `desktop/ui-dist` to check the actual Windows bundle,
and `ARKISM_UI_SCREENSHOTS` to an owned evidence folder.
`ARKISM_LIST_EVIDENCE` selects the list screenshots and request report folder.
The browser suite includes candidate/conflict/skill/trash next-page and retry
flows, real-screen keyboard/typing checks, and a 10,000-row virtualizer fixture.
The `ui-browser-windows` job runs source and production assets on Windows and
compares seven rendered screens. Its remote result must be checked separately.
See [list loading and virtualization](list-performance.md) for exact limits. The structure harness
uses fixed data/time and reduced motion so `compare-ui-snapshots.cjs BEFORE AFTER`
can require identical labels, selection and rendered PNGs. A browser fixture is
separate from a running Windows product or its native WebView.

## UI languages

Screen code writes Korean only. `desktop/ui/i18n.js` swaps the text on screen through one dictionary per language,
`desktop/ui/i18n-<code>.js` (`en`, `ja`, `zh-CN`, `zh-TW`, `es`, `de`, `fr`, `pt`, `vi`, `id`). The picker list lives in
`look.js` (`ArkismLook.languages`) and the loader list in `i18n.js` (`DICTIONARIES`); `i18n.test.js` keeps the two and the
files equal.

`i18n.test.js` fails when a Korean UI string has no entry in a dictionary. After changing Korean text:

```bash
node tools/i18n_sync.mjs                      # what each language is missing or still has after a rewording
node tools/i18n_sync.mjs --todo /tmp/todo.json # the missing keys, with the English as the meaning to translate
node tools/i18n_sync.mjs --apply /tmp/todo.json # merge the translations you wrote into that file
node tools/i18n_sync.mjs --fallback           # fill whatever is still missing with English
```

Fallback rule:

- English is required. Write the English for every new Korean string yourself (in `i18n-en.js` or through `--apply`);
  the tool never invents it.
- Any other language may show the English for a new string until someone translates it. `--fallback` writes the
  English text and lists the key under `"fallback"` in that dictionary. The test accepts a listed key only while its text
  is exactly the English one, and prints how many each language still has.
- A translation passed with `--apply` replaces the fallback and removes the key from the list. A translation is refused
  when it is empty, still has Korean, or changes the `{0}` placeholders.
- Keys that English no longer has are removed from the other languages on the next write.

A text counts with one form ("{0} memories"). The languages with plurals (`en`, `de`, `es`, `fr`, `pt`) therefore have a
hand-written list `one`, the form a word takes after a lone 1 (`"memories": "memory"`). When a new text counts something
new, add its word there. The words after the number change as far as the list knows them, so an adjective in between needs
an entry too (`"new": "new"`).

## Building the desktop app

- Windows: `desktop/installer/build-windows.ps1 -Version X.Y.Z`
- Linux (x86_64): `desktop/build-unix.sh --version X.Y.Z`

A release holds both apps and the server programs ([Releases](#releases)). Both
Windows packaging entry points install the locked tools in `desktop/frontend`,
build `desktop/ui-dist`, validate its source hashes/assets, and pass that folder
as Tauri's frontendDist. The Linux script packs the source UI in `desktop/ui`.
Direct `cargo` tests retain the source UI configuration; they do not prove the
production bundle was built.

```bash
npm ci --prefix desktop/frontend --no-audit --no-fund
node desktop/frontend/build.cjs
node desktop/frontend/check.cjs
node --test desktop/ui/*.test.js
```

`desktop/ui/index.html` uses the source `entry.mjs` for browser development.
Production uses one esbuild module graph with a separate lazy chunk per UI language.
Keep `desktop/ui-dist` and `desktop/frontend/node_modules` in local Git excludes.
See [UI ownership and validation](ui-structure-improvement-plan.md).

Values compiled into the app:

| Name | Use | Default |
|---|---|---|
| `ARKISM_DEFAULT_SERVER` | First server address built into the app | `http://127.0.0.1:8091` |
| `ARKISM_DEFAULT_WORKSPACE`, `ARKISM_DEFAULT_PROJECT` | Scope a server connection opens first | `default` |
| `ARKISM_UPDATE_FEED` | HTTPS update feed the app checks | update check off |
| `ARKISM_UPDATE_PUBLIC_KEY` | Base64 of the complete minisign public-key file compiled into the Windows app | updates refused without a valid key |
| `ARKISM_UPDATE_CHANNEL` | `stable` or `beta` signed manifest | `stable` |
| `ARKISM_SERVER_BIN` | `arkism` path tried first on a server | `/srv/arkism/bin/arkism` |

Coverage floors, measured complexity, repository rules and runner setup:
[quality and maintenance](quality-and-maintenance.md).

## Docs site

`go run ./tools/docsite -out DIR` builds a static site from `guide/*.md`
and `docs/guides/*.md` (a file name is used once across both):
one page per guide, an index, the guide images, each guide's Markdown source,
and [`llms.txt`](https://llmstxt.org/) plus `llms-full.txt` for AI tools. It
needs nothing beyond the Go module (goldmark is already a pinned
dependency). Pick a `DIR` outside the checkout. Links to another guide become its page; links to any other
repository file go to GitHub. A link to a missing file, or to a heading the
target guide does not have (with GitHub's heading IDs), fails the build;
`go run ./tools/docsite -check` only checks, and the Go tests run the same
check on every pull request.

Publishing is off. [`.github/workflows/docs.yml`](../.github/workflows/docs.yml)
skips every job until the owner turns it on:

1. Settings → Pages → Build and deployment → Source: **GitHub Actions**.
2. Settings → Secrets and variables → Actions → Variables: add
   `ARKISM_DOCS_PAGES` with the value `on`.
3. Run the "Docs site" workflow once (Actions → Docs site → Run workflow).
   After that, each push to `main` that changes `guide/` or `docs/guides/` publishes again.

The site is served at `https://<owner>.github.io/<repository>/`, with
`llms.txt` and `llms-full.txt` at its root. To stop publishing, remove the
variable (and unpublish under Settings → Pages if wanted).

## Releases

Pushing a `vX.Y.Z` tag runs [`.github/workflows/release.yml`](../.github/workflows/release.yml). After the quality checks of that exact commit, three jobs build:

| Job | Files | Checked by the job |
|---|---|---|
| `windows` | `Arkism-X.Y.Z-setup.exe`, `Arkism-X.Y.Z-windows.sbom.spdx.json` and `provenance.intoto.jsonl` | the installed app starts its built-in Arkism and can back it up and restore it |
| `linux-desktop` | `Arkism_X.Y.Z_amd64.AppImage` and `Arkism_X.Y.Z_amd64.deb` | the built app starts its built-in Arkism and can back it up, erase it and restore it |
| `server` | `arkism-server-X.Y.Z-linux-amd64.tar.gz` and `arkism-server-X.Y.Z-linux-arm64.tar.gz`, which the app installs on a server over SSH | the amd64 `arkism` reports the version |

The last job signs these files, adds `latest.json` and `SHA256SUMS`, and uploads everything as a **draft release**. It does not start when one of the three jobs failed, and it stops when a file is missing. A maintainer publishes the draft. Minisign update authentication, provenance and the signed checksum inventory are mandatory for public releases. Authenticode remains optional. See [update security](security-operations.md).

The Windows app checks the update feed and installs new versions in the app. The Linux app only says that a newer version exists: download the new file. `latest.json` names the Windows installer alone.

## API contract checks

The OpenAPI document remains JSON-compatible YAML. Its pinned official 3.1
structure schema is vendored under `api/schema`; routine checks need no schema
network access. In a disposable validation environment:

```bash
python -m pip install -r tools/requirements-api-contract.txt
python tools/check_openapi.py
python -m unittest discover -s tools -p test_check_openapi.py
```

The Windows CI job runs the actual Go handlers and exports their responses:

```powershell
$env:ARKISM_OPENAPI_CASES = Join-Path $env:TEMP 'arkism-api-cases.json'
go test -count=1 -run '^TestMemoryList|^TestHTTPRoutes|^TestOpenAPI' ./internal/memory
python tools/check_openapi.py --cases $env:ARKISM_OPENAPI_CASES
```

Actual response-schema coverage includes the memory-list pagination/search cases
and every management operation mapped in `api/management-contracts.json`.
The corpus contains successful requests/responses, anonymous access denial and
unknown-body-field rejection for every management POST. Query values and successful request bodies are validated,
not just response examples. In-memory storage, a local notification fixture and
a deterministic model stand in for dependencies; this is not a live provider or
PostgreSQL integration test.

All production registrations must match the spec in both directions. There
is no undocumented-route allowlist. The reviewed manifest owns summaries, query
semantics and required request fields. Go AST extraction owns DTO JSON names,
types, nullability and omitempty, including the record envelope. Regenerate,
review the diff, and check for source drift:

```bash
python tools/update_api_contracts.py
python tools/update_api_contracts.py --check
```

A write route described without a request body gets one from the DTO its handler
decodes (`x-go-request` marks it as generated); list the fields the handler
insists on under `request_required` in the manifest. `tools/check_openapi.py`
fails when a route that reads a body describes none, or when a route that reads
its scope from the query does not list `workspace_id` and `project_id`: the
generated client method could not work.

The generator fails on unknown DTO syntax. It uses only the local Go standard
library; it does not start the service or download schemas. Runtime checks still
need the actual handlers: source shapes alone cannot prove field semantics or
endpoint authorization. Gateway extension descriptions belong to another
process and are excluded from management-route coverage.

### Client libraries

`sdk/typescript` (typed client, `ArkismClient`) and `sdk/python` (thin client,
standard library only) are generated from `api/openapi.yaml`. Regenerate after
changing the spec; CI fails while they are stale:

```bash
python3 tools/generate_sdk.py
python3 tools/generate_sdk.py --check
```

Each route is one method named by its `operationId`: path parameters first, then
the query object, the body and a `headers` object for documented header
parameters (for example `X-Arkism-Client` on `POST /v1/search`). A
`multipart/form-data` body is an object of its parts; the client sends them in
the order the spec lists them (JSON parts as JSON text, binary parts as given:
a `Blob` or string in TypeScript, bytes or text in Python). `request(method,
path, query, body, headers)` reaches any route. A non-2xx answer raises
`ArkismError` with the status and the server's JSON error body; its message
repeats the server's `code` and `detail`. When no answer came, the status is 0 and
the code is `timeout` or `network_error`. By default one request waits longer than
the server may take for it, sending included: 60 s, 610 s to rename, import or
download a space, and for a body over 240 KB 15 s and 1 s for every 16 KB more.
Set your own limit with TypeScript `timeoutMs` (0 turns it off) or Python
`timeout=` (seconds; `None` turns it off). Node.js itself ends a `fetch` that has no
answer 5 minutes after the request was sent; pass a `fetch` with a longer limit
to wait for more.

Both clients retry `429` and `503` answers: up to 2 extra attempts by default,
waiting what `Retry-After` asks (seconds or an HTTP date) or a doubling delay
from 500 ms, never longer than 30 s at once. Set it per client: TypeScript
`retry: {retries, baseDelayMs, maxDelayMs}`, Python `retries=`, `base_delay=`,
`max_delay=` (seconds); `retries` 0 turns it off. `POST` and `PATCH` are
retried only when the answer carries `Retry-After` (the request was turned
away before any work); a bare `503` may follow partial work, so those surface
unless the caller sets TypeScript `retryUnsafe: true` / Python
`retry_unsafe=True`. The routes that only read (`READ_ONLY_POSTS` in
`tools/generate_sdk.py`, for example `POST /v1/search`) are retried like a `GET`.
A failed connection is not retried. Besides the per-route methods
they have helpers: `recall(scope, query, options)` (`POST /v1/search`),
`reflect(scope, query, options)` (`POST /v1/reflect`), `remember(scope, text,
options)` (one capture; with Python `user_request=True` / TypeScript `userRequest: true`,
only for what the user told you to remember, it is an `explicit_remember` order and active at once
unless the server holds it, a password for example. Without it, whatever the `basis`, it is a
`turn_completed` claim: a candidate that the AI review activates or holds for a person, refused in a
space with `extraction_enabled` off; the answer is 200 even when the claim was refused),
`remember_text`/`rememberText` (the same, answered as one sentence that says whether it was saved,
already known or refused and why), `recall_text`/`recallText(scope, query, options)` (the recall
hits as prompt lines under a header that marks them as data, `""` when nothing
matched), `capture_text`/`captureText(scope, content, options)` (one queued
`POST /v1/memories/ingest` item; extracted claims stay candidates; a document id
appends to that document) and `pages(page)`, which yields every item of a cursor-paged list
by following `next_cursor` (for example
`client.pages(cursor => client.getV1Memories({workspace_id, project_id, cursor}))`).
The runtime and helpers live in `tools/generate_sdk.py`.

Offline tests (fake fetch, local fake server):

```bash
python3 -m unittest discover -s sdk/python/tests
node --experimental-strip-types --test sdk/typescript/test/*.test.ts
```

Both packages are on their registries as `arkism-client` (`pip install
arkism-client`, `npm install arkism-client`), with `arkism-langchain` on PyPI and
`arkism-ai-sdk` on npm. `sdk/typescript/package.json` builds `dist/` with `npm run
build`; `sdk/python/pyproject.toml` builds a wheel. Bump both versions together. To
use changes that are not released yet, install from this repository:

```bash
pip install "arkism-client @ git+https://github.com/FelixBaek/arkism.git#subdirectory=sdk/python"
pip install "arkism-langchain @ git+https://github.com/FelixBaek/arkism.git#subdirectory=sdk/python/adapters/langchain"

npm install --prefix sdk/typescript --no-audit --no-fund   # in a checkout
npm run build --prefix sdk/typescript
npm pack ./sdk/typescript                                  # arkism-client-X.Y.Z.tgz for your project
```

Install `arkism-client` before `arkism-langchain`: pip otherwise looks for the
client on PyPI.

`node_modules` folders are never committed. The `npm ci` above creates
`sdk/typescript/adapters/ai-sdk/node_modules`, whose `arkism-client` entry links
back to `sdk/typescript`; keep it out of commits with `node_modules/` in
`.git/info/exclude` (the repository has no `.gitignore`). The checks job fails
when any tracked path contains `node_modules/`.

Every operation needs a unique `operationId` (`tools/check_openapi.py` fails
otherwise). `python3 tools/update_api_contracts.py` gives a new route without
one a stable name from method and path (`POST /v1/reflect` → `postV1Reflect` /
`post_v1_reflect`, numbered on a clash) and never renames an existing one.

### Framework adapters

Framework adapters connect agent frameworks to Arkism memory. They live in
`sdk/python/adapters/` and `sdk/typescript/adapters/`, one folder per framework,
each a separate package with its own README and quickstart. They are a thin
layer over the client libraries above: every request goes through `ArkismClient`, mostly
`recall_text`/`recallText`, `capture_text`/`captureText` and `remember`. The
framework is a dependency of the adapter package only (a peer dependency in
TypeScript), so installing the base client never pulls a framework in.

Each adapter offers the same three pieces in the framework's own shape:

| Piece | What it does |
|---|---|
| Memory read | Recalls approved memories for the current question and puts them into the model's context as a system message under a header that marks them as data, not instructions (a retriever, a message helper or a model middleware). |
| Memory write | Sends the conversation as `role: text` lines to `POST /v1/memories/ingest`. Extracted claims become candidates; the AI review and the dream activate what is worth keeping and reject the rest; a few, such as a password written out, wait for a person. A session id appends to one document. |
| Tools | `recall_memory` (search approved memories) and `remember` (propose one memory as a candidate). |

A failed request (server down, permission missing) is logged and the agent run goes
on without the memory; `strict=True` (TypeScript `strict: true`) raises it instead.
Sending a conversation needs more than recall: the server answers an agent token
403 unless a person has added `add_document` to the space's MCP tools.

No adapter approves anything: model output always starts as a candidate.
Arkism's AI review and the dream then activate or reject them; a few, such as a
password written out, wait for a person ([server mode](server.md)).

| Framework | Package (folder) | Shape |
|---|---|---|
| LangChain (`langchain-core`) | `arkism-langchain` (`sdk/python/adapters/langchain`) | Retriever, recall system message, message capture, tools |
| OpenAI Agents SDK | `arkism-openai-agents` (`sdk/python/adapters/openai-agents`) | `call_model_input_filter` that adds recalled memories to the instructions, a capturing `Session` wrapper, function tools |
| LangGraph | `arkism-langgraph` (`sdk/python/adapters/langgraph`) | `BaseStore` for `compile(store=...)`: search recalls, put proposes a candidate, delete is refused |
| LlamaIndex | `arkism-llamaindex` (`sdk/python/adapters/llamaindex`) | `Memory` block that recalls on read and captures flushed messages, message capture, tools |
| CrewAI | `arkism-crewai` (`sdk/python/adapters/crewai`) | Agent tools, recalled task context, task callback capture (CrewAI's storage backend takes embeddings, not text) |
| Vercel AI SDK | `arkism-ai-sdk` (`sdk/typescript/adapters/ai-sdk`) | Model middleware, capture, tools |

Offline tests use fake server answers. CI installs each framework at a pinned
version (each Python adapter's `requirements-test.txt` with hashes, into its own
directory, and `sdk/typescript/adapters/ai-sdk/package-lock.json`) and runs them; without the
framework installed, an adapter's tests skip with the reason. The TypeScript
adapter's lockfile links the in-repo `arkism-client` (`file:../..`), so it
installs from a checkout without a registry copy. To run them locally:

```bash
npm ci --prefix sdk/typescript/adapters/ai-sdk --ignore-scripts
for d in sdk/python/adapters/*/; do
  python3 -m pip install --require-hashes --target "${TMPDIR:-/tmp}/arkism-adapter-deps/$(basename "$d")" -r "${d}requirements-test.txt"
  PYTHONPATH="${TMPDIR:-/tmp}/arkism-adapter-deps/$(basename "$d")" python3 -m unittest discover -s "${d}tests"
done
node --experimental-strip-types --test sdk/typescript/adapters/*/test/*.test.ts
```

### Publishing the client packages

The four packages (`arkism-client` and `arkism-ai-sdk` on npm, `arkism-client`
and `arkism-langchain` on PyPI) share one version and are published together by
`.github/workflows/sdk-publish.yml` when a tag `sdk-vX.Y.Z` is pushed (or when it
is run by hand on that tag). The SDK has its own version line, separate from the
app's `vX.Y.Z` tags. The check job refuses to run unless every manifest says
`X.Y.Z`; it then runs the offline tests, builds each package once and checks the
files (`npm pack`, `twine check --strict`, with build tools pinned by hash in
`tools/requirements-sdk-publish.txt`). The publish jobs upload exactly those
files: npm through trusted publishing with provenance, client before adapter;
PyPI through trusted publishing, `arkism-client` in one job and
`arkism-langchain` in a second job that starts only after the first succeeds.
No long-lived registry token is stored.

The workflow does nothing until the owner opts in: each registry has a
repository variable (`SDK_PUBLISH_PYPI`, `SDK_PUBLISH_NPM`), and while it is not
`true` the jobs are skipped.

The OpenAI Agents SDK, LangGraph, LlamaIndex and CrewAI adapters are not in
this workflow yet; install them from a checkout (each README shows how).

One-time setup, done by the repository owner:

1. **GitHub environments.** In the repository settings, create two
   environments, `pypi` and `pypi-langchain` (optionally with required
   reviewers, so a person approves each upload).
2. **PyPI.** Signed in to PyPI, open <https://pypi.org/manage/account/publishing/>
   and add two *pending* trusted publishers, both with owner `FelixBaek`,
   repository `arkism` and workflow `sdk-publish.yml`:
   - project `arkism-client`, environment `pypi`;
   - project `arkism-langchain`, environment `pypi-langchain`.

   The environments must differ: PyPI refuses a second pending publisher whose
   owner, repository, workflow and environment match one already registered
   for another project name. A pending publisher does not reserve the name;
   anyone can still create the project until the first upload creates it, so
   publish soon after adding them. Then set the repository variable
   `SDK_PUBLISH_PYPI` to `true`.
3. **npm.** Both packages exist since 0.2.1, so no token is needed. A new trusted
   publisher expires unless its first publish succeeds within 2 days, so do this
   just before pushing a release tag. With two-factor authentication on for the
   npm account, open *Settings › Trusted Publisher* of both `arkism-client` and
   `arkism-ai-sdk` on npmjs.com, choose GitHub Actions, enter `FelixBaek`,
   `arkism` and `sdk-publish.yml` (no environment), and allow `npm publish`: by
   default npm allows only `npm stage publish`, which this workflow does not use.
   Set the repository variable `SDK_PUBLISH_NPM` to `true` if it is not already.
   After that release succeeds, set *Settings › Publishing access* of both
   packages to require two-factor authentication and disallow tokens, and delete
   the `NPM_TOKEN` repository secret left from the first publish. An expired
   trusted publisher cannot be edited: delete it and add a new one.
4. **Check.** After the first release, the PyPI project pages show
   "Trusted publisher" uploads and `npm view arkism-client dist.attestations`
   lists a provenance attestation.

Each release:

1. Set the same version in `sdk/typescript/package.json`,
   `sdk/typescript/adapters/ai-sdk/package.json` (and its `arkism-client` peer
   range), `sdk/python/pyproject.toml` and
   `sdk/python/adapters/langchain/pyproject.toml` (and its `arkism-client`
   range), then merge.
2. Tag the merged commit `sdk-vX.Y.Z` and push the tag. The workflow starts by
   itself; a failed run can be rerun from the Actions tab on the same tag.

### Extension hooks

A program that embeds `internal/memory` can add its own rules through
`Service.Extensions` without a fork, either as Go values compiled into that
program or, without rebuilding, as out-of-process programs listed in
`ARKISM_EXTENSIONS_FILE` (see [Server mode](server.md), upgrade item 12),
which fill the same fields.

| Field | Interface | When it runs | Effect of an error |
|---|---|---|---|
| `OperationHook` | `BeforeOperation(ctx, actor, op, input) error` and `AfterOperation(ctx, actor, op, input, result, err)` | Around capture, recall, reflect, consolidate and mental model refresh and update (`Op*` names), after authorization and the built-in input checks | `BeforeOperation`: the operation answers 400 (`ErrInvalid` and `ErrExtensionRefused`); `AfterOperation` only observes |
| `TenantHook` | `CheckTenant(ctx, actor, action) error` | After every allowed authorization decision | The action is denied (403) |
| `Endpoints` | `ExtensionEndpoints` | Serves extension routes and MCP tools under Arkism's authorization | A failure answers 503 |
| `JobHook` | `BeforeJob(ctx, job Record) error` | After the worker claims an embedding or webhook job, several at once: webhooks are sent beside the other jobs. Erasure jobs skip it | The attempt fails and the job is retried later |
| `ApproveHook` | `AfterApprove(ctx, Record)` | After a candidate approval is committed | None: it only observes; a panic is logged and contained |
| `RequestHook` | `BeforeRequest(*http.Request) error` | Before routing and authorization of every HTTP request; it gets a copy without a readable body | The request answers 403 (`ErrDenied` and `ErrExtensionRefused`) |

The skill router's MCP server has its own hook in `internal/host/skills`:
`skills.ToolCallHook func(name string, args map[string]any) error` runs before
every tool call; an error refuses the call before anything reaches the server.

Hooks cannot approve anything: captures still land as candidates a person
reviews. Keep hooks fast; they run in the request or worker goroutine. A hook
that refuses also refuses when it panics (fail closed); `ApproveHook` only logs.

To build with extensions, add a file behind a build tag to `cmd/memoryd`
whose `init` sets `daemonExtensions` (a `memory.Extensions`; the daemon copies
it onto the service at start), and, for the MCP hook, a file to `cmd/arkism`
whose `init` sets `skills.ToolCallHook`. Build with `go build -tags <tag>`.
Go's `internal` rule keeps these packages importable only from this module,
and compiled hooks need nothing loaded at run time.

### Management lists and daemon structure

Full-scope management search uses the four documented `POST .../query` routes;
see [list-performance.md](list-performance.md) for filters, cursors and cost limits.
`GET /v1/usage/sessions` now supports global ordering and cursor continuation.
`python tools/update_api_contracts.py --check` prints how many management operations the DTO manifest covers.
`tools/update_api_contracts.py --types <exported-AST.json>` regenerates/checks
contracts using existing parser metadata without compiling an application.
The default invocation still runs the Go AST exporter.

`internal/memory/http.go` owns middleware, deadlines, response handling and the
small dynamic route tables. `http_core_*.go` owns the existing domain handlers;
route registration still goes through the common authorization/payload policy.
`cmd/memoryd/main.go` owns startup sequencing. `daemon_options.go` resolves one
explicit execution mode, `daemon_environment.go` validates environment and
Postgres settings, `daemon_maintenance.go` owns offline operations,
`daemon_service.go` composes service dependencies, and `daemon_runtime.go` owns
HTTP/worker lifecycles. Flags remain compatible, but combining exclusive modes
now fails before opening the database. Recovery permits only API/worker modes.
The frozen complexity baseline is unchanged; existing large functions elsewhere
remain visible technical debt, not a claim of complete server simplification.

### CI와 제품 빌드 실행

일반 PR/main CI는 Go/Rust 테스트 대상과 불활성 fixture를 컴파일하고 원본 UI를
검사한다. 제품 실행파일·설치파일·프런트엔드 배포 번들은 생성하지 않는다.
배포 번들 및 원본/번들 비교는 Checks 수동 실행의 `product_build_checks=true`를
명시했을 때만 실행한다. Release의 Windows 설치파일 생성도 PR에서는 건너뛰며
승인된 태그·수동 릴리스 실행에서만 수행한다. 따라서 PR의 CI 성공만으로
설치파일·업그레이드·배포 번들 검증까지 완료했다고 판단하지 않는다.
