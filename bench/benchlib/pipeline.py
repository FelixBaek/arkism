"""Steps every benchmark shares: ingest a history, approve it, recall per question, aggregate."""
import time

TERMINAL_JOB = {"done", "failed", "cancelled", "canceled"}


def ingest_history(client, user, items, approve=True, job_timeout=900):
    """Ingests items through POST /v1/memories/ingest, waits for queued jobs, and approves
    every resulting candidate. Approval stands in for the person who reviews candidates in
    normal use; the run report labels it as benchmark auto-approval."""
    started = time.perf_counter()
    results = client.ingest(user, items)
    failed = [r for r in results if r.get("status") == "failed"]
    pending = [r["job_id"] for r in results if r.get("status") == "pending" and r.get("job_id")]
    deadline = time.time() + job_timeout
    while pending and time.time() < deadline:
        time.sleep(3)
        still = []
        for job_id in pending:
            status = (client.job(user, job_id).get("status") or "").lower()
            if status not in TERMINAL_JOB:
                still.append(job_id)
            elif status != "done":
                failed.append({"job_id": job_id, "error": status})
        pending = still
    ingest_ms = (time.perf_counter() - started) * 1000
    stats = {"items": len(items), "items_failed": len(failed), "jobs_unfinished": len(pending), "ingest_ms": round(ingest_ms),
             "errors": sorted({str(r.get("error")) for r in failed})}
    if not approve:
        return stats
    cands = client.candidates(user)
    approved, approve_failed = client.approve(user, cands)
    stats.update(candidates=len(cands), approved=len(approved), approve_failed=approve_failed)
    stats["embedded"] = client.wait_embedded(user)
    stats["ready_ms"] = round((time.perf_counter() - started) * 1000)
    return stats


def format_memories(items):
    """The recall result as the answer model reads it: one line per memory, oldest first,
    with the time the memory was observed (the conversation date), never internal ids."""
    rows = []
    for it in items:
        ctx = it.get("memory_context") or {}
        when = (ctx.get("observed_at") or it.get("occurred") or it.get("effective_at") or "")[:10]
        rows.append((when, (it.get("text") or "").strip()))
    rows.sort(key=lambda r: r[0])
    return "\n\n".join(f"[{w}] {t}" if w else t for w, t in rows)


def recall(client, user, question, limit, max_chars, aggregate=True):
    opts = {"limit": limit, "max_chars": max_chars}
    if aggregate:
        opts["aggregate_items"] = True
    res, ms = client.search(user, question, **opts)
    items = res.get("items", [])
    return items, format_memories(items), ms


def percentile(values, p):
    if not values:
        return None
    s = sorted(values)
    k = (len(s) - 1) * p / 100
    lo, hi = int(k), min(int(k) + 1, len(s) - 1)
    return s[lo] + (s[hi] - s[lo]) * (k - lo)


def summarize(rows, key, score_fields):
    """Per-category mean of each score field plus counts, overall last."""
    groups = {}
    for r in rows:
        groups.setdefault(str(r[key]), []).append(r)
    groups["overall"] = rows
    out = {}
    for name, rs in groups.items():
        row = {"n": len(rs)}
        for f in score_fields:
            vals = [r[f] for r in rs if r.get(f) is not None]
            row[f] = round(sum(vals) / len(vals), 4) if vals else None
        out[name] = row
    return out


def usage_totals(rows, prefix):
    keys = ("input_tokens", "output_tokens", "cache_read_tokens", "cache_write_tokens", "cost_usd")
    return {k: round(sum(r.get(f"{prefix}_{k}", 0) or 0 for r in rows), 6) for k in keys}


def latency_stats(values):
    return {"n": len(values), "p50": percentile(values, 50), "p95": percentile(values, 95), "p99": percentile(values, 99)}
