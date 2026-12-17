"""Command-line plumbing shared by the benchmark runners."""
import argparse
import concurrent.futures
import datetime
import json
import os
import platform
import sys
import threading

from . import arkism, llm

MODES = {"chunks": {"extraction_mode": "chunks"}, "extract": {}}


def common_args(description):
    ap = argparse.ArgumentParser(description=description)
    ap.add_argument("--url", default=os.environ.get("ARKISM_BENCH_URL", "http://127.0.0.1:28471"),
                    help="Arkism API of an isolated benchmark server (never a server holding real data)")
    ap.add_argument("--token-file", default=os.environ.get("ARKISM_BENCH_TOKEN_FILE"), required=not os.environ.get("ARKISM_BENCH_TOKEN_FILE"),
                    help="owner token of that server, with review rights in the project")
    ap.add_argument("--workspace", default="default")
    ap.add_argument("--project", default=None, help="space project id (default bench-<mode>)")
    ap.add_argument("--mode", choices=sorted(MODES), default="chunks",
                    help="chunks: each <=1000-character chunk becomes a memory, no model call; extract: the server model extracts memories")
    ap.add_argument("--answer-model", default="claude-cli:haiku", help="backend spec, see benchlib/llm.py")
    ap.add_argument("--judge-model", default="claude-cli:haiku")
    ap.add_argument("--recall-limit", type=int, default=10, help="memories per question (POST /v1/search limit)")
    ap.add_argument("--recall-max-chars", type=int, default=12000)
    ap.add_argument("--no-aggregate", action="store_true", help="do not ask for more items on count/list questions")
    ap.add_argument("--concurrency", type=int, default=4, help="questions answered in parallel")
    ap.add_argument("--data-dir", default=None)
    ap.add_argument("--out", required=True, help="results directory (outside the repository)")
    ap.add_argument("--run-id", default=None, help="names the memory scopes; reuse it to resume a run")
    ap.add_argument("--skip-ingest", action="store_true", help="reuse memories ingested under the same --run-id")
    return ap


def setup(args):
    args.project = args.project or f"bench-{args.mode}"
    args.run_id = args.run_id or datetime.datetime.now(datetime.timezone.utc).strftime("r%Y%m%d%H%M%S")
    os.makedirs(args.out, exist_ok=True)
    with open(args.token_file, encoding="utf-8") as f:
        token = f.read().strip()
    client = arkism.Client(args.url, token, args.workspace, args.project)
    client.patch_space_config({**MODES[args.mode], "default_timezone": "UTC"})
    return client, llm.Backend(args.answer_model), llm.Backend(args.judge_model)


QUOTA_MARKERS = ("usage limit", "hit your", "rate limit", "quota", "insufficient_quota", "credit balance")


def run_parallel(fn, items, concurrency, max_quota_errors=3):
    """Runs fn over items; stops handing out new items once max_quota_errors rows failed on a
    quota or rate limit, so an exhausted plan does not burn through the rest of the run.
    Those rows are retried by the next run with the same --out (RowLog)."""
    quota = {"n": 0}
    lock = threading.Lock()

    def guarded(item):
        with lock:
            if quota["n"] >= max_quota_errors:
                return None
        row = fn(item)
        err = " ".join(str(row.get(k) or "") for k in ("answer_error", "judge_error")).lower() if row else ""
        if any(m in err for m in QUOTA_MARKERS):
            with lock:
                quota["n"] += 1
        return row

    with concurrent.futures.ThreadPoolExecutor(max_workers=max(1, concurrency)) as pool:
        rows = list(pool.map(guarded, items))
    if quota["n"] >= max_quota_errors:
        print(f"stopped early: {quota['n']} model calls hit a quota or rate limit; rerun later with the same --out", file=sys.stderr)
    return rows


def failed(row):
    return any(row.get(k) for k in ("answer_error", "judge_error"))


class RowLog:
    """Append-only JSONL of finished questions; a rerun with the same file skips them, except rows
    whose answer or judge call failed (a quota or network error), which are tried again."""

    def __init__(self, path):
        self.path, self.lock, self.done, self.retry = path, threading.Lock(), {}, {}
        if os.path.exists(path):
            with open(path, encoding="utf-8") as f:
                for line in f:
                    if line.strip():
                        row = json.loads(line)
                        if failed(row):
                            self.done.pop(row["qid"], None)
                            self.retry[row["qid"]] = row
                        else:
                            self.done[row["qid"]] = row

    def add(self, row):
        with self.lock, open(self.path, "a", encoding="utf-8") as f:
            f.write(json.dumps(row, ensure_ascii=False) + "\n")
            self.done[row["qid"]] = row


def completion_fields(prefix, c):
    return {f"{prefix}_input_tokens": c.input_tokens, f"{prefix}_output_tokens": c.output_tokens,
            f"{prefix}_cache_read_tokens": c.cache_read_tokens, f"{prefix}_cache_write_tokens": c.cache_write_tokens,
            f"{prefix}_cost_usd": c.cost_usd, f"{prefix}_ms": round(c.latency_ms), f"{prefix}_model": c.model,
            f"{prefix}_error": c.error}


def environment(args):
    return {"python": platform.python_version(), "platform": platform.platform(), "processor": platform.processor(),
            "url": args.url, "project": args.project, "mode": args.mode, "run_id": args.run_id,
            "answer_model": args.answer_model, "judge_model": args.judge_model, "recall_limit": args.recall_limit,
            "recall_max_chars": args.recall_max_chars, "aggregate_items": not args.no_aggregate,
            "started_utc": datetime.datetime.now(datetime.timezone.utc).isoformat(timespec="seconds")}


def write_json(path, obj):
    with open(path, "w", encoding="utf-8") as f:
        json.dump(obj, f, ensure_ascii=False, indent=2)
