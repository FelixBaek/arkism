# Public benchmark harness

Runners for LoCoMo and LongMemEval and a recall-latency load tool. How to run them, what was
run, and the results: [guide/benchmarks.md](../guide/benchmarks.md).

| Path | What it does |
|---|---|
| `locomo/run.py` | LoCoMo: ingest each conversation, answer from recall, official token F1 plus an LLM judge |
| `longmemeval/run.py` | LongMemEval-S: one history per question, the official reader and judge prompts |
| `estimate.py` | Model calls and list-price cost of a full run, before running it |
| `scale/seed` | Go tool: fills one scope with 10k-1M synthetic memories (real or random vectors) |
| `scale/latency.py` | Recall p50/p95/p99 per lane and capture throughput on a seeded scope |
| `benchlib/` | API client, model backends, the loopback model shim, prices, Porter stemmer |
| `tests/` | Offline tests of scoring and prompts (`python -m unittest discover -s bench -p 'test_*.py'`) |

Datasets are downloaded at run time into `BENCH_DATA_DIR` (default `~/.cache/arkism-bench`)
and never committed. LoCoMo is CC BY-NC 4.0; LongMemEval is MIT.

Run these only against a server started for the benchmark: they create memories, approve
candidates automatically and change the space configuration of the project they use.
