"""Estimate model calls, tokens and list-price cost of a full benchmark run before running it.

Counts come from the downloaded datasets; token sizes are estimates (about 4 characters per
token) unless a subset run's summary.json is given with --measured-*, in which case its
measured per-call averages are used. Nothing here calls a model.

  python bench/estimate.py --out ESTIMATE.md --measured-locomo results/locomo/summary.json
"""
import argparse
import json
import os
import re
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from benchlib import datasets, pricing  # noqa: E402

MODELS = ["claude-cli:haiku", "claude-cli:sonnet", "claude-cli:opus", "openai:gpt-4o-mini", "openai:gpt-4o"]
CHARS_PER_TOKEN = 4


def locomo_counts(path):
    with open(path, encoding="utf-8") as f:
        data = json.load(f)
    sessions = sum(1 for s in data for k, v in s["conversation"].items() if re.fullmatch(r"session_\d+", k) and v)
    chars = sum(len(t.get("text", "")) + 24 for s in data for k, v in s["conversation"].items()
                if re.fullmatch(r"session_\d+", k) and v for t in v)
    qa = [q for s in data for q in s["qa"]]
    return {"questions": len(qa), "judged": sum(1 for q in qa if int(q["category"]) != 5), "sessions": sessions, "chars": chars}


def longmemeval_counts(path):
    with open(path, encoding="utf-8") as f:
        data = json.load(f)
    sessions = sum(len(e["haystack_sessions"]) for e in data)
    chars = sum(len(str(t.get("content", ""))) + 20 for e in data for s in e["haystack_sessions"] for t in s)
    return {"questions": len(data), "judged": len(data), "sessions": sessions, "chars": chars}


def per_call(measured, prefix, default_in, default_out):
    """(input, output) tokens per call from a subset summary, else the defaults."""
    if not measured:
        return default_in, default_out
    u = measured.get(f"{prefix}_usage") or {}
    n = (measured.get("retrieval_tokens") or {}).get("n") or 0
    if prefix == "judge" and "scores" in measured:  # LoCoMo judges categories 1-4 only
        n -= (measured["scores"].get("adversarial") or {}).get("n", 0)
    if not n:
        return default_in, default_out
    # Cache reads and writes count as input: through the Claude Code CLI they include the CLI's own
    # prompt (about 5,000 tokens a call), so measured sizes overstate a direct API call.
    inp = (u.get("input_tokens", 0) + u.get("cache_read_tokens", 0) + u.get("cache_write_tokens", 0)) / n
    return inp, u.get("output_tokens", 0) / n


def plan(name, counts, measured, answer_out, judge_out, extract):
    recall_tokens = (measured or {}).get("retrieval_tokens", {}).get("p50") or 2500
    a_in, a_out = per_call(measured, "answer", recall_tokens + 250, answer_out)
    j_in, j_out = per_call(measured, "judge", 350, judge_out)
    rows = [("answer", counts["questions"], a_in, a_out), ("judge", counts["judged"], j_in, j_out)]
    if extract:
        chunk_in = counts["chars"] / max(counts["sessions"], 1) / CHARS_PER_TOKEN + 1500
        rows.append(("extract (mode extract only)", counts["sessions"], chunk_in, 600))
    return {"name": name, "counts": counts, "rows": rows, "measured": bool(measured)}


def cost_table(p):
    lines = ["| step | calls | input tok/call | output tok/call | " + " | ".join(m.split(":")[1] for m in MODELS) + " |",
             "|---|---:|---:|---:|" + "---:|" * len(MODELS)]
    totals = [0.0] * len(MODELS)
    for step, calls, tin, tout in p["rows"]:
        cells = []
        for i, m in enumerate(MODELS):
            pr = pricing.price(m)
            c = calls * (tin * pr[0] + tout * pr[1]) / 1e6 if pr else 0.0
            if "extract" not in step:
                totals[i] += c
            cells.append(f"${c:,.2f}" if pr else "n/a")
        lines.append(f"| {step} | {calls:,} | {tin:,.0f} | {tout:,.0f} | " + " | ".join(cells) + " |")
    lines.append("| **answer + judge** | | | | " + " | ".join(f"**${t:,.2f}**" for t in totals) + " |")
    return "\n".join(lines)


def main():
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("--data-dir", default=None)
    ap.add_argument("--measured-locomo", default=None)
    ap.add_argument("--measured-longmemeval", default=None)
    ap.add_argument("--out", required=True)
    a = ap.parse_args()

    def load(p):
        return json.load(open(p, encoding="utf-8")) if p and os.path.exists(p) else None

    loc = locomo_counts(datasets.fetch("locomo10.json", a.data_dir)[0])
    lme = longmemeval_counts(datasets.fetch("longmemeval_s_cleaned.json", a.data_dir)[0])
    plans = [plan("LoCoMo (10 conversations)", loc, load(a.measured_locomo), 30, 40, True),
             plan("LongMemEval-S (500 questions)", lme, load(a.measured_longmemeval), 350, 1, True)]
    out = ["# Full-run estimate", ""]
    for p in plans:
        c = p["counts"]
        out += [f"## {p['name']}", "",
                f"{c['questions']:,} questions, {c['judged']:,} judged, {c['sessions']:,} history sessions, "
                f"about {c['chars'] / CHARS_PER_TOKEN:,.0f} history tokens. Token sizes: "
                + ("measured on the subset run." if p["measured"] else "estimated."), "", cost_table(p), ""]
    with open(a.out, "w", encoding="utf-8") as f:
        f.write("\n".join(out))
    print("\n".join(out))


if __name__ == "__main__":
    main()
