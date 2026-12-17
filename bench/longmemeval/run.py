"""LongMemEval runner: for each question, ingest its timestamped history through Arkism, answer
from Arkism's recall with the release's reader prompt, and grade with the release's judge prompts.

  python bench/longmemeval/run.py --token-file owner.token --out results/lme --per-type 5

Run it only against an isolated server started for the benchmark. See guide/benchmarks.md.
"""
import json
import os
import sys

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
from benchlib import datasets, pipeline, runner  # noqa: E402
from longmemeval import protocol  # noqa: E402


def parse_args(argv=None):
    ap = runner.common_args(__doc__.splitlines()[0])
    ap.add_argument("--dataset", default="longmemeval_s_cleaned.json", choices=["longmemeval_s_cleaned.json", "longmemeval_oracle.json"])
    ap.add_argument("--per-type", type=int, default=0, help="stratified subset: N questions per question type (0 = all 500)")
    ap.add_argument("--seed", type=int, default=20261218)
    return ap.parse_args(argv)


def run_question(args, client, answerer, judge, entry, prior=None):
    """prior is an earlier row of this question whose model call failed: its history is
    already stored, so only the answer and judge calls are repeated."""
    user = f"lme-{entry['question_id']}-{args.run_id}"[:120]
    ingest = prior["ingest"] if prior else {"skipped": True}
    if not args.skip_ingest and not prior:
        ingest = pipeline.ingest_history(client, user, protocol.ingest_items(entry))
    items, memories, recall_ms = pipeline.recall(client, user, entry["question"], args.recall_limit, args.recall_max_chars, not args.no_aggregate)
    ans = answerer.complete(protocol.reader_prompt(entry, memories, args.mode), system=protocol.READER_SYSTEM, max_tokens=1024)
    row = {"qid": entry["question_id"], "user": user, "question_type": entry["question_type"], "task": protocol.task(entry),
           "question": entry["question"], "gold": entry["answer"], "hypothesis": ans.text, "recall_ms": round(recall_ms, 1),
           "recalled": len(items), "retrieval_tokens": client.count_tokens(user, memories) if memories else 0,
           "ingest": ingest, **runner.completion_fields("answer", ans)}
    if not ans.error:
        j = judge.complete(protocol.judge_prompt(entry, ans.text), system="You are a helpful assistant.", max_tokens=10)
        row.update(correct=None if j.error else int(protocol.judge_label(j.text)), judge_raw=j.text, **runner.completion_fields("judge", j))
    return row


def summarize(rows, env, data_sha, dataset):
    ingests = [r["ingest"] for r in rows if not r["ingest"].get("skipped")]
    items = sum(i.get("items", 0) for i in ingests)
    secs = sum(i.get("ingest_ms", 0) for i in ingests) / 1000
    return {"benchmark": "LongMemEval", "dataset": dataset, "dataset_sha256": data_sha, "environment": env,
            "scores_by_type": pipeline.summarize(rows, "question_type", ["correct"]),
            "scores_by_task": pipeline.summarize(rows, "task", ["correct"]),
            "retrieval_tokens": pipeline.latency_stats([r["retrieval_tokens"] for r in rows]),
            "recall_latency_ms": pipeline.latency_stats([r["recall_ms"] for r in rows]),
            "ingest": {"sessions": items, "seconds": round(secs, 1), "sessions_per_second": round(items / secs, 2) if secs else None,
                       "candidates": sum(i.get("candidates", 0) for i in ingests), "items_failed": sum(i.get("items_failed", 0) for i in ingests)},
            "answer_usage": pipeline.usage_totals(rows, "answer"), "judge_usage": pipeline.usage_totals(rows, "judge"),
            "errors": sum(1 for r in rows if r.get("answer_error") or r.get("judge_error"))}


def main(argv=None):
    args = parse_args(argv)
    client, answerer, judge = runner.setup(args)
    path, sha = datasets.fetch(args.dataset, args.data_dir)
    with open(path, encoding="utf-8") as f:
        data = json.load(f)
    chosen = protocol.subset(data, args.per_type, args.seed)
    del data
    env = runner.environment(args)
    log = runner.RowLog(os.path.join(args.out, "rows.jsonl"))

    def work(entry):
        row = run_question(args, client, answerer, judge, entry, log.retry.get(entry["question_id"]))
        log.add(row)
        return row

    runner.run_parallel(work, [e for e in chosen if e["question_id"] not in log.done], args.concurrency)
    wanted = {e["question_id"] for e in chosen}
    rows = [r for r in log.done.values() if r["qid"] in wanted]
    summary = summarize(rows, env, sha, args.dataset)
    runner.write_json(os.path.join(args.out, "summary.json"), summary)
    print(json.dumps(summary["scores_by_type"], indent=2))


if __name__ == "__main__":
    main()
