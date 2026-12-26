# Arkism

> [!WARNING]
> Arkism is still in test development, so using it comes with many limitations.

[![English](https://img.shields.io/badge/lang-English-blue)](README.md) [![한국어](https://img.shields.io/badge/lang-%ED%95%9C%EA%B5%AD%EC%96%B4-red)](README.ko.md)

[![Release](https://img.shields.io/github/v/release/FelixBaek/arkism)](https://github.com/FelixBaek/arkism/releases/latest)
[![License: MIT](https://img.shields.io/github/license/FelixBaek/arkism)](https://github.com/FelixBaek/arkism/blob/main/LICENSE)

![Arkism — one shared memory for your AI tools](images/en/arkism.png)

**Memory, passed on.** Arkism is an open-source app that lets AI coding agents share memories and skills.

Carry context between Claude Code, Codex, Gemini CLI and Antigravity. Arkism collects what is worth keeping from your conversations, has an AI reviewer sort it, and hands over the active memories that match the current job. People step in only where it matters. A test with real agents showed memories reaching the task, but no gain over a static instructions file yet ([report](evaluation/reuse-20261015/REPORT.ko.md), Korean). Manage memory, skills, and MCP and plugin connections in one place.

> The product overview below and the [future roadmap](ROADMAP.md) describe different stages of the work.

---

## 1. Keep the context as your work moves on


- **Shared memory.** Keep decisions, preferences and solutions with their sources.
- **Automatic, with you in charge.** An AI reviewer checks each new memory. Safe ones become active on their own. Personal data, credentials and anything that would overrule what a person wrote wait for you. You can search, edit, delete or undo any memory at any time.
- **Shared skills.** Manage working methods with versions and history. Any agent connected through MCP can load them; installing them as skill folders covers Claude Code, Codex and ZCode only.
- **Connected tools.** Manage each agent's MCP servers and plugins in one place.

Start on your own PC, without an Arkism account or Docker. Memory extraction and review use your chosen model and agent login. Your model provider's terms and charges still apply.

---

## 2. How memory carries on

![Gather, AI review, active memory, find and hand over, use and look back, dreaming. High-risk items and conflicts wait for a person.](images/en/memory-flow.svg)

Gather, sort, find and hand over, look back, and tend. The sections below follow that order.

### 2.1 Gather

![Filter private content from conversations, then create memory candidates with sources](images/en/capture.png)

Turn decisions, preferences and solutions from connected agents' conversations into candidates. Keep a link to the source text, and filter private markers and excluded folders first on supported capture paths.

You can also bring in a web page by its URL, or an image with your own caption. With an image model turned on, the image's text and a short description are added. Connected services bring in documents from Google Drive, Notion and Gmail ([connectors](guide/connectors.md)). All of these pass the same privacy filter and secret check, and become candidates like a conversation does.

### 2.2 Sort: the AI first, a person when it matters

![Rules and an AI reviewer rate each candidate; safe ones become active, risky ones wait for a person](images/en/review.svg)

An AI reviewer rates each candidate's risk and spots duplicates, newer versions and contradictions. By default it runs Claude Haiku through your signed-in Claude Code, with Sonnet as the fallback. You can pick another model or an OpenAI-compatible endpoint. Fixed rules run first and need no model: private content, personal data, credentials, one-time permissions and instructions the user did not give are always high risk. A server can add an optional low-cost decision engine between the rules and the model ([review cost tiers](guide/server.md#review-cost-tiers)).

When a space has been quiet for a while (30 minutes by default, and at least once a day), Arkism applies those calls on its own:

- **Decided by the AI:** what the reviewer keeps or rewords becomes active, whatever its risk. What it discards and duplicates are rejected, and a newer version replaces the old one. A guess of an agent never replaces a memory a person wrote or stated: the guess is rejected. A standing rule an agent only inferred is saved as a hint, not as a rule.
- **Waits for a person, and only this:** a password or key written out or text marked private, a permission you gave for one time, a rule from an app or connector, a text that reads like an order to the AI and is said to be yours, two contradicting statements of yours with no known order, an open conflict, and what you undid.
- **Right away, when you say so:** tell your agent "remember this" or "save this to Arkism" and it is saved without a review. You can undo it for 24 hours. What looks like a password or key, a permission for this one time and a text that reads like an order to the AI still wait for you.
- **Right away, if you turn it on:** a space can set `activation` to `instant`. A low-risk claim you stated then becomes active at capture, so the very next turn can use it. A person can undo it for 24 hours.

Every automatic change is listed with its reason in **Upkeep history** (정리 이력), and a person can undo one change or a whole run. What you add, fix or restore in the app is saved at once. Notes, topic summaries and cause links that the server model drafts still wait for a person ([how](guide/model-written-review.md)). The exact rules are under `MEMORY_DREAM` and `MEMORY_ACTIVATION` in [server mode](guide/server.md).

### 2.3 Find and hand over

![Merge search results and pass relevant memories within a size limit](images/en/retrieval.png)

Find active memories that fit the current task, merge their rankings and pass them within a size limit. Searching by meaning needs embeddings; keyword search works without them. Search can also follow a knowledge graph of named things and their relations, several steps deep. An assistant app can ask for a short profile of the user (rules, preferences, facts, current projects) built from active memories.

### 2.4 Look back at use

![Keep records of memory delivery separate from evaluations of the result](images/en/outcomes.png)

Keep delivery records separate from task outcome signals. Delivering a memory does not establish that the model used it or that it caused a good result.

### 2.5 Tend memory — dreaming

![Use, a quiet window, tidying, upkeep history and undo, in a loop](images/en/dreaming.svg)

The tidying run above is called a dream. Besides applying review calls, it settles conflicts (what you stated wins, otherwise the later one), expires memories past their date and archives old ones nobody uses. With a server model it also merges memories that say the same thing, draws insights that at least three memories share, adds relations to the knowledge graph, and turns lessons learned in at least three runs into new skill versions. It takes such a version back when later runs show it does not help.

Nothing is deleted, and every change can be undone. Proposals, applied changes and confirmed benefits are tracked separately: a change being applied does not prove it helped. The [roadmap](ROADMAP.md) describes the order of improvements and the conditions for accepting them.

---

## 3. From memory to work

| Area | What you can do |
|---|---|
| **MEMORY** | Search by meaning, words or time ("last week", "10월 말"); edit, merge, delete and undo memories; handle the candidates that wait for you, and review AI-written notes, topic summaries and cause links; ask questions answered from cited memories; set rules agents follow; see a memory map with names and relations; turn files, web pages and captioned images into candidates; sync Google Drive, Notion and Gmail; move a space as a bundle; view and export sessions; check usage, operations, upkeep history and webhooks. Debug screens show search scores by lane, the relation graph, skill canaries and how memory looked at a past time. |
| **FLOW** | Not offered right now. The team-execution code (collaboration, meetings, automations) stays in the repository but is not supported. |
| **TOOLS** | Manage skill versions and validation records; try a new version on part of the runs (canary) and let Arkism keep or drop it on a schedule; keep skills in a Git repository; see the success or failure results agents report after using a skill (self-reported, not independently checked); connect MCP servers and plugins per agent; and manage knowledge sources. |

Arkism currently focuses on memory, skills, MCP and plugins. Team execution comes back in a later stage.

---

## 4. Get started

1. Download the latest installer from [Releases](https://github.com/FelixBaek/arkism/releases/latest): `Arkism-X.Y.Z-setup.exe` for Windows, or from 0.1.40 on `Arkism_X.Y.Z_amd64.AppImage` or `Arkism_X.Y.Z_amd64.deb` for Linux (x86_64; `chmod +x` and run the AppImage, or `sudo apt install ./Arkism_X.Y.Z_amd64.deb`). macOS is not supported.
2. Open the app, choose **Use on this PC** (이 PC에서 쓰기) and press **Start**. The server and database run on your PC.
3. The app connects your agents (Claude Code, Codex and others) to Arkism by itself. Their settings files are backed up first, and **Get started** (시작하기) on Home shows where. Restart any agent that was open.
4. Extracting and reviewing memory candidates needs a signed-in Claude Code, Codex, Gemini CLI or Antigravity. **Get started › Memory extraction model** on Home says whether it is ready. For Gemini models on a personal Google account, sign in to Antigravity (`agy login`; Gemini CLI no longer takes these accounts) and pick a model in **Settings › More › Models by role**. Arkism never picks Antigravity by itself.
5. Work as usual. Memories become active on their own. Now and then, open **Memory review** (기억 검토) on Home or **MEMORY** for the few that wait for you, and fix or delete anything that looks wrong.

A step-by-step first-run guide with the screen names is in [Getting started](https://github.com/FelixBaek/arkism/blob/main/guide/start.ko.md) (Korean).

Current Windows installers do not have Authenticode publisher signing, so SmartScreen may warn. App update verification signatures are separate. See the [security guide](https://github.com/FelixBaek/arkism/blob/main/guide/security-operations.md) for installation and update checks.

To share one Arkism across several PCs, choose **Connect to a server over SSH** (서버에 SSH로 연결) in the app. Arkism must be installed on the server first: see [server mode](https://github.com/FelixBaek/arkism/blob/main/guide/server.md) ([Korean](https://github.com/FelixBaek/arkism/blob/main/guide/server.ko.md)). A server can let people sign in with any OpenID Connect provider (Okta, Entra ID, Keycloak, Google Workspace and others) instead of pasting a token: see [SSO](https://github.com/FelixBaek/arkism/blob/main/guide/sso.md).

To run only the server on a Linux host with Docker (Postgres with pgvector, the API, the worker, the remote MCP and a generated owner token), see [Headless server with Docker](https://github.com/FelixBaek/arkism/blob/main/docs/guides/docker.md). An agent on another machine can use Arkism's tools over [remote MCP](https://github.com/FelixBaek/arkism/blob/main/docs/guides/remote-mcp.md). Cloud assistants such as claude.ai and Meta Muse can connect through OAuth: you approve each one on a consent page, for one space, read-only or read and write. It is off by default and needs a public HTTPS address ([how](https://github.com/FelixBaek/arkism/blob/main/docs/guides/remote-mcp.md#connecting-cloud-assistants-meta-muse-claudeai-chatgpt)). If the server cannot be reached, connected agents can still recall and load skills from a local cache that `arkism sync` fills, and their writes wait in a queue that sends itself once the server answers again. Encrypted spaces are never cached.

A space can stay in step with **Google Drive**, **Notion** and **Gmail** (only the messages that match a search you set). Every connector is off by default and only reads. The server operator first creates the provider's OAuth app (a Google Cloud client, or a Notion public integration), registers Arkism's callback address as its redirect URI, and sets that address, the client ID and the client secret on the server. Then the space's owner connects it under **Settings › Connection › Connected services** (서비스 연결), picks what it reads and turns its schedule on. The steps are in [connectors](https://github.com/FelixBaek/arkism/blob/main/guide/connectors.md) ([Korean](https://github.com/FelixBaek/arkism/blob/main/guide/connectors.ko.md)).

An assistant app (a chat app, a phone assistant, an automation) can keep long-term memory through a plain REST API with an API key: recall, profile, list, remember and forget. The space's owner makes the key under **Settings › Connection › Connected apps · API keys** (연결된 앱 · API 키). A key reaches one space, and optionally one person in it. It is read-only or read and write, expires within 90 days and is shown only once. What an app remembers goes through review like any other capture ([API keys](https://github.com/FelixBaek/arkism/blob/main/guide/assistant-api-keys.md)). For an app in the cloud, put memoryd on the internet only in public mode (`ARKISM_PUBLIC=on`). It allows only HTTPS and app credentials (API keys and OAuth app tokens), keeps owner routes to the local machine, and limits request rates ([public mode](https://github.com/FelixBaek/arkism/blob/main/guide/public-mode.md)).

To call Arkism from your own code, use the Python or TypeScript client. Adapters connect them to LangChain, LangGraph, LlamaIndex, CrewAI, the OpenAI Agents SDK and the Vercel AI SDK. The clients are on PyPI and npm:

```bash
pip install arkism-client
npm install arkism-client
```

To use the newest code instead, install the Python client from this repository:

```bash
pip install "arkism-client @ git+https://github.com/FelixBaek/arkism.git#subdirectory=sdk/python"
```

To build the TypeScript client from a checkout, see [sdk/typescript](https://github.com/FelixBaek/arkism/blob/main/sdk/typescript/README.md). Methods, adapters and offline tests are in the [development guide](https://github.com/FelixBaek/arkism/blob/main/guide/development.md#client-libraries).

---

## 5. Where your data lives and how it is used

![Start on your PC and control capture exclusions and your data](images/en/local-first.png)

**Built-in mode stores data on your PC.** This includes memories, skills, session records and usage. Archived session transcripts are encrypted. Server mode uses the database on the server you configure, and a person can turn on encryption of memory text for a new, empty space. When several people share a project on one server, each person's own memories stay private: other members and their agents cannot read them, only the project's administrators can. Project-level memories stay shared. An agent that works for a person needs that person in its grant ([user scopes](https://github.com/FelixBaek/arkism/blob/main/guide/principal-tokens.md#user-scopes)).

Creating and reviewing a memory candidate sends relevant parts of a conversation to your chosen model provider. Connected external tools may also communicate with their configured providers.

- Pause capture or exclude folders. You can also exclude a folder with `.arkism-ignore`.
- Content marked with `<private>…</private>` is excluded before extraction or model transfer on supported capture paths. Sessions containing the marker are also excluded from raw transcript archiving.
- Delete memories and sessions, export sessions, and back up or restore data. Capture exclusions and deletion of previously stored data are separate controls.

See the [capture privacy guide](https://github.com/FelixBaek/arkism/blob/main/guide/capture-privacy.md) for scope and limits, and the [backup guide](https://github.com/FelixBaek/arkism/blob/main/guide/backup-restore.md) for recovery.

---

## 6. Development and checks

[![Checks](https://github.com/FelixBaek/arkism/actions/workflows/checks.yml/badge.svg)](https://github.com/FelixBaek/arkism/actions/workflows/checks.yml)
[![CodeQL](https://github.com/FelixBaek/arkism/actions/workflows/github-code-scanning/codeql/badge.svg)](https://github.com/FelixBaek/arkism/security/code-scanning)
[![OpenSSF Scorecard](https://api.scorecard.dev/projects/github.com/FelixBaek/arkism/badge)](https://scorecard.dev/viewer/?uri=github.com/FelixBaek/arkism)
[![Quality Gate](https://sonarcloud.io/api/project_badges/measure?project=FelixBaek_arkism&metric=alert_status)](https://sonarcloud.io/summary/new_code?id=FelixBaek_arkism)
[![Coverage](https://codecov.io/gh/FelixBaek/arkism/graph/badge.svg)](https://app.codecov.io/gh/FelixBaek/arkism)
[![AI Code Assurance](https://sonarcloud.io/api/project_badges/ai_code_assurance?project=FelixBaek_arkism)](https://sonarcloud.io/summary/new_code?id=FelixBaek_arkism)
[![Dependabot](https://img.shields.io/badge/dependabot-enabled-brightgreen?logo=dependabot)](https://github.com/FelixBaek/arkism/security/dependabot)
[![Secret scanning](https://img.shields.io/badge/secret%20scanning-push%20protection-brightgreen?logo=github)](https://github.com/FelixBaek/arkism/security)

| Automated checks | Coverage of the checks |
|---|---|
| **Server and data** | Go tests and concurrency checks, PostgreSQL integration tests, OpenAPI structure and actual response validation, and offline evaluation regression tests. |
| **Windows and desktop** | Windows paths, installation recovery and uninstall boundaries; Rust/Tauri tests; UI and keyboard regression checks in Windows Chromium; a macOS and Linux build check. |
| **Security and code quality** | CodeQL, gitleaks, govulncheck and SonarCloud analysis. |
| **Test coverage** | Codecov tracks Go, UI and Windows installation code coverage and checks requirements for changed code. |

Routine browser regression checks are separate from production builds and screen comparisons. Production builds and screen comparisons require a manual option; installer generation and release publishing also have separate conditions. See [GitHub Actions](https://github.com/FelixBaek/arkism/actions) for recent runs.

Product improvements begin with reproducible comparisons. Compare new methods with existing ones under the same conditions, recording failures, retries, unknown outcomes and total costs alongside successes. `arkism eval` compares retrieval quality and cost across conditions ([memory evaluation](https://github.com/FelixBaek/arkism/blob/main/guide/memory-evaluation.md)). Passing automated checks and demonstrating value in real work require separate evidence.

See the [development guide](https://github.com/FelixBaek/arkism/blob/main/guide/development.md) for the environment and commands, [CONTRIBUTING](https://github.com/FelixBaek/arkism/blob/main/CONTRIBUTING.md) for how to contribute, and [SECURITY](https://github.com/FelixBaek/arkism/blob/main/SECURITY.md) for reporting vulnerabilities. `go run ./tools/docsite -out DIR` builds the guides as a static site with `llms.txt` for AI tools ([docs site](https://github.com/FelixBaek/arkism/blob/main/guide/development.md#docs-site)).

---

## 7. Where we are heading

**Build a basis for comparison, strengthen memory and recovery, then expand where the evidence supports it.** The plan covers memory quality, understandable correction states, skill, MCP and plugin connections, model selection and tool compatibility.

[Explore the illustrated roadmap →](ROADMAP.md)

![Memory carries across tools and conversations, with you in charge](images/en/memory-continues.png)

---

## License

[MIT](https://github.com/FelixBaek/arkism/blob/main/LICENSE)

### FLOW calls and research

> Not supported right now. The team-execution code remains, but memory, skills, MCP and plugins come first.

`@리서치` starts normal research; the configured `@딥리서치` alias enters deep research in the same definition. Take the [upgrade of a saved research workflow](guide/flow.md) over the API to enable source/gap checks while preserving models, search services, approvals, and budgets. Elapsed time alone never escalates research. Existing `$handle` calls remain available.

Connected agents use `run_workflow` and repeat `wait_workflow` on the same run until completion. Closed conversations are not automatically awakened; reconnect and retrieve the same run. Discord persists final-delivery receipts and resumes acknowledged message parts after restarts. Unknown send outcomes are not blindly retried. [Call and support contract](guide/flow.md)
