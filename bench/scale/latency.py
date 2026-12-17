"""Recall latency per lane and capture throughput on a scope filled by bench/scale/seed.

  python bench/scale/latency.py --token-file owner.token --project bench-scale --user scale-10k \
    --queries 200 --out results/scale/10k.json

Recall: the same query set runs once per lane (POST /v1/search with modes [exact], [fts],
[vector], and the default hybrid with no modes), sequentially, after a short warm-up, so the
numbers are single-client latency. Capture: --capture N ingests N short texts in chunks mode
into a separate user of the same scope and reports accepted items per second and the time
until the worker has embedded the approved memories. No model is called.
"""
import argparse
import json
import os
import random
import sys
import time

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
from benchlib import arkism, pipeline  # noqa: E402

LANES = {"exact": ["exact"], "fts": ["fts"], "vector": ["vector"], "hybrid": None}
PEOPLE = ["Priya", "Mateo", "Hana", "Olu", "Sven", "Aiko", "Dmitri", "Lena", "Kwame", "Rosa"]
THINGS = ["billing service", "search index", "onboarding flow", "mobile release", "data pipeline", "auth gateway",
          "reporting dashboard", "cache layer", "export job", "sync engine"]
PROJECTS = ["Atlas", "Borealis", "Cobalt", "Dune", "Ember", "Fjord", "Granite", "Harbor"]


def queries(n, seed):
    rng = random.Random(seed)
    forms = ["What did {p} decide about the {t}?", "Why was the {t} for project {j} postponed?",
             "Who load-tested the {t}?", "ticket {j} {t}", "{p} {t} {j}"]
    return [rng.choice(forms).format(p=rng.choice(PEOPLE), t=rng.choice(THINGS), j=rng.choice(PROJECTS)) for _ in range(n)]


def timed_search(client, user, q, opts):
    """(items, ms, timed_out): a request the server ends with request_timeout counts as a
    timeout at the time it took, not as an error, and is not retried."""
    started = time.perf_counter()
    try:
        res, ms = client.search(user, q, **opts)
        return len(res.get("items", [])), ms, False
    except arkism.ArkismError as e:
        if e.status != 503:
            raise
        return 0, (time.perf_counter() - started) * 1000, True


def measure_lane(client, user, qs, modes, limit, warmup=5):
    times, hits, timeouts = [], [], 0
    opts = {"limit": limit}
    if modes:
        opts["modes"] = modes
    for q in qs[:warmup]:
        timed_search(client, user, q, opts)
    for q in qs:
        n, ms, timed_out = timed_search(client, user, q, opts)
        times.append(ms)
        hits.append(n)
        timeouts += timed_out
    stats = pipeline.latency_stats(times)
    stats.update(mean_items=round(sum(hits) / len(hits), 2) if hits else 0, max_ms=max(times) if times else None, timeouts=timeouts)
    return {k: (round(v, 1) if isinstance(v, float) else v) for k, v in stats.items()}


def measure_capture(client, user, n):
    client.retries = 4  # ingest and review may meet a busy server; only search timings are bare
    items = [{"content": f"Capture probe {i}: {q}", "tags": ["bench-capture"]} for i, q in enumerate(queries(n, 99))]
    started = time.perf_counter()
    stats = pipeline.ingest_history(client, user, items)
    total_s = (time.perf_counter() - started)
    accepted_s = stats["ingest_ms"] / 1000
    stats.update(items_per_s_ingest=round(n / accepted_s, 2) if accepted_s else None,
                 items_per_s_until_embedded=round(n / total_s, 2) if total_s else None)
    return stats


def make_template(client, user):
    """Captures and approves one memory in the scope to seed, and prints its ID for scale/seed."""
    item = {"content": "Template memory for the synthetic scale benchmark; seeded copies replace this text.", "tags": ["bench-template"]}
    stats = pipeline.ingest_history(client, user, [item])
    mems = client.request("GET", "/v1/memories", query={**client.scope(user), "limit": 5}).get("items", [])
    if not mems or not stats.get("embedded"):
        raise SystemExit(f"template not ready: {stats}")
    print(mems[0]["id"])


def main():
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("--url", default=os.environ.get("ARKISM_BENCH_URL", "http://127.0.0.1:28471"))
    ap.add_argument("--token-file", default=os.environ.get("ARKISM_BENCH_TOKEN_FILE"), required=not os.environ.get("ARKISM_BENCH_TOKEN_FILE"))
    ap.add_argument("--workspace", default="default")
    ap.add_argument("--project", default="bench-scale")
    ap.add_argument("--user", required=True)
    ap.add_argument("--queries", type=int, default=200)
    ap.add_argument("--limit", type=int, default=10)
    ap.add_argument("--warmup", type=int, default=5, help="queries run before timing each lane")
    ap.add_argument("--capture", type=int, default=0, help="also measure capture throughput with N items")
    ap.add_argument("--make-template", action="store_true", help="only create the template memory for scale/seed and print its ID")
    ap.add_argument("--label", default="", help="free text stored with the result, e.g. 'random vectors'")
    ap.add_argument("--out", default=None, help="result JSON (required unless --make-template)")
    a = ap.parse_args()
    with open(a.token_file, encoding="utf-8") as f:
        client = arkism.Client(a.url, f.read().strip(), a.workspace, a.project, retries=0)
    client.patch_space_config({"extraction_mode": "chunks", "default_timezone": "UTC"})
    if a.make_template:
        return make_template(client, a.user)
    if not a.out:
        ap.error("--out is required")
    qs = queries(a.queries, 20261218)
    out = {"user": a.user, "label": a.label, "queries": a.queries, "limit": a.limit, "lanes": {}}
    os.makedirs(os.path.dirname(os.path.abspath(a.out)), exist_ok=True)
    for name, modes in LANES.items():
        out["lanes"][name] = measure_lane(client, a.user, qs, modes, a.limit, a.warmup)
        print(name, json.dumps(out["lanes"][name]), flush=True)
        save(a.out, out)  # a long run keeps the lanes it finished
    if a.capture:
        out["capture"] = measure_capture(client, f"{a.user}-capture-{int(time.time())}", a.capture)
        print("capture", json.dumps(out["capture"]), flush=True)
    save(a.out, out)


def save(path, out):
    with open(path, "w", encoding="utf-8") as f:
        json.dump(out, f, indent=2)


if __name__ == "__main__":
    main()
