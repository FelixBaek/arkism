"""Answer and judge model backends, chosen by a spec string.

  claude-cli:<model>         local `claude -p` (uses whatever login the CLI has, e.g. a subscription)
  opencode:<provider/model>  local `opencode run`
  openai:<model>             any OpenAI-compatible chat endpoint (BENCH_OPENAI_BASE_URL, BENCH_OPENAI_API_KEY)
  echo:                      returns the last prompt line; for tests and dry runs, makes no call

Every call returns a Completion with the text, measured token usage and the list-price cost
(from the backend when it reports one, else from prices.json).
"""
import dataclasses
import json
import os
import shutil
import subprocess
import time
import urllib.request

from . import pricing


@dataclasses.dataclass
class Completion:
    text: str
    input_tokens: int = 0
    output_tokens: int = 0
    cache_read_tokens: int = 0
    cache_write_tokens: int = 0
    cost_usd: float = 0.0
    latency_ms: float = 0.0
    model: str = ""
    error: str = ""


class Backend:
    def __init__(self, spec, timeout=300, retries=2):
        kind, _, model = spec.partition(":")
        if kind not in ("claude-cli", "opencode", "openai", "echo"):
            raise ValueError(f"unknown model backend {kind!r}")
        self.spec, self.kind, self.model = spec, kind, model
        self.timeout, self.retries = timeout, retries

    def complete(self, prompt, system="You are a helpful assistant.", max_tokens=512):
        started = time.perf_counter()
        last = ""
        for attempt in range(self.retries + 1):
            try:
                out = getattr(self, "_" + self.kind.replace("-", "_"))(prompt, system, max_tokens)
                out.latency_ms = (time.perf_counter() - started) * 1000
                if not out.cost_usd:
                    out.cost_usd = pricing.cost(self.spec, out)
                return out
            except (RuntimeError, OSError, subprocess.TimeoutExpired, ValueError) as e:
                last = str(e)[:300]
                time.sleep(2 * (attempt + 1))
        return Completion(text="", error=last, latency_ms=(time.perf_counter() - started) * 1000, model=self.spec)

    def _echo(self, prompt, system, max_tokens):
        return Completion(text=prompt.strip().splitlines()[-1] if prompt.strip() else "", model="echo")

    def _claude_cli(self, prompt, system, max_tokens):
        exe = os.environ.get("BENCH_CLAUDE") or shutil.which("claude") or "claude"
        cmd = [exe, "-p", "--model", self.model, "--output-format", "json", "--system-prompt", system,
               "--tools", "", "--setting-sources", "", "--strict-mcp-config", "--no-session-persistence"]
        p = subprocess.run(cmd, input=prompt, capture_output=True, text=True, encoding="utf-8", timeout=self.timeout)
        try:
            out = json.loads(p.stdout)
        except json.JSONDecodeError:
            raise RuntimeError(f"claude exited {p.returncode}: {p.stderr[:200]}") from None
        if out.get("is_error"):
            raise RuntimeError(str(out.get("result"))[:200])
        u = out.get("usage", {})
        models = list((out.get("modelUsage") or {}).keys())
        return Completion(text=(out.get("result") or "").strip(), input_tokens=u.get("input_tokens", 0),
                          output_tokens=u.get("output_tokens", 0), cache_read_tokens=u.get("cache_read_input_tokens", 0),
                          cache_write_tokens=u.get("cache_creation_input_tokens", 0),
                          cost_usd=float(out.get("total_cost_usd") or 0), model=models[0] if models else self.model)

    def _opencode(self, prompt, system, max_tokens):
        exe = os.environ.get("BENCH_OPENCODE") or shutil.which("opencode") or "opencode"
        p = subprocess.run([exe, "run", "-m", self.model, "--format", "json", "--archived"], input=system + "\n\n" + prompt,
                           capture_output=True, text=True, encoding="utf-8", timeout=self.timeout)
        text, inp, outp, cost = [], 0, 0, 0.0
        for line in p.stdout.splitlines():
            try:
                ev = json.loads(line)
            except json.JSONDecodeError:
                continue
            part = ev.get("part") or {}
            if part.get("type") == "text" and part.get("text"):
                text.append(part["text"])
            tokens = part.get("tokens") or {}
            inp += int(tokens.get("input") or 0)
            outp += int(tokens.get("output") or 0)
            cost += float(part.get("cost") or 0)
        if not text:
            raise RuntimeError(f"opencode exited {p.returncode} without text: {p.stderr[:200]}")
        return Completion(text="".join(text).strip(), input_tokens=inp, output_tokens=outp, cost_usd=cost, model=self.model)

    def _openai(self, prompt, system, max_tokens):
        base = os.environ.get("BENCH_OPENAI_BASE_URL", "").rstrip("/")
        if not base:
            raise ValueError("BENCH_OPENAI_BASE_URL is not set")
        body = {"model": self.model, "max_tokens": max_tokens, "temperature": 0,
                "messages": [{"role": "system", "content": system}, {"role": "user", "content": prompt}]}
        req = urllib.request.Request(base + "/chat/completions", data=json.dumps(body).encode(), method="POST")
        req.add_header("Content-Type", "application/json")
        if os.environ.get("BENCH_OPENAI_API_KEY"):
            req.add_header("Authorization", "Bearer " + os.environ["BENCH_OPENAI_API_KEY"])
        with urllib.request.urlopen(req, timeout=self.timeout) as r:
            out = json.loads(r.read())
        u = out.get("usage") or {}
        return Completion(text=(out["choices"][0]["message"].get("content") or "").strip(),
                          input_tokens=u.get("prompt_tokens", 0), output_tokens=u.get("completion_tokens", 0), model=self.model)
