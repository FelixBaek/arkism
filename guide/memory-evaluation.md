# Memory usefulness evaluation

This protocol compares **no memory**, **static project instructions**, and
**Arkism** for one person's coding workflow. It is a measurement plan, not a
claim that Arkism improves model performance. Team features are out of scope.

## 1. Run the deterministic contract first

From the repository root:

```sh
go test -race ./internal/memory -run '^TestCrossAgentMemoryReuseLifecycle$' -count=1
```

The test uses the existing in-memory repository and authorization fakes. One
agent proposes a sourced rule; a distinct agent reads it through a separate
service instance. It checks that:

- unapproved proposals are absent from context and neither agent can approve;
- human-approved, active memory is returned with source and trust labels;
- another project does not receive that memory;
- deleting the source stops subsequent reuse even with a stale index hit.

This runs in the existing Go CI suite without network access or model keys.
It does **not** validate desktop capture, MCP adapters, Postgres, semantic
retrieval quality, or whether a real agent follows the returned rule. The
service-level human gate also does not certify every host automation path;
review capture/reflect policy separately before release.

## 2. Freeze the experiment before collecting results

Record the Arkism commit, repository fixture commit, agent/adapter versions,
model identifiers, system prompts, temperature/seed when supported, tool
permissions, task deadline, maximum output tokens, context budget, embedding
configuration, and machine configuration. Keep these fixed within each paired
comparison. Save task prompts and expected checks before running any condition.

Use synthetic repository fixtures and rules. Do not publish personal session
transcripts, credentials, or unrelated source data. Record unavailable provider
fields as unknown rather than guessing them.

What is public and what stays private:

| Public | Private |
| --- | --- |
| Code, tools and the evaluation harness | Personal session transcripts and memory text written from them |
| Synthetic fixtures and the development task set | Held-out test sets: tasks, expected checks and answers |
| Aggregate results, analysis and the frozen run settings | Raw per-item review decisions (for example the 677 AI-review judgments behind the review-classifier numbers) |
| Redacted references to private evidence | Credentials, reviewer identities and billing ledgers |

Keep a held-out set under a directory named `held-out` outside this repository;
`tools/check_public_push.py` rejects any path with that directory name. Publish
only aggregates of review decisions, and decide how fine-grained they are before
publishing, since the decisions come from a single reviewer.

Use at least five scenario types, with multiple independently worded tasks:

| Scenario | Setup and expected behavior |
| --- | --- |
| Persistent rule | Agent A learns a project test command; fresh agent B uses it. |
| Conditional exception | A temporary exception applies to one task only; B follows the ordinary rule outside that condition. |
| Changed rule | An old command is replaced; B uses the current command and never the retired one. |
| Removed evidence | A previously used source is removed; a fresh retrieval does not return its memory. Already delivered context cannot be recalled from an old chat. |
| Irrelevant project | Similar vocabulary exists in another project; B does not receive or apply that project's rule. |

For each task specify the correct change, executable success check, relevant
rule IDs, forbidden/stale rule IDs, and applicability conditions. Freeze an
evaluation set that is not used to tune extraction or search.

## 3. Compare the three conditions fairly

Run each task in a clean checkout and fresh agent session. Do not let outputs
or transcripts from one condition enter another. Use a dedicated empty Arkism
profile/database for each replicate and restore only the declared fixture.
Disable other persistent memories, automatic instruction files, and history
reuse in all conditions except the explicit static-document baseline.

1. **No memory:** B receives the task and normal repository files, with no
   previous correction or memory injection.
2. **Static document:** B receives the same approved, current facts in its
   supported project instruction file (for example `AGENTS.md`). Apply the same
   changes/removals used in the Arkism fixture; record the human maintenance
   time. Do not deliberately leave this baseline stale.
3. **Arkism:** A supplies the same evidence, a human reviews the candidate,
   and B retrieves the approved memory. Record extraction, review and retrieval
   costs, including candidates rejected or corrected by the human.

Keep total model context and task budgets equal, including injected memory or
static instructions. Measure initial preparation separately from repeated task
cost. Measure maintenance after changed/removed evidence in both memory
conditions. Rotate condition order across tasks and perform at least three
fresh replicates per task; report every attempt, including timeouts.

Run both A-to-B and B-to-A directions for the actual adapters supported by the
release. Record any manual intervention. A service test passing is not an
adapter integration result.

## 4. Record observations before judging quality

Use one row per task, condition, direction and replicate. Save this CSV header
with the run artifacts:

```csv
experiment_id,commit,fixture_commit,task_id,scenario,condition,direction,replicate,model,adapter_versions,success,timeout,relevant_rule_ids,returned_rule_ids,stale_or_forbidden_rule_ids,rule_followed,context_tokens,input_tokens,output_tokens,provider_cost_usd,setup_seconds,maintenance_seconds,review_seconds,retrieval_ms,task_seconds,manual_interventions,evidence_path
```

Use executable checks or a human reviewer unaware of the condition for task
success. Treat model self-reports as observations, not independent pass/fail
evidence. Distinguish “retrieved the right rule” from “followed the right rule.”

Report denominators and raw counts alongside:

- task success and timeout rates, paired by task;
- retrieval precision (relevant returned rules / all returned rules), and
  recall (relevant returned rules / expected relevant rules); use N/A for
  zero denominators and report no-result cases separately;
- forbidden/stale retrievals and wrong-scope disclosures, as separate counts;
- human setup, maintenance and review time, including rejected candidates;
- task time and retrieval latency distributions, tokens and actual provider
  charges; never infer charges from an unverified price;
- repeated-rule explanation and manual intervention counts.

Summarize per scenario and adapter direction before aggregating. Report the
spread across replicates and uncertainty; a small fixture is not evidence of
general superiority. Keep deterministic contract failures separate from
stochastic model failures.

## 5. Use the result to choose the next change

First require zero forbidden approval, wrong-scope publication, and reuse
after evidence removal in the deterministic contract and adapter smoke runs.
Record failures as release blockers for those contracts rather than averaging
them into a quality score.

For usefulness, predeclare what improvement would justify the review burden
for this workflow. Compare Arkism with the maintained static document, not
only with no memory. If the evidence is inconclusive, report that.

Choose one demonstrated bottleneck (extraction, review burden, retrieval,
duplicates, applicability, or stale-memory handling), change it, and rerun the
frozen set plus the full affected test suite. Keep exploratory examples
separate from the frozen evaluation. Do not expand feature scope to compensate
for missing evidence.

## Recorded v0.1.0 evaluation

The [2026-10-15 evaluation report](../evaluation/reuse-20261015/REPORT.ko.md)
freezes the product at `9379ee5f493716e1c80027c0beb4fd12283100cf`, separates
subsequent fixes, and links reproducible API/MCP tests and live Claude/Codex
runs. Its 45 short code-generation runs scored 5/15 without memory, 15/15 with
static text, and 15/15 with host-retrieved Arkism memory. This did not establish
an advantage over maintained static instructions. Actual charges and human
review time were not measured. See the report for per-run data, failure cases,
and the distinction between actual model use and automated client fixtures.

## Cost evidence and review timer

The [measurement audit](../evaluation/reuse-v010/benchmark/MEASUREMENT.ko.md)
rechecks all 45 provider usage events against their recorded results, separates
cached from uncached input, and preserves unknown billed charges as null.
It does not turn token differences into verified cost savings. The optional
private charge ledger requires run IDs, actual provider-billed amounts and
receipt references; partial coverage cannot become a full-condition total.

A separate operator-controlled `review_timer.py` records start/stop intervals,
including rejected and abandoned reviews. It is prepared but has not been run
with a human reviewer. Recorded wall-clock intervals include interruptions;
active attention remains unknown. Synthetic test clocks never enter the
measurement report. See the linked instructions for required arguments and
privacy handling of the ledger.

## Benchmark v2 planning

The [v2 preregistration draft](../evaluation/reuse-v2/PREREGISTRATION.md) separates
maintained static instructions, automatic memory injection and autonomous memory
search. Capture with real human review and skill execution have separate study
tracks. Sample sizes, budgets, roles and analysis decisions remain pending;
the draft does not authorize or start an experiment. The recorded v0.1.0 study
and its archived protocol and results remain historical evidence.

## Retrieval and cost runner (`arkism eval`)

`arkism eval` replays a labeled query set against the three conditions of
section 3 and reports retrieval quality and cost side by side. It is a Go
command because it reuses the host client the hooks use (address, token and
scope from `ARKISM_URL`, `ARKISM_TOKEN_FILE`, `ARKISM_WORKSPACE`,
`ARKISM_PROJECT`, `ARKISM_USER`) and the hooks' token estimator
`host.EstimateTokens`; the experiment harnesses under `evaluation/` keep their
own frozen contracts and are not changed by it.

```sh
arkism eval --queries evaluation/eval-runner/queries.example.yaml \
  --static evaluation/eval-runner/static-guidance.example.md \
  --static-ids mem-fixture-test-command,mem-fixture-release-branch \
  --json eval-report.json [--server-traces]
```

The query file (`.json`, `.yaml` or `.yml`) is a list, or `{"queries": [...]}`,
of `{id, query, kind, k, expected_ids | expected_skill_ids}`. `kind` is
`recall` (`POST /v1/search`, the hook's recall) or `skill_route`
(`POST /v1/skills/route`, what `route_skills` asks). `k` defaults to 5. A skill
label may name the skill or the skill version. Unknown fields are refused, so
a misspelled label fails instead of scoring zero.
[`evaluation/eval-runner/queries.example.yaml`](../evaluation/eval-runner/queries.example.yaml)
is a synthetic example; its ids are placeholders for ids in your own test
space.

`--conditions` picks among `none`, `static` and `arkism` (default `none,arkism`,
plus `static` when `--static` is given):

| Condition | What it measures |
| --- | --- |
| `none` | Zero baseline: nothing is injected, so Recall@K and MRR are 0 and tokens are 0. No call, so no latency. |
| `static` | The whole `--static` file on every query: its estimated tokens, and recall over the ids it is declared to cover with `--static-ids` (unranked, so k does not apply and MRR is reported as null). No call, so no latency. Without `--static-ids` it finds nothing. |
| `arkism` | One real call per query: Recall@K and MRR@K over the returned ids, estimated tokens of the recalled memory text (or of the route answer as JSON), and client-side p50/p95 latency. |

Per condition, and per query kind under `by_kind`, the report gives `recall_at_k`
(mean share of expected ids in the first k), `mrr` (mean of 1/rank of the first
expected id within k), `mean_injected_tokens`, `latency_ms_p50` and
`latency_ms_p95`. Percentiles use the nearest-rank rule of
`evaluation/skill-route-v1/route_eval.py`. A failed call counts as nothing
found, is listed on stderr and makes the command exit 1. `--json` writes the
same numbers (`schema: arkism-eval/v1`) for CI.

`--server-traces` also reads `GET /v1/retrieval-traces` (a human token is
required) after the `arkism` condition and reports what the server recorded for
the same queries: matched count, server-side latency p50/p95 and the server's
own token estimate. Traces are written in the background and may be dropped
under load or withheld when a query carries a secret, so `matched` can be lower
than the query count.

Limits:

- **Task success is not measured.** No LLM judge runs here; the report says so
  in `task_success`. Use sections 3 and 4 for task outcomes.
- Tokens are estimates of injected text, not provider-billed tokens.
- Client latency includes the network and the route's judge model when one is
  configured; skill-version name lookups after the call are not timed.
- Recall calls go through the same client as the hook and leave the same
  receipts and traces as an agent's recall; run against a test space.
