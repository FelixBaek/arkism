# Public benchmarks and recall latency

Arkism ships runners for two public long-term memory benchmarks, LoCoMo and LongMemEval,
and a load tool for recall latency at 10k-100k memories. This page says how to run them,
what was run, and what came out. **Every accuracy number below is from a small subset**,
run to check the pipeline; no full run has been made yet. A full run costs model calls, so
it starts only after its estimate (below) is approved.

Other memory systems publish LoCoMo and LongMemEval numbers they measured themselves, with
their own answer model, judge model, judge prompt and subset. Those numbers are
self-reported and are not comparable with the numbers here, or with each other, unless all
of those settings match. Compare only runs whose settings you can see.

## What the runners do

Both runners follow the benchmark's own protocol, with Arkism in the memory slot:

1. **Ingest.** The conversation history goes through Arkism's normal text ingest
   (`POST /v1/memories/ingest`, one item per session, the session date as the timestamp).
   Every candidate is then approved through `POST /v1/memory_candidates/review_batch`. In
   normal use a person reviews candidates; the benchmark approves all of them and labels
   that as benchmark auto-approval.
2. **Recall.** For each question the runner calls `POST /v1/search` (the request the MCP
   `recall` tool makes) with `limit` 10 and `max_chars` 12000. The recalled memories, one
   line each with their date, are all the answer model sees. Retrieval tokens are counted
   with `POST /v1/context/tokens` (`cl100k_base`).
3. **Answer.** The answer model gets the benchmark's own answer prompt (LoCoMo: the release's
   QA prompts, the two-option form for adversarial questions; LongMemEval: the release's
   chain-of-thought reader prompt).
4. **Grade.** LoCoMo: the release's token F1 with the Porter stemmer (multi-hop split on
   commas, open-domain against the first gold answer, adversarial must say it is not
   mentioned), plus an LLM judge for categories 1-4 that accepts the same fact, date or
   number in other words. LongMemEval: the release's judge prompts per question type,
   including abstention, scored by `yes` in the reply.

Two ingest modes:

- `--mode chunks` (default): each session is split into chunks of at most 1000
  characters and stored as candidates with no model call. This measures retrieval alone.
- `--mode extract`: the server model extracts claims from each session, as a real
  deployment with a server model does. The server model is reached through
  `bench/benchlib/shim.py`, a loopback bridge that sends each call to the chosen backend and
  logs its tokens and cost. The server allows 40 extraction calls per scope per UTC day,
  which fits a LoCoMo conversation but not a LongMemEval history (about 50 sessions each);
  `MEMORY_MODEL_DAILY_LIMIT` raises it.

Models are set per run: `--answer-model` and `--judge-model` take `claude-cli:<model>`
(the local Claude Code CLI), `opencode:<provider/model>`, or `openai:<model>` for any
OpenAI-compatible endpoint (`BENCH_OPENAI_BASE_URL`, `BENCH_OPENAI_API_KEY`). The
LongMemEval paper grades with GPT-4o; use `--judge-model openai:gpt-4o` for a run that is
meant to match it.

## Reproduce

Run only against a server started for the benchmark, never one with real data: the runners
create memories, approve candidates and change the space configuration of the project they
use (`bench-chunks` or `bench-extract` by default).

1. Start an isolated Postgres and `memoryd` as in [server.md](server.md), on ports of your
   choice (the runs here used 55471 for Postgres and 28471 for the API), with
   `MEMORY_DREAM=manual`, a raised `MEMORY_CANDIDATE_DAILY_LIMIT` and an embedder. Grant one
   principal `'*'` on the benchmark projects and keep its token in a file.
2. Start at least one worker (`memoryd --worker`); more workers drain extraction and
   embedding jobs faster.
3. Estimate first. Nothing here calls a model:

   ```sh
   python bench/estimate.py --out ESTIMATE.md
   ```

4. Run a subset, then read `summary.json` in the output directory:

   ```sh
   export ARKISM_BENCH_TOKEN_FILE=/path/to/owner.token
   python -I bench/locomo/run.py --sample-ids conv-26,conv-30 --out results/locomo
   python -I bench/longmemeval/run.py --per-type 5 --out results/longmemeval
   ```

   Each finished question is appended to `rows.jsonl`. A rerun with the same `--out` and
   `--run-id` skips finished questions and retries the ones whose model call failed; a run
   stops handing out questions after three quota or rate-limit errors.

Datasets are downloaded on first use from their official release (LoCoMo from its GitHub
repository, CC BY-NC 4.0; LongMemEval from its Hugging Face dataset, MIT) into
`BENCH_DATA_DIR`; every summary records the SHA-256 of the file it read. They are never
committed.

## Subset results (2026-12-18)

Settings: answer and judge model Claude Haiku 5.5 through the Claude Code CLI on a
subscription; recall `limit` 10, `max_chars` 12000, `aggregate_items` on; embedder
Qwen3-Embedding-0.6B (fp16, local GPU); no reranker; Arkism at commit `4e0ef4fb`, worker built
with the job-drain change (PR #832). Hardware as in the latency section.

### LoCoMo, 2 of 10 conversations (conv-26, conv-30), chunks mode

304 questions. **Subset only.**

| Category | Questions | Official F1 | Judge |
|---|---:|---:|---:|
| single-hop | 114 | 0.524 | 0.886 |
| multi-hop | 43 | 0.359 | 0.721 |
| temporal | 63 | 0.393 | 0.921 |
| open-domain | 13 | 0.167 | 0.846 |
| adversarial | 71 | 0.704 | not judged |
| **all** | **304** | **0.501** | **0.863** (categories 1-4) |

- Retrieval tokens per question: p50 2,586, p95 2,913.
- Recall latency (one client, server busy with the run): p50 1,068 ms, p95 2,415 ms.
- Ingest: 19 sessions became 90 and 67 chunk memories; ingest took 17 s and 11 s, and all
  memories had vectors 52 s and 28 s after the start.
- Cost as reported by the CLI: answers $0.334, judge $0.103 (304 + 233 calls). Each CLI call
  also writes about 5,000 tokens of the CLI's own prompt to the cache, which an API call
  would not.

The answer model often answers in full sentences, which lowers token F1 against short gold
answers while the judge accepts them; read F1 and the judge together.

### LoCoMo, extract mode, pipeline check

conv-26, first 20 questions, the server model (Claude Haiku 5.5 through the shim) extracting
claims: 26 extraction calls produced 161 candidates for $0.049; F1 0.386 and judge 0.60 on 20
questions, with about 300 retrieval tokens per question. Twenty questions are too few to
compare with chunks mode; this run only shows the extract path works end to end.

### LongMemEval-S, 12 of 500 questions, chunks mode

The first two questions of each of the six question types (`--per-type 2`), each with its
own history of about 48 sessions. **Subset only**, and too small to read per-type numbers
from: one question is 50 points of a type. It has no abstention question.

| Question type | Questions | Correct |
|---|---:|---:|
| single-session-user | 2 | 2 |
| single-session-assistant | 2 | 2 |
| single-session-preference | 2 | 0 |
| multi-session | 2 | 1 |
| knowledge-update | 2 | 2 |
| temporal-reasoning | 2 | 2 |
| **all** | **12** | **9 (0.75)** |

- Retrieval tokens per question: p50 2,333, p95 2,551.
- Recall latency: p50 1,729 ms, p95 2,290 ms (server busy ingesting the next question).
- Ingest: 578 sessions became 6,592 chunk memories in 89 minutes with one worker, two
  questions at a time: about 7.4 minutes per question, almost all of it extraction and
  embedding jobs. Five histories finished with one extraction job left running (see the
  findings below); their other sessions were searched as usual.
- Cost as reported by the CLI: answers $0.017, judge $0.006 (12 + 12 calls).

The judge was Claude Haiku 5.5, not the paper's GPT-4o.

## Full-run estimate

`bench/estimate.py` counts the calls from the datasets and takes tokens per call from the
subset summaries. At list prices (USD per 1M tokens in `bench/benchlib/prices.json`; check
them before quoting):

| Full run (answer + judge) | Calls | Haiku 5.5 | Sonnet 5.5 | Opus 5.5 | gpt-4o |
|---|---:|---:|---:|---:|---:|
| LoCoMo, 10 conversations, 1,986 questions | 3,526 | $1.58 | $31.69 | $63.38 | $38.10 |
| LongMemEval-S, 500 questions | 1,000 | $0.62 | $12.37 | $24.73 | $14.19 |

- Token sizes were measured through the Claude Code CLI, which adds about 5,000 tokens of its
  own prompt to each call, so the table overstates a direct API call.
- LoCoMo extract mode adds about 370 server-model calls (about $0.64 with Haiku 5.5).
- LongMemEval extract mode needs about 48 extraction calls per question, above the server's
  default of 40 per scope per UTC day, and about 24,000 calls in all; it is not practical as is.
- Wall time on the machine below is bound by ingest, not by the model: about 1.5 hours for
  LoCoMo and about 60 hours for LongMemEval-S chunks mode with one worker (7.4 minutes per
  question).
- On a Claude subscription the calls count against the plan's usage limits instead of
  money; a 4,500-call run needs several limit windows. The runner stops after three quota
  errors, and a rerun resumes.

## Recall latency at scale

`bench/scale/seed` (Go) writes straight to the benchmark database (`MEMORY_DATABASE_URL`) and
fills one scope with synthetic memories: copies of one template
memory with generated text and either real embeddings from the configured embedder
(`-embed-url`) or random unit vectors (`-random-vectors`, which says nothing about vector
recall quality). `bench/scale/latency.py` then times `POST /v1/search` per lane and, with
`--capture N`, the time from ingest to embedded.

```sh
MEMORY_DATABASE_URL=postgres://... go run ./bench/scale/seed -token-file owner.token -scope default/bench-scale/scale-10k \
  -template-id <id from latency.py --make-template> -embed-url http://127.0.0.1:<port>/embed -n 10000
python -I bench/scale/latency.py --user scale-10k --queries 20 --out latency-10k.json
```

Machine: AMD Ryzen 7 5800X (8 cores), 64 GB RAM, NVMe SSD, Windows 11; Postgres 17.6 with
pgvector 0.8.1 on the same machine (shared_buffers 2GB, work_mem 64MB, effective_cache_size
4GB); embedder Qwen3-Embedding-0.6B on an RTX 3070; one worker. Real embeddings, one client,
sequential requests, `limit` 10, server otherwise idle. 10k: 20 queries per lane; 100k: 5
queries per lane (so p95 is the largest value). **1M was not run**: seeding runs at about
20-35 memories a second, so it would take about 10 hours.

Recall p50 / p95 in ms, before and after PR #843, which keeps the embedding vector out of
the `doc` column (same rows):

| Memories in the scope | Lane | Before | After |
|---|---|---:|---:|
| 10k | exact | 775 / 1,372 | 204 / 684 |
| 10k | keyword | 4,050 / 5,620 | 1,098 / 1,387 |
| 10k | vector | 6,813 / 8,267 | 1,740 / 2,271 |
| 10k | hybrid | 7,411 / 8,394 | 2,251 / 2,664 |
| 100k | exact | 16,211 / 19,321 | 1,700 / 2,390 |
| 100k | keyword | 37,791 / 39,272 | 6,966 / 8,156 |
| 100k | vector | timed out (45 s) | 12,331 / 13,962 |
| 100k | hybrid | timed out (45 s) | 15,540 / 16,226 |

Capture: 300 short notes into a fresh scope were accepted at 8.2 items/s and were all
extracted, approved and embedded after 143 s (2.1 items/s end to end, one worker).

The vector lane computed the distance to every vector in the scope (twice: once for the
nearest-match cut, once for the rows), so it grew linearly with the scope. It now asks the
HNSW index on memories (`memory_records_memory_graph_vector`) once a scope holds 5,000
memories, with an iterative scan in strict order so every tenant, RLS and lifecycle filter
still applies, and ranks the index's candidates by the exact distance; smaller scopes, and an
index scan that cannot fill the candidate window, read the scope exactly in one pass.
Measured in the store (`Postgres.Search`, vector lane only, `limit` 10, as the application
role through RLS, same rows and machine as above, 11 queries per scope made from pairs of
stored embeddings, first query excluded from p50):

| Memories in the scope | Vector lane p50 before | After |
|---|---:|---:|
| 500 | 49 ms | 30 ms |
| 10k | 1,074 ms | 59 ms |
| 100k | 9,385 ms | 31 ms |

The top 10 were the same as the exact scan's for all 22 queries at 10k and 100k
(`hnsw.ef_search` 200; 100 gave 106 and 109 of 110 rows).

The keyword lane matched on `search_tokens`, but PostgreSQL ran the jsonb lifecycle and
criteria filters (`doc->>'status'`, `effective_at`, `expires_at`, `approved_by`, `reach`
and the rest) on every memory in the scope before the term match, and each `doc->...`
fetched and decompressed the whole toasted document again: about 3.2 million buffer hits
and 5 s for one query at 100k (`EXPLAIN (ANALYZE, BUFFERS)`). The ranking also copied each
row's `search_tokens` (concatenated with an empty vector) and parsed every query term again,
for every term of every candidate row. The lane now matches and ranks first and applies the
filters to the best candidates only (four times the rows it reads); if they drop so many
that fewer rows than asked for remain, it filters every match with `doc` read once per row.
The rows and their order are unchanged. Under row-level security the `@@` operator is not
leakproof, so PostgreSQL still reads every row of the scope for the match (about 65 ms at
100k); a query whose words appear in most memories also ranks most of them. Measured in
the store (`Postgres.Search`, keyword lane only, `limit` 10, as the application role
through RLS, same rows and machine as above, 23 queries per scope: the first six words of
twelve stored memories, ten in the forms `bench/scale/latency.py` uses and two that match
nothing; first query excluded from p50):

| Memories in the scope | Keyword lane p50 before | After | Largest after |
|---|---:|---:|---:|
| 500 | 52 ms | 37 ms | 67 ms |
| 10k | 712 ms | 103 ms | 157 ms |
| 100k | 7,179 ms | 560 ms | 796 ms |

All 69 queries returned the same memories in the same order before and after.

## Findings from these runs

- **Fixed:** the worker claimed one job per round (PR #832, embedding throughput 0.42 to
  about 2.5 jobs/s), and every memory's `doc` carried its vector as text (PR #843, recall
  3.7x to 9.5x faster at 10k-100k).
- **Open:** when a chunks-mode extraction job fails inside the API process, its follower
  stops and leaves the job `running` under its lease; nothing resumes it. About 1 job in 50
  stayed `running` during the LongMemEval subset (five of twelve histories lost one session).
- **Open:** three workers on one queue drained jobs slower than one.
- **Fixed:** the vector lane scanned the whole scope (100k memories: 9.4 s to 31 ms in the
  store, above).
- **Fixed:** keyword recall filtered every memory in the scope before matching (100k
  memories: 7.2 s to 0.56 s in the store, above).
