"""List-price lookup for cost reporting and estimates (prices.json next to this file)."""
import json
import os

_PATH = os.path.join(os.path.dirname(__file__), "prices.json")


def table(path=None):
    with open(path or os.environ.get("BENCH_PRICES") or _PATH, encoding="utf-8") as f:
        return json.load(f)["models"]


def price(spec, prices=None):
    """(input, output) USD per 1M tokens for a backend spec, or None when unknown."""
    model = spec.partition(":")[2].split("/")[-1]
    prices = prices if prices is not None else table()
    row = prices.get(model) or next((v for k, v in prices.items() if model.startswith(k)), None)
    return (row["input"], row["output"]) if row else None


def cost(spec, completion, prices=None):
    p = price(spec, prices)
    if not p:
        return 0.0
    inp = completion.input_tokens + completion.cache_read_tokens + completion.cache_write_tokens
    return (inp * p[0] + completion.output_tokens * p[1]) / 1e6
