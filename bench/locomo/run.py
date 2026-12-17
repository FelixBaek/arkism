"""LoCoMo runner: ingest each conversation through Arkism, answer every question from Arkism's
recall, score with LoCoMo's token F1 and, separately, an LLM judge.

  python bench/locomo/run.py --token-file owner.token --out results/locomo --conversations 2

Run it only against an isolated server started for the benchmark. See guide/benchmarks.md.
"""
import json
import os
import sys

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
from benchlib import datasets, pipeline, porter, runner  # noqa: E402
from locomo import protocol  # noqa: E402


def parse_args(argv=None):
    ap = runner.common_args(__doc__.splitlines()[0])
    ap.add_argument("--conversations", type=int, default=10, help="first N conversations (the release has 10)")
    ap.add_argument("--sample-ids", default="", help="comma-separated sample_id list instead of --conversations")
    ap.add_argument("--max-questions", type=int, default=0, help="per conversation, 0 = all")
    ap.add_argument("--no-judge", action="store_true", help="official F1 only, no judge calls")
    return ap.parse_args(argv)


def pick(data, args):
    if args.sample_ids:
        want = set(args.sample_ids.split(","))
        return [s for s in data if s["sample_id"] in want]
    return data[: args.conversations]


def answer_one(ctx, q):
    args, client, answerer, judge, stem, user, speakers = ctx
    items, memories, recall_ms = pipeline.recall(client, user, q["question"], args.recall_limit, args.recall_max_chars, not args.no_aggregate)
    prompt = protocol.answer_prompt(q, speakers, memories)
    ans = answerer.complete(prompt, system=protocol.ANSWER_SYSTEM, max_tokens=64)
    prediction = protocol.resolve_cat5(ans.text, q) if q["category"] == 5 else ans.text
    row = {**q, "user": user, "prediction": prediction, "raw_answer": ans.text, "recall_ms": round(recall_ms, 1),
           "recalled": len(items), "retrieval_tokens": client.count_tokens(user, memories) if memories else 0,
           "f1": protocol.official_score(q, prediction, stem), **runner.completion_fields("answer", ans)}
    if not args.no_judge and q["category"] != 5 and not ans.error:
        j = judge.complete(protocol.judge_prompt(q, prediction), system=protocol.JUDGE_SYSTEM, max_tokens=128)
        row.update(judge_correct=None if j.error else int(protocol.judge_label(j.text)), judge_raw=j.text, **runner.completion_fields("judge", j))
    return row


def run_conversation(args, client, answerer, judge, stem, sample, log):
    user = f"locomo-{sample['sample_id']}-{args.run_id}"
    conv = sample["conversation"]
    ingest = {"skipped": True}
    if not args.skip_ingest:
        ingest = pipeline.ingest_history(client, user, protocol.ingest_items(sample))
    qs = protocol.questions(sample)
    if args.max_questions:
        qs = qs[: args.max_questions]
    todo = [q for q in qs if q["qid"] not in log.done]
    ctx = (args, client, answerer, judge, stem, user, (conv["speaker_a"], conv["speaker_b"]))

    def work(q):
        row = answer_one(ctx, q)
        log.add(row)
        return row

    runner.run_parallel(work, todo, args.concurrency)
    return {"sample_id": sample["sample_id"], "user": user, "questions": len(qs), "ingest": ingest}


def keep_ingest_stats(path, convs):
    """With --skip-ingest, carries the ingest numbers of the run that stored the memories."""
    if not os.path.exists(path):
        return
    with open(path, encoding="utf-8") as f:
        before = {c["user"]: c["ingest"] for c in json.load(f).get("conversations", [])}
    for c in convs:
        if c["ingest"].get("skipped") and c["user"] in before:
            c["ingest"] = before[c["user"]]


def summarize(rows, convs, env, stem_name, data_sha):
    by_cat = pipeline.summarize(rows, "category_name", ["f1", "judge_correct"])
    return {"benchmark": "LoCoMo", "dataset_sha256": data_sha, "stemmer": stem_name, "environment": env,
            "conversations": convs, "scores": by_cat,
            "judge_note": "judge_correct covers categories 1-4 (adversarial excluded), f1 is LoCoMo's official score over all five",
            "retrieval_tokens": pipeline.latency_stats([r["retrieval_tokens"] for r in rows]),
            "recall_latency_ms": pipeline.latency_stats([r["recall_ms"] for r in rows]),
            "answer_usage": pipeline.usage_totals(rows, "answer"), "judge_usage": pipeline.usage_totals(rows, "judge"),
            "errors": sum(1 for r in rows if r.get("answer_error") or r.get("judge_error"))}


def main(argv=None):
    args = parse_args(argv)
    client, answerer, judge = runner.setup(args)
    path, sha = datasets.fetch("locomo10.json", args.data_dir)
    with open(path, encoding="utf-8") as f:
        data = json.load(f)
    stem, stem_name = porter.stemmer()
    env = runner.environment(args)
    log = runner.RowLog(os.path.join(args.out, "rows.jsonl"))
    convs = [run_conversation(args, client, answerer, judge, stem, s, log) for s in pick(data, args)]
    keep_ingest_stats(os.path.join(args.out, "summary.json"), convs)
    users = {c["user"] for c in convs}
    rows = [r for r in log.done.values() if r["user"] in users]
    summary = summarize(rows, convs, env, stem_name, sha)
    runner.write_json(os.path.join(args.out, "summary.json"), summary)
    print(json.dumps(summary["scores"], indent=2))


if __name__ == "__main__":
    main()
