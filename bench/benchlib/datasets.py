"""Downloads the benchmark data from the official sources at run time.

Nothing here is committed to the repository. Files land in the data directory
(--data-dir, default ~/.cache/arkism-bench); each run records the SHA-256
of the file it read, so a result says which bytes it used.
"""
import hashlib
import os
import urllib.request

SOURCES = {
    "locomo10.json": {
        "url": "https://raw.githubusercontent.com/snap-research/locomo/main/data/locomo10.json",
        "license": "CC BY-NC 4.0 (snap-research/locomo LICENSE.txt): non-commercial use with attribution; this repository downloads it and does not redistribute it",
    },
    "longmemeval_s_cleaned.json": {
        "url": "https://huggingface.co/datasets/xiaowu0162/longmemeval-cleaned/resolve/main/longmemeval_s_cleaned.json",
        "license": "MIT (xiaowu0162/LongMemEval LICENSE); downloaded at run time to keep large data out of the repository",
    },
    "longmemeval_oracle.json": {
        "url": "https://huggingface.co/datasets/xiaowu0162/longmemeval-cleaned/resolve/main/longmemeval_oracle.json",
        "license": "MIT (xiaowu0162/LongMemEval LICENSE)",
    },
}


def default_dir():
    return os.environ.get("BENCH_DATA_DIR") or os.path.join(os.path.expanduser("~"), ".cache", "arkism-bench")


def sha256(path):
    h = hashlib.sha256()
    with open(path, "rb") as f:
        for block in iter(lambda: f.read(1 << 20), b""):
            h.update(block)
    return h.hexdigest()


def fetch(name, data_dir=None):
    """Returns (path, sha256) of the dataset file, downloading it once."""
    src = SOURCES[name]
    data_dir = data_dir or default_dir()
    os.makedirs(data_dir, exist_ok=True)
    path = os.path.join(data_dir, name)
    if not os.path.exists(path):
        tmp = path + ".part"
        req = urllib.request.Request(src["url"], headers={"User-Agent": "arkism-bench"})
        with urllib.request.urlopen(req, timeout=600) as r, open(tmp, "wb") as f:
            while block := r.read(1 << 20):
                f.write(block)
        os.replace(tmp, path)
    return path, sha256(path)
